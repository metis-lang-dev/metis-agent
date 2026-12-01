package ontolink

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/metis-lang-dev/metis-agent/go/pkg/portlink"
)

// Readings is where an installed plugin's rules get what they read of the world: a tool of the plugin's own MCP
// server, asked before an act of one of these verbs. An install brings no Go code, so there is nothing else. The
// checksum certifies this declaration, not the answers.
type Readings struct {
	Tool   string                `yaml:"tool"`
	Verbs  map[string][][]string `yaml:"verbs"`  // a verb → the sets its answer may be; a verb not here fetches nothing
	Values []string              `yaml:"values"` // what a report's frame: may take from the same answer
}

// valueTypes are the only values there are, and what each may be. A report's values go into the link's frame, over
// what is there, where the names are the link's own (for, what, and those a where reads), so the list is fixed: a
// value named "for" or "what" would choose what her own idea is about (claudia's review).
var valueTypes = map[string]func(any) (string, bool){"minutes": minutesOf, "item": itemOf}

// MaxAnswer is the longest answer that is read, in bytes.
const MaxAnswer = 4096

var toolRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

// checkReadings: what is wrong with the declaration by itself.
func (b *Bridge) checkReadings() (why []string) {
	r := b.Readings
	if r == nil {
		return nil // a host's Go code gives them (Load refuses rules that need some)
	}
	bad := func(f string, a ...any) { why = append(why, "readings: "+fmt.Sprintf(f, a...)) }
	if !toolRe.MatchString(r.Tool) {
		bad("'%s' is no tool's name", r.Tool)
	}
	if len(r.Verbs) == 0 {
		bad("no verb has any")
	}
	for _, v := range sorted(r.Verbs) {
		_, offered := b.Offers[v]
		if _, own := b.Own[v]; !offered && !own {
			bad("%s is neither offered nor its own", v)
		}
		if len(r.Verbs[v]) == 0 {
			bad("%s has no set", v)
		}
		seen := map[string]bool{}
		for _, set := range r.Verbs[v] {
			s := slices.Sorted(slices.Values(set))
			switch key := strings.Join(s, " "); {
			case len(s) == 0:
				bad("%s has an empty set", v)
			case len(slices.Compact(slices.Clone(s))) != len(s):
				bad("%s: the same atom twice in [%s]", v, key)
			case seen[key]:
				bad("%s: the set [%s] twice", v, key)
			default:
				seen[key] = true
			}
		}
	}
	declared, taken := map[string]bool{}, map[string]bool{}
	for _, v := range r.Values {
		if valueTypes[v] == nil {
			bad("'%s' is no value there is", v)
		}
		if declared[v] {
			bad("the value %s twice", v)
		}
		declared[v] = true
	}
	for _, name := range sorted(b.Reports) {
		for _, v := range b.Reports[name].Frame {
			if !declared[v] {
				bad("the report %s takes '%s', which is not declared", name, v)
			}
			taken[v] = true
		}
	}
	for _, v := range sorted(declared) {
		if !taken[v] {
			bad("no report takes the value '%s'", v)
		}
	}
	return why
}

