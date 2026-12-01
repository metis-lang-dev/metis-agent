// Package ontolink joins Nina's ontology, which runs in her composition's own director, to whatever carries a deed
// out: a plugin on a runtime of its own, or a skill of the composition that its host runs. It speaks the ontology's
// terms only: a deed on a class, asked by a role. The director decides; the link never reads a permission or a mark
// from a table of its own, and never from a plugin.
//
// It replaces pkg/portlink's prototype vocabulary (acts, classes, a bridge's own "effects"). Design: nina-narratives
// ontology/RUNTIME.md (subject s-968cccb5).
package ontolink

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/metis-lang-dev/metis-agent/go/pkg/portlink"
)

// Tables are the ontology's relations as the director's image grounded them at its build: read from the image's own
// events, never from a source that may have changed since.
type Tables struct {
	Applying map[[2]string]bool // (deed, class): the deed makes sense on the class
	Mild     map[[2]string]bool // ... and is easily taken back
	Lasting  map[[2]string]bool // ... or is not: held and weighed
	Allowed  map[[3]string]bool // (role, deed, class): the role may ask it
	Binds    map[string]bool    // a match that may be reasoned about as the class
	Hints    map[string]bool    // a match that only helps to hear a word
	Classes  map[string]bool
	Preds    map[string]bool   // every atom name the image's rules know
	Above    map[string]string // class → the class one step above it (from the ontology's source: for finding who offers, never for permission)
}

var bindRe = regexp.MustCompile(`(\w+)=(\w+)`)
var atomRe = regexp.MustCompile(`\b([a-z_]+)\(`)

// ReadTables reads the director's image. ontology: the folder of the ontology's source, for the class tree only.
func ReadTables(director *portlink.Member, ontology string) (*Tables, error) {
	rules := make([]string, len(director.P.Events))
	for i, e := range director.P.Events {
		rules[i] = e.Name
	}
	return TablesOf(rules, ontology)
}

// TablesOf: the same, from the names of the director's ground rules (metishome's GateOf gives the running one's).
func TablesOf(rules []string, ontology string) (*Tables, error) {
	t := &Tables{Applying: map[[2]string]bool{}, Mild: map[[2]string]bool{}, Lasting: map[[2]string]bool{}, Allowed: map[[3]string]bool{},
		Binds: map[string]bool{}, Hints: map[string]bool{}, Classes: map[string]bool{}, Preds: map[string]bool{}, Above: map[string]string{}}
	for _, name := range rules {
		rule := strings.SplitN(name, "[", 2)[0]
		b := map[string]string{}
		for _, m := range bindRe.FindAllStringSubmatch(name, -1) {
			b[m[1]] = m[2]
		}
		dk := [2]string{b["D"], b["K"]}
		switch rule {
		case "admit":
			t.Applying[dk], t.Mild[dk] = true, true
			t.Allowed[[3]string{b["R"], b["D"], b["K"]}] = true
		case "admit_lasting":
			t.Applying[dk], t.Lasting[dk] = true, true
			t.Allowed[[3]string{b["R"], b["D"], b["K"]}] = true
		case "bar":
			t.Applying[dk] = true
		case "bind":
			t.Binds[b["M"]], t.Classes[b["K"]] = true, true
		case "only_hint":
			t.Hints[b["M"]], t.Classes[b["K"]] = true, true
		}
	}
	if len(t.Classes) == 0 || len(t.Applying) == 0 {
		return nil, fmt.Errorf("the director's image has no ontology in it (no admit and no bind events)")
	}
	raw, err := os.ReadFile(filepath.Join(ontology, "classes", "facts.llp"))
	if err != nil {
		return nil, err
	}
	for _, m := range regexp.MustCompile(`is_a\((\w+), (\w+)\)`).FindAllStringSubmatch(string(raw), -1) {
		t.Above[m[1]] = m[2]
	}
	fs, _ := filepath.Glob(filepath.Join(ontology, "*", "*.llp"))
	for _, f := range fs {
		if raw, err := os.ReadFile(f); err == nil {
			for _, m := range regexp.MustCompile(`(?m)^pred (\w+)`).FindAllStringSubmatch(string(raw), -1) {
				t.Preds[m[1]] = true
			}
		}
	}
	return t, nil
}

