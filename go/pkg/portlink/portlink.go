// Package portlink is a prototype of the link between separately certified Metis images in one process (nina-live's
// ontology and plugin design, subject s-968cccb5; nina-live design/ontology/PROTOTYPE.md). Each member of each image
// runs on its own runtime handle (internal/rt); the link carries atoms between their ports, translating through each
// plugin's bridge (ontology.yaml). Nothing here is wired into metishome or Nina.
//
// The data flow is the "copy" one: a person's request goes straight to the specialist that offers it, and the
// persona's director gets a copy of what was done (noted). A request that does not come from a person (a plugin's,
// the model's proposal, the director's own) is admitted by the director first. Who may ask is the ontology's table.
package portlink

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/metis-lang-dev/metis-agent/go/internal/rt"
	"gopkg.in/yaml.v3"
)

// Member is one program on its own runtime.
type Member struct {
	Name string
	P    *rt.Program
}

// Open loads a member's artifact directory (an image's members/<name>: ground.wire and its sidecar).
func Open(name, dir string) (*Member, error) {
	p, err := rt.Load(dir)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	m := &Member{Name: name, P: p}
	have, err := m.Counts()
	if err != nil {
		return nil, err
	}
	var lines []string // the sidecar's init, where the wire did not already hold it
	for _, a := range sortedKeys(p.Init) {
		if d := p.Init[a] - have[a]; d > 0 {
			lines = append(lines, fmt.Sprintf("+%s %d", a, d))
		}
	}
	if len(lines) > 0 {
		if _, err := p.Do(lines...); err != nil {
			return nil, fmt.Errorf("%s: its init: %w", name, err)
		}
	}
	return m, nil
}

func (m *Member) Close() { m.P.Close() }

// Counts is the member's state.
func (m *Member) Counts() (map[string]int, error) {
	cs, err := m.P.Counts()
	if err != nil {
		return nil, err
	}
	out := map[string]int{}
	for _, c := range cs {
		if c.N > 0 {
			out[c.Atom] = c.N
		}
	}
	return out, nil
}

// Beat asserts the atoms, steps the rules to quiescence, and gives the rules fired and the state after. A beat that
// does not settle in 64 steps is an error.
func (m *Member) Beat(atoms ...string) (fired []string, state map[string]int, err error) {
	snap, serr := m.P.Snapshot()
	if serr != nil {
		return nil, nil, fmt.Errorf("%s: %w", m.Name, serr)
	}
	defer func() { // a beat that fails leaves the member as it was before it
		if err != nil {
			if rerr := m.P.Restore(snap); rerr != nil {
				err = fmt.Errorf("%w (and its state could not be restored: %v)", err, rerr)
			}
		}
	}()
	if len(atoms) > 0 {
		lines := make([]string, len(atoms))
		for i, a := range atoms {
			lines[i] = "+" + a + " 1"
		}
		if _, err = m.P.Do(lines...); err != nil {
			return nil, nil, fmt.Errorf("%s: %w", m.Name, err)
		}
	}
	for i := 0; ; i++ {
		res, ev, err := m.P.Step()
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", m.Name, err)
		}
		if res != rt.Fired {
			break
		}
		if ev.Kind == "clause" {
			fired = append(fired, strings.SplitN(ev.Name, "[", 2)[0])
		}
		if i == 64 {
			return nil, nil, fmt.Errorf("%s: no quiescence after 64 steps", m.Name)
		}
	}
	state, err = m.Counts()
	return fired, state, err
}

// Take retracts the atoms that are held (the host has acted on them) and says which were.
func (m *Member) Take(atoms ...string) (map[string]bool, error) {
	st, err := m.Counts()
	if err != nil {
		return nil, err
	}
	had := map[string]bool{}
	var lines []string
	for _, a := range atoms {
		if n := st[a]; n > 0 && !had[a] {
			had[a] = true
			lines = append(lines, fmt.Sprintf("-%s %d", a, n))
		}
	}
	if len(lines) > 0 {
		if _, err := m.P.Do(lines...); err != nil {
			return nil, fmt.Errorf("%s: %w", m.Name, err)
		}
	}
	return had, nil
}

func sortedKeys(m map[string]int) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ── the persona's vocabulary and tables (read from its capacity source; an image should carry them: see the handback) ──