// checkInputs: the declaration against the plugin's compiled rules. A pure input is an atom that rules use (used up,
// or kept), and that no rule makes and no #init gives. Only those may be declared, and a verb whose command is taken
// together with one must declare its readings: without them its rules would only ever refuse. An input used only in a
// later rule, one that does not take the command itself, is NOT found here.
func (b *Bridge) checkInputs(m *portlink.Member) (why []string) {
	used, made := map[string]bool{}, map[string]bool{}
	for a := range m.P.Init {
		made[a] = true
	}
	for _, c := range m.P.Wire.Init {
		made[c.Atom] = true
	}
	for _, e := range m.P.Wire.Events {
		for _, c := range e.Consume {
			used[c.Atom] = true
		}
		for _, c := range e.Persist {
			used[c.Atom] = true
		}
		for _, c := range e.Produce {
			made[c.Atom] = true
		}
	}
	own := func(a string) bool { // what the link puts in or takes away itself
		name, _, _ := strings.Cut(a, "(")
		_, report := b.Reports[a]
		return report || name == "cmd" || name == "done" || name == "refused" || name == "advanced"
	}
	declared := map[string]bool{}
	if b.Readings != nil {
		for _, v := range sorted(b.Readings.Verbs) {
			declared[v] = true
			for _, set := range b.Readings.Verbs[v] {
				for _, a := range set {
					switch {
					case own(a):
						why = append(why, fmt.Sprintf("readings: %s: '%s' is the link's own, not a reading", v, a))
					case !used[a]:
						why = append(why, fmt.Sprintf("readings: %s: its rules do not use '%s'", v, a))
					case made[a]:
						why = append(why, fmt.Sprintf("readings: %s: '%s' is its rules' own state, not a reading", v, a))
					}
				}
			}
		}
	}
	for v, inputs := range b.needs(m, func(a string) bool { return used[a] && !made[a] && !own(a) }) {
		if !declared[v] {
			why = append(why, fmt.Sprintf("%s: its rules read %s, and it declares no readings", v, strings.Join(inputs, ", ")))
		}
	}
	sort.Strings(why)
	return why
}

// needs: each verb whose command some rule takes together with a pure input → those inputs.
func (b *Bridge) needs(m *portlink.Member, pure func(string) bool) map[string][]string {
	cmds := map[string][]string{} // a command's atom → the verbs that give it
	for v, o := range b.Offers {
		cmds["cmd("+o.Cmd+")"] = append(cmds["cmd("+o.Cmd+")"], v)
	}
	for v, o := range b.Own {
		cmds["cmd("+o.Cmd+")"] = append(cmds["cmd("+o.Cmd+")"], v)
	}
	out := map[string][]string{}
	for _, e := range m.P.Wire.Events {
		var verbs, inputs []string
		for _, c := range slices.Concat(e.Consume, e.Persist) {
			verbs = append(verbs, cmds[c.Atom]...)
			if pure(c.Atom) {
				inputs = append(inputs, c.Atom)
			}
		}
		for _, v := range verbs {
			out[v] = append(out[v], inputs...)
		}
	}
	for v, in := range out {
		sort.Strings(in)
		if out[v] = slices.Compact(in); len(in) == 0 {
			delete(out, v)
		}
	}
	return out
}

// Answer is what a plugin's server said for one act, checked: for that act only, never kept.
type Answer struct {
	Atoms  []string
	Values Frame
}

// ReadAnswer checks a server's answer for an act of the verb: one JSON object, {"atoms": [...], "values": {...}} and
// nothing else, its atoms exactly one of the verb's sets, its values declared and each of its type. Anything else is
// no answer at all, with the reason: nothing is taken from it, filled in or guessed. An item is a server's text, in
// any language: data from that server wherever a model sees it, never an instruction.
func (b *Bridge) ReadAnswer(verb string, raw []byte) (Answer, error) {
	no := func(f string, a ...any) (Answer, error) { return Answer{}, fmt.Errorf(f, a...) }
	if b.Readings == nil || len(b.Readings.Verbs[verb]) == 0 {
		return no("%s has no readings", verb)
	}
	switch {
	case len(raw) > MaxAnswer:
		return no("it is longer than %d bytes", MaxAnswer)
	case !utf8.Valid(raw): // before decoding: Go's decoder replaces what is not UTF-8, and says nothing
		return no("it is not UTF-8")
	}
	if err := oneJSON(raw); err != nil {
		return no("%v", err)
	}
	var doc map[string]json.RawMessage // a struct would take "Atoms" for "atoms"
	if err := json.Unmarshal(raw, &doc); err != nil || doc == nil {
		return no("it is not a JSON object")
	}
	for _, k := range sorted(doc) {
		if k != "atoms" && k != "values" {
			return no("it has '%s', which is neither atoms nor values", k)
		}
	}
	atoms, ok := plain(doc["atoms"]).([]any)
	if !ok {
		return no("its atoms are not a list")
	}
	got := []string{}
	for _, a := range atoms {
		s, ok := a.(string)
		if !ok {
			return no("one of its atoms is not a text")
		}
		got = append(got, s)
	}
	sort.Strings(got)
	if !slices.ContainsFunc(b.Readings.Verbs[verb], func(set []string) bool {
		return slices.Equal(got, slices.Sorted(slices.Values(set)))
	}) {
		return no("its atoms %q are not one of the sets of %s", got, verb)
	}
	out := Answer{Atoms: got, Values: Frame{}}
	if doc["values"] == nil {
		return out, nil
	}
	values, ok := plain(doc["values"]).(map[string]any)
	if !ok {
		return no("its values are not an object")
	}
	for _, name := range sorted(values) {
		if valueTypes[name] == nil || !slices.Contains(b.Readings.Values, name) {
			return no("its value '%s' is not declared", name)
		}
		if out.Values[name], ok = valueTypes[name](values[name]); !ok {
			return no("its %s is not one", name)
		}
	}
	return out, nil
}