// within: the class, or one above it.
func (t *Tables) within(class, other string) bool {
	for c, n := class, 0; c != "" && n < 64; c, n = t.Above[c], n+1 {
		if c == other {
			return true
		}
	}
	return false
}

// Offer: one of a plugin's verbs, as a deed on one of her classes.
type Offer struct {
	Deed  string            `yaml:"deed"`
	Class string            `yaml:"class"`
	Where map[string]string `yaml:"where"` // what of the frame tells it from the domain's other verbs for this deed
	// Default: the verb her own proposal means when several verbs are one deed and it says nothing more (so it has no
	// where; at most one for a deed on a class). Hers false: a verb her own proposals never use (nothing can show what
	// an infrared key did).
	Default bool   `yaml:"default"`
	Hers    *bool  `yaml:"hers"`
	Cmd     string `yaml:"cmd"` // a plugin the link runs: its command (cmd(X) in, done(X) or refused(X) out)
	// Takes: for her own proposals only, the verb's slot → the shared name in the frame that fills it. A proposal
	// whose name is missing is not carried out, never with an empty value or a default. A lasting deed on one thing
	// (not a procedure: the class says which) needs it: without it her proposal could not say which thing.
	Takes map[string]string `yaml:"takes"`
}

// shared are the names a frame may give her proposals' slots from (nina-narratives ontology/PORTING.md).
var shared = map[string]bool{"what": true}

// which: a lasting deed on one particular thing, which the class alone does not name.
func (t *Tables) which(deed, class string) bool {
	return t.Lasting[[2]string{deed, class}] && !t.within(class, "procedure")
}

// Own: one of a plugin's verbs that is no deed of hers.
type Own struct {
	Cmd     string `yaml:"cmd"`
	Effects string `yaml:"effects"` // state: easily taken back; anything else is declined (the director cannot agree to it)
}

// Report: what one of a plugin's reports is to her.
type Report struct {
	Edges    []string `yaml:"edges"`
	Readings []string `yaml:"readings"`
	Idea     []string `yaml:"idea"`  // at most one: a deed and a class
	Noted    []string `yaml:"noted"` // a deed and a class that happened by itself
	Waits    bool     `yaml:"waits"` // it opens a wait of the procedure under way
	Frame    []string `yaml:"frame"` // the values it takes (Readings.Values, or its host's)
}

type Concept struct {
	Match string `yaml:"match"`
	Class string `yaml:"class"`
}

// Bridge is everything she needs to know about a plugin or a skill, in her terms.
type Bridge struct {
	Plugin   string              `yaml:"plugin"`
	Domain   string              `yaml:"domain"`
	Ontology string              `yaml:"ontology"`
	Concepts map[string]Concept  `yaml:"concepts"`
	Offers   map[string]Offer    `yaml:"offers"`
	Own      map[string]Own      `yaml:"own"`
	Reports  map[string]Report   `yaml:"reports"`
	Noted    map[string][]string `yaml:"noted"`
	Kind     string              `yaml:"kind"` // reads | replays, for one that offers nothing
	Readings *Readings           `yaml:"readings"`

	Verbs map[string]bool `yaml:"-"` // the domain's own verbs (its intent.yaml)
}