// Vocab is the persona's ontology as the link needs it.
type Vocab struct {
	Speaks               map[string]string // vocab, intent → "catalog version"
	Acts, Classes        []string
	Applies, May, Barred map[[2]string]bool
	IsA                  map[string]string
}

var (
	typeRe    = regexp.MustCompile(`(?m)^type (\w+) \{([^}]*)\}`)
	catalogRe = regexp.MustCompile(`(?m)^catalog (\w+) (\d+)\.`)
)

func pairs(src, name string) map[[2]string]bool {
	out := map[[2]string]bool{}
	for _, m := range regexp.MustCompile(`(?m)^`+name+`\((\w+), *(\w+)\)\.`).FindAllStringSubmatch(src, -1) {
		out[[2]string{m[1], m[2]}] = true
	}
	return out
}

// ReadVocab reads the persona's vocabulary: persona/shared/capacity.llp and persona/onto/{vocab,intent}.llp.
func ReadVocab(persona string) (*Vocab, error) {
	b, err := os.ReadFile(filepath.Join(persona, "shared", "capacity.llp"))
	if err != nil {
		return nil, err
	}
	src := string(b)
	v := &Vocab{Speaks: map[string]string{}, IsA: map[string]string{}}
	for _, m := range typeRe.FindAllStringSubmatch(src, -1) {
		switch m[1] {
		case "act":
			v.Acts = strings.Fields(m[2])
		case "class":
			v.Classes = strings.Fields(m[2])
		}
	}
	v.Applies, v.May, v.Barred = pairs(src, "applies"), pairs(src, "may"), pairs(src, "barred")
	for p := range pairs(src, "is_a") {
		v.IsA[p[0]] = p[1]
	}
	for _, k := range []string{"vocab", "intent"} {
		b, err := os.ReadFile(filepath.Join(persona, "onto", k+".llp"))
		if err != nil {
			return nil, err
		}
		if m := catalogRe.FindStringSubmatch(string(b)); m != nil {
			v.Speaks[k] = m[1] + " " + m[2]
		}
	}
	return v, nil
}

// applies: the act applies to the class or to a class above it.
func (v *Vocab) applies(act, class string) bool {
	for c, n := class, 0; c != "" && n < 32; c, n = v.IsA[c], n+1 {
		if v.Applies[[2]string{act, c}] {
			return true
		}
	}
	return false
}

// within: the class is the other, or under it.
func (v *Vocab) within(class, other string) bool {
	for c, n := class, 0; c != "" && n < 32; c, n = v.IsA[c], n+1 {
		if c == other {
			return true
		}
	}
	return false
}