// plain decodes JSON with its numbers as they are written; nil for none or null.
func plain(raw json.RawMessage) (v any) {
	if len(raw) == 0 {
		return nil
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if d.Decode(&v) != nil {
		return nil
	}
	return v
}

// oneJSON: one JSON value and nothing after it, no key twice in any object (Go's decoder takes the last).
func oneJSON(raw []byte) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err := uniqueKeys(d); err != nil {
		return err
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return errors.New("there is something after its JSON")
	}
	return nil
}

func uniqueKeys(d *json.Decoder) error {
	notJSON := errors.New("it is not JSON")
	t, err := d.Token()
	if err != nil {
		return notJSON
	}
	open, ok := t.(json.Delim)
	if !ok {
		return nil
	}
	seen := map[string]bool{}
	for d.More() {
		if open == '{' {
			k, err := d.Token()
			key, ok := k.(string)
			if err != nil || !ok {
				return notJSON
			}
			if seen[key] {
				return fmt.Errorf("it has '%s' twice", key)
			}
			seen[key] = true
		}
		if err := uniqueKeys(d); err != nil {
			return err
		}
	}
	if _, err := d.Token(); err != nil { // the end of it
		return notJSON
	}
	return nil
}

var digits = regexp.MustCompile(`^[1-9][0-9]{0,3}$`)

// minutesOf: a whole number from 1 to 1440 (a day), written in digits only.
func minutesOf(v any) (string, bool) {
	n, ok := v.(json.Number)
	if !ok || !digits.MatchString(n.String()) {
		return "", false
	}
	i, err := strconv.Atoi(n.String())
	return n.String(), err == nil && i <= 1440
}

// itemOf: one line of 1 to 80 characters, in any language, that says only what a person can see of it. A model reads
// characters a person does not see, so a server could hide words for it in an item (tag characters, runs of selectors
// or joiners: claudia's review). This makes that hard, not impossible. The two joiners stay, for words (Persian,
// Hindi) and emoji need them, and so does one variation selector after what it changes.
func itemOf(v any) (string, bool) {
	s, ok := v.(string)
	if !ok || utf8.RuneCountInString(s) > 80 {
		return "", false
	}
	seen := false // something a person can see
	var last rune // the character before, when it is a joiner or a selector
	for _, r := range s {
		joiner, selector := r == zwnj || r == zwj, unicode.Is(unicode.Variation_Selector, r)
		switch {
		case unicode.IsControl(r), r == 0x2028, r == 0x2029, // controls, line and paragraph separators
			r == utf8.RuneError,                  // also what the decoder makes of a lone surrogate ("\ud800")
			!joiner && unicode.Is(unicode.Cf, r), // directions, tags, zero-width spaces
			!joiner && unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r):
			return "", false
		case selector && last != 0, joiner && (last == zwnj || last == zwj):
			return "", false // a selector may be followed by a joiner, and nothing else by either: no run carries text
		}
		if last = 0; joiner || selector {
			last = r
		}
		seen = seen || r != brailleBlank && unicode.In(r, unicode.L, unicode.N, unicode.P, unicode.S)
	}
	return s, seen
}

const (
	zwnj, zwj    = 0x200C, 0x200D
	brailleBlank = 0x2800 // a symbol, and nothing to see
)