func sorted[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// check: the reasons a bridge is refused; none when it is accepted.
func (b *Bridge) check(t *Tables, speaks string, verbs, slots map[string]bool) []string {
	var why []string
	if speaks != "" && b.Ontology != speaks {
		why = append(why, fmt.Sprintf("it speaks '%s', this Nina has '%s'", b.Ontology, speaks))
	}
	usable := map[string]bool{}
	for _, n := range sorted(b.Concepts) {
		c := b.Concepts[n]
		switch {
		case !t.Classes[c.Class]:
			why = append(why, fmt.Sprintf("concept %s: '%s' is not one of her classes: a plugin adds none", n, c.Class))
		case t.Binds[c.Match]:
			usable[c.Class] = true
		case !t.Hints[c.Match]:
			why = append(why, fmt.Sprintf("concept %s: '%s' is not a match she knows", n, c.Match))
		}
	}
	if len(b.Offers) == 0 && len(b.Own) == 0 && b.Kind != "reads" && b.Kind != "replays" {
		why = append(why, "it offers nothing, and does not say it only reads or replays")
	}
	seen := map[string]bool{}
	for _, v := range sorted(b.Offers) {
		o := b.Offers[v]
		dk := [2]string{o.Deed, o.Class}
		switch {
		case !t.Applying[dk]:
			why = append(why, fmt.Sprintf("%s: '%s' does not apply to a %s in her ontology", v, o.Deed, o.Class))
		case !t.Mild[dk] && !t.Lasting[dk]:
			why = append(why, fmt.Sprintf("%s: '%s' a %s is not marked mild or lasting: it would never be carried out", v, o.Deed, o.Class))
		}
		if len(b.Concepts) > 0 && !usable[o.Class] {
			why = append(why, fmt.Sprintf("%s: it offers a deed on %s, and none of its concepts is that class (exactly, or wholly under it)", v, o.Class))
		}
		key := o.Deed + " " + o.Class + " " + whereKey(o.Where)
		if seen[key] {
			why = append(why, fmt.Sprintf("%s: '%s' a %s is offered twice (no where tells them apart)", v, o.Deed, o.Class))
		}
		seen[key] = true
		if o.Default && len(o.Where) > 0 {
			why = append(why, fmt.Sprintf("%s: the default is the verb with no where", v))
		}
		if o.Default && o.Hers != nil && !*o.Hers {
			why = append(why, fmt.Sprintf("%s: it is her default, and not hers", v))
		}
		for _, slot := range sorted(o.Takes) {
			if !shared[o.Takes[slot]] {
				why = append(why, fmt.Sprintf("%s: takes '%s', which is no shared name", v, o.Takes[slot]))
			}
			if slots != nil && !slots[slot] {
				why = append(why, fmt.Sprintf("%s: takes fills '%s', which is not one of the domain's slots", v, slot))
			}
		}
		if verbs != nil && !verbs[v] {
			why = append(why, fmt.Sprintf("%s is not one of the domain's verbs", v))
		}
	}
	for _, v := range sorted(b.Own) {
		if verbs != nil && !verbs[v] {
			why = append(why, fmt.Sprintf("own: %s is not one of the domain's verbs", v))
		}
	}
	if verbs != nil && b.Kind == "" {
		for _, v := range sorted(verbs) {
			if _, ok := b.Offers[v]; !ok {
				if _, ok := b.Own[v]; !ok {
					why = append(why, fmt.Sprintf("its verb %s is neither offered nor its own", v))
				}
			}
		}
	}
	why = append(why, b.checkReadings()...)
	pair := func(what string, dk []string) {
		if len(dk) != 0 && (len(dk) != 2 || !t.Applying[[2]string{dk[0], dk[1]}]) {
			why = append(why, fmt.Sprintf("%s: %v is not a deed that applies to one of her classes", what, dk))
		}
	}
	for _, r := range sorted(b.Reports) {
		m := b.Reports[r]
		for _, a := range append(append([]string{}, m.Edges...), m.Readings...) {
			if n := atomRe.FindStringSubmatch(a); n == nil || !t.Preds[n[1]] {
				why = append(why, fmt.Sprintf("report %s: '%s' is not an atom of her ontology", r, a))
			}
		}
		pair("report "+r+", its idea", m.Idea)
		pair("report "+r+", noted", m.Noted)
	}
	for _, c := range sorted(b.Noted) {
		pair("noted "+c, b.Noted[c])
	}
	return why
}

// intentOf: a domain's verbs and slots.
func intentOf(dir string) (verbs, slots map[string]bool, err error) {
	var intent struct {
		Verbs []struct {
			Verb string `yaml:"verb"`
		} `yaml:"verbs"`
		Slots map[string]yaml.Node `yaml:"slots"`
	}
	raw, err := os.ReadFile(filepath.Join(dir, "intent.yaml"))
	if err != nil {
		return nil, nil, err
	}
	if err := yaml.Unmarshal(raw, &intent); err != nil {
		return nil, nil, err
	}
	verbs, slots = map[string]bool{}, map[string]bool{}
	for _, v := range intent.Verbs {
		verbs[v.Verb] = true
	}
	for s := range intent.Slots {
		slots[s] = true
	}
	return verbs, slots, nil
}

// ReadBridge reads a plugin's bridge.yaml and checks it as an install would. speaks: this Nina's ontology
// ("nina_ontology 2"); "" not to check it.
func ReadBridge(t *Tables, dir, speaks string) (*Bridge, []string, error) {
	var b Bridge
	raw, err := os.ReadFile(filepath.Join(dir, "bridge.yaml"))
	if err != nil {
		return nil, nil, err
	}
	if err := yaml.Unmarshal(raw, &b); err != nil {
		return nil, nil, err
	}
	verbs, slots, err := intentOf(dir)
	if err != nil {
		return nil, nil, err
	}
	b.Verbs = verbs
	return &b, b.check(t, speaks, verbs, slots), nil
}

// ReadSkills reads ontology/skills.yaml: the composition's own skills as deeds on classes. Each becomes a bridge whose
// plugin is the domain; its host carries the deeds out. devices: the composition's folder, for each domain's verbs, and
// for the bridge.yaml of each domain that has one (it is checked as any bridge is). A domain with both is an error:
// one of them would be wrong.
func ReadSkills(t *Tables, file, devices string) (map[string]*Bridge, []string, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, nil, err
	}
	var doc map[string]yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, nil, err
	}
	out, why := map[string]*Bridge{}, []string{}
	own, _ := filepath.Glob(filepath.Join(devices, "*", "bridge.yaml"))
	for _, f := range own {
		dir := filepath.Dir(f)
		dom := filepath.Base(dir)
		if _, both := doc[dom]; both {
			return nil, nil, fmt.Errorf("%s has a bridge.yaml and an entry in %s: one of them would be wrong", dom, filepath.Base(file))
		}
		b, no, err := ReadBridge(t, dir, "")
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", dom, err)
		}
		for _, w := range no {
			why = append(why, dom+": "+w)
		}
		if b.Domain != dom {
			why = append(why, fmt.Sprintf("%s: its bridge says it is %s", dom, b.Domain))
		}
		out[dom] = b
	}
	for _, dom := range sorted(doc) {
		if _, err := os.Stat(filepath.Join(devices, dom)); os.IsNotExist(err) {
			continue // a skill of a domain this composition has not (the persona alone); HomeGate refuses one it has and cannot read
		}
		n := doc[dom]
		b := &Bridge{Plugin: dom, Domain: dom, Offers: map[string]Offer{}, Own: map[string]Own{}}
		if n.Kind == yaml.ScalarNode {
			b.Kind = n.Value
		} else {
			for i := 0; i+1 < len(n.Content); i += 2 {
				verb, v := n.Content[i].Value, n.Content[i+1] // .Value: a bare ON or OFF stays the text it is
				if v.Kind == yaml.ScalarNode {
					b.Own[verb] = Own{Effects: "state"} // reads
					continue
				}
				if len(v.Content) != 2 {
					why = append(why, fmt.Sprintf("%s %s: not a deed and a class", dom, verb))
					continue
				}
				b.Offers[verb] = Offer{Deed: v.Content[0].Value, Class: v.Content[1].Value}
			}
		}
		verbs, slots, err := intentOf(filepath.Join(devices, dom))
		if err != nil {
			return nil, nil, err
		}
		b.Verbs = verbs
		for _, w := range b.check(t, "", verbs, slots) {
			if !strings.Contains(w, "is offered twice") { // a skill may have several verbs for one deed (a frame tells them apart)
				why = append(why, dom+": "+w)
			}
		}
		out[dom] = b
	}
	return out, why, nil
}