func has(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

// ── a plugin's bridge ──

// Offer: one of the persona's acts on a class, carried out by one of the plugin's intents.
type Offer struct {
	Act    string `yaml:"act"`
	Class  string `yaml:"class"`
	Intent string `yaml:"intent"`
	// Then: an atom of the domain that holds once the act is done (the act's contract: checked against the rules)
	Then string `yaml:"then"`
	// Where: the frame this offer is for (a key's value, or "*" for any value); none: the default for its act and class
	Where map[string]string `yaml:"where"`
	// Effects: this act's own mark (world | state), when it differs from the bridge's (each act is marked on its own)
	Effects string `yaml:"effects"`
}

// fits: the frame meets the offer's condition.
func (o Offer) fits(f map[string]string) bool {
	for k, want := range o.Where {
		if got, ok := f[k]; !ok || (want != "*" && got != want) {
			return false
		}
	}
	return true
}

// Ask: one of the plugin's outcomes, as a request to the director.
type Ask struct {
	When  string `yaml:"when"`
	Act   string `yaml:"act"`
	Class string `yaml:"class"`
	// Frame: what rides with the request (a key → where the plugin's host finds it; "this" is the procedure it is for)
	Frame map[string]string `yaml:"frame"`
	// Must: the report has to be acted on (a wait with no timer never ends): if the model passes it over, this ask is used
	Must bool `yaml:"must"`
}

// Bridge is a plugin domain's ontology.yaml.
type Bridge struct {
	Plugin  string              `yaml:"plugin"`
	Domain  string              `yaml:"domain"`
	Speaks  map[string]string   `yaml:"speaks"`
	Offers  []Offer             `yaml:"offers"`
	Asks    []Ask               `yaml:"asks"`
	Own     []string            `yaml:"own"`
	Words   map[string][]string `yaml:"words"`
	Reasons map[string]string   `yaml:"reasons"`
	Kind    string              `yaml:"kind"` // reads | replays: a bridge that offers and asks nothing says which
	// Effects: world (its acts move something outside: held until the director agrees, confirmed by a reading) | state
	Effects string `yaml:"effects"`
	// OwnEffects: an own verb's mark, when it differs from the bridge's
	OwnEffects map[string]string            `yaml:"own_effects"`
	Confirms   map[string]map[string]string `yaml:"confirms"`
	Ends       []string                     `yaml:"ends"` // its outcomes that end a procedure

	Verbs map[string]string `yaml:"-"` // intent verb → its command atom (intent.yaml's map)
}

// Reasons are the link's own, fixed.
var Reasons = []string{"already", "cannot", "unreachable", "not_allowed", "unconfirmed", "no_plugin", "ambiguous", "held", "director_failed"}

// effectsOf: an offer's mark: its own, else the bridge's. Anything but "state" is held.
func (b *Bridge) effectsOf(o Offer) string {
	if o.Effects != "" {
		return o.Effects
	}
	return b.Effects
}

func (b *Bridge) effectsOfOwn(verb string) string {
	if e := b.OwnEffects[verb]; e != "" {
		return e
	}
	return b.Effects
}

// ReadBridge reads a plugin domain's bridge and checks it as an install would: against the persona's vocabulary and
// tables, and against the domain's own intents and rules. The reasons it is refused; none when it is accepted.
func ReadBridge(v *Vocab, dir string) (*Bridge, []string, error) {
	var b Bridge
	raw, err := os.ReadFile(filepath.Join(dir, "ontology.yaml"))
	if err != nil {
		return nil, nil, err
	}
	if err := yaml.Unmarshal(raw, &b); err != nil {
		return nil, nil, err
	}
	var intent struct {
		Map []struct{ Verb, Atom string } `yaml:"map"`
	}
	if raw, err = os.ReadFile(filepath.Join(dir, "intent.yaml")); err != nil {
		return nil, nil, err
	}
	if err := yaml.Unmarshal(raw, &intent); err != nil {
		return nil, nil, err
	}
	b.Verbs = map[string]string{}
	for _, m := range intent.Map {
		b.Verbs[m.Verb] = m.Atom
	}
	if _, err := os.Stat(filepath.Join(dir, b.Domain+".llp")); err != nil {
		return nil, nil, err
	}
	var src string // the domain's rules: every .llp of its folder, and the lifted bases beside it
	for _, g := range []string{filepath.Join(dir, "*.llp"), filepath.Join(dir, "..", "*_domain.llp")} {
		fs, _ := filepath.Glob(g)
		for _, f := range fs {
			if raw, err := os.ReadFile(f); err == nil {
				src += string(raw) + "\n"
			}
		}
	}
	preds := map[string]bool{}
	for _, m := range regexp.MustCompile(`(?m)^pred (\w+)`).FindAllStringSubmatch(src, -1) {
		preds[m[1]] = true
	}
	state := map[string]bool{} // the domain's own state (an invariant's members): never a report
	for _, m := range regexp.MustCompile(`(?m)^invariant \w+ \(([^)]*)\)`).FindAllStringSubmatch(src, -1) {
		for _, a := range strings.Fields(m[1]) {
			state[a] = true
		}
	}
	// produces: some rule that takes the atom leaves the other
	produces := func(takes, leaves string) bool {
		return regexp.MustCompile(`(?m)^\s*\w+ \[\w+\] :[^\n]*\b` + regexp.QuoteMeta(takes) + `\b[^\n]*-o[^\n]*\b` + regexp.QuoteMeta(leaves) + `\b`).MatchString(src)
	}
	var why []string
	for _, k := range []string{"vocab", "intent"} {
		if b.Speaks[k] != v.Speaks[k] {
			got := b.Speaks[k]
			if got == "" {
				got = "nothing"
			}
			why = append(why, fmt.Sprintf("it speaks %s '%s', this Nina has '%s'", k, got, v.Speaks[k]))
		}
	}
	if len(b.Offers) == 0 && len(b.Asks) == 0 && b.Kind != "reads" && b.Kind != "replays" {
		why = append(why, "it offers nothing and asks nothing, and does not say it only reads or replays")
	}
	known := func(kind, act, class string) bool {
		if !has(v.Acts, act) {
			why = append(why, fmt.Sprintf("%s: act '%s' is not in Nina's vocabulary (%s)", kind, act, strings.Join(v.Acts, " ")))
			return false
		}
		if !has(v.Classes, class) {
			why = append(why, fmt.Sprintf("%s: class '%s' is not in Nina's vocabulary (%s)", kind, class, strings.Join(v.Classes, " ")))
			return false
		}
		if !v.applies(act, class) {
			why = append(why, fmt.Sprintf("%s: '%s' does not apply to a %s in Nina's ontology: her director would never admit it", kind, act, class))
		}
		return true
	}
	seen := map[string]bool{}
	for _, o := range b.Offers {
		key := fmt.Sprint(o.Act, " ", o.Class, " ", o.Where)
		if seen[key] {
			why = append(why, fmt.Sprintf("offers: '%s' on a %s is offered twice for the same frame", o.Act, o.Class))
		}
		seen[key] = true
		if !known("offers", o.Act, o.Class) {
			continue
		}
		cmd := b.Verbs[o.Intent]
		if cmd == "" {
			why = append(why, fmt.Sprintf("offers: '%s' maps to intent '%s', which the domain does not have", o.Act, o.Intent))
			continue
		}
		if o.Then != "" && !produces(strings.SplitN(cmd, "(", 2)[0], o.Then) {
			why = append(why, fmt.Sprintf("offers: '%s' is said to lead to '%s', and no rule of intent %s does", o.Act, o.Then, o.Intent))
		}
		switch b.effectsOf(o) {
		case "state":
		case "world":
			if b.Confirms[o.Act] == nil {
				why = append(why, fmt.Sprintf("effects: world, and act '%s' has no confirming reading", o.Act))
			}
		case "":
			why = append(why, fmt.Sprintf("offers: '%s' on a %s does not say its effects (world or state): it would never be held", o.Act, o.Class))
		default:
			why = append(why, fmt.Sprintf("offers: '%s': effects '%s' is neither world nor state", o.Act, b.effectsOf(o)))
		}
	}
	if b.Effects != "" && b.Effects != "world" && b.Effects != "state" {
		why = append(why, fmt.Sprintf("effects: '%s' is neither world nor state", b.Effects))
	}
	for _, e := range b.Ends {
		if !preds[e] {
			why = append(why, fmt.Sprintf("ends: '%s' is not something the domain produces", e))
		}
	}
	for _, a := range b.Asks {
		if !known("asks", a.Act, a.Class) {
			continue
		}
		if !v.May[[2]string{"agent", a.Act}] {
			why = append(why, fmt.Sprintf("asks: a plugin may not ask for '%s': her director would always turn it away", a.Act))
		}
		if !preds[a.When] {
			why = append(why, fmt.Sprintf("asks: '%s' is not something the domain produces", a.When))
		} else if state[a.When] {
			why = append(why, fmt.Sprintf("asks: '%s' is the domain's own state, not a report", a.When))
		}
	}
	for _, verb := range b.Own {
		if b.Verbs[verb] == "" {
			why = append(why, fmt.Sprintf("own: intent '%s' is not one of the domain's", verb))
		}
	}
	for _, rule := range sortedKeysS(b.Reasons) {
		if !regexp.MustCompile(`(?m)^\s*` + regexp.QuoteMeta(rule) + ` \[\w+\] :.*-o.*(refused\(|\bno\b)`).MatchString(src) {
			why = append(why, fmt.Sprintf("reasons: '%s' is not a refusing rule of the domain", rule))
		}
		if !has(Reasons, b.Reasons[rule]) {
			why = append(why, fmt.Sprintf("reasons: '%s' is not one of the link's reasons (%s)", b.Reasons[rule], strings.Join(Reasons, " ")))
		}
	}
	return &b, why, nil
}

func sortedKeysS(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortStrings(xs []string) { sort.Strings(xs) }
