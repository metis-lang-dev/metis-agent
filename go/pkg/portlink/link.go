package portlink

import (
	"fmt"
	"strings"
)

// Frame is what rides beside an atom: which recipe, which item, how long. The rules never see it.
type Frame map[string]string

// Outcome is a request's answer.
type Outcome struct {
	Status string // confirmed | declined
	Reason string // for declined: one of Reasons
	Rule   string // the rule that answered, when a rule did
}

// Crossing is one line of the link's journal: what crossed, between whom, and why.
type Crossing struct {
	From, To, What, Cause string
}

// Plugin is an installed plugin domain: its bridge, its program on its own runtime, and its host's part.
type Plugin struct {
	Bridge *Bridge
	M      *Member
	// Readings are the atoms the plugin's host asserts for a call (its semantic world's part): nil for none
	Readings func(verb string, frame Frame) []string
	// Advanced: the plugin's `advanced` outcome, for its host
	Advanced func()
}

// Note is a plugin's report waiting for the model: read in the next time slot.
type Note struct {
	Plugin, When string
	Frame        Frame
}

// Link joins the persona's image and the plugins' images.
type Link struct {
	V                       *Vocab
	Director, Timers, Lists *Member
	Plugins                 map[string]*Plugin
	// Propose turns a note into a request (the model's part: a proposal, never a decision). nil: the bridge's own
	// asks are used at once, with no model turn.
	Propose func(Note) (act, class string, ok bool)
	Notes   []Note
	Journal []Crossing
	List    []string // her list's items (her lists' host: the frame's item)
	Beats   map[string]int
}

func (l *Link) log(from, to, what, cause string) {
	l.Journal = append(l.Journal, Crossing{from, to, what, cause})
}

func (l *Link) beat(m *Member, atoms ...string) ([]string, map[string]int, error) {
	if l.Beats == nil {
		l.Beats = map[string]int{}
	}
	l.Beats[m.Name]++
	return m.Beat(atoms...)
}

func withPrefix(st map[string]int, prefixes ...string) []string {
	var out []string
	for _, a := range sortedKeys(st) {
		for _, p := range prefixes {
			if strings.HasPrefix(a, p) {
				out = append(out, a)
				break
			}
		}
	}
	return out
}

// director is one beat of the persona's director; its outputs are taken (the link acts on them).
func (l *Link) director(cause string, atoms ...string) ([]string, error) {
	_, st, err := l.beat(l.Director, atoms...)
	if err != nil {
		return nil, err
	}
	out := withPrefix(st, "propose(", "to_timers(", "to_lists(", "turned_away(")
	if _, err := l.Director.Take(append(append([]string{}, atoms...), out...)...); err != nil {
		return nil, err
	}
	for _, o := range out {
		l.log("director", "link", o, cause)
	}
	return out, nil
}

// admit puts a request to the director, as the role, and carries it out when admitted.
func (l *Link) admit(act, class, role string, f Frame, cause string) (Outcome, error) {
	l.log(role, "director", fmt.Sprintf("asked(%s,%s)", act, class), cause)
	out, err := l.director(cause, fmt.Sprintf("asked(%s,%s)", act, class), fmt.Sprintf("acting(%s)", role))
	if err != nil {
		return Outcome{}, err
	}
	for _, o := range out {
		if strings.HasPrefix(o, "turned_away(") {
			return Outcome{Status: "declined", Reason: "not_allowed", Rule: "bar"}, nil
		}
	}
	if len(out) == 0 {
		return Outcome{Status: "declined", Reason: "cannot"}, nil
	}
	return l.carry(act, class, f, cause)
}

// carry gives an act to whoever carries it out: her own member, or the one plugin whose bridge offers it.
func (l *Link) carry(act, class string, f Frame, cause string) (Outcome, error) {
	switch class {
	case "timer":
		fired, _, err := l.beat(l.Timers, fmt.Sprintf("to_timers(%s)", act))
		if err != nil {
			return Outcome{}, err
		}
		if _, err := l.Timers.Take("set", "cancelled", fmt.Sprintf("to_timers(%s)", act)); err != nil {
			return Outcome{}, err
		}
		l.log("link", "timers", act, cause)
		if len(fired) == 0 {
			return Outcome{Status: "declined", Reason: "cannot"}, nil
		}
		return Outcome{Status: "confirmed", Rule: fired[0]}, nil
	case "consumable":
		reading := "unlisted"
		if has(l.List, f["item"]) {
			reading = "listed"
		}
		fired, st, err := l.beat(l.Lists, fmt.Sprintf("to_lists(%s)", act), reading)
		if err != nil {
			return Outcome{}, err
		}
		if _, err := l.Lists.Take("listed", "unlisted", "added", "there", "removed", fmt.Sprintf("to_lists(%s)", act)); err != nil {
			return Outcome{}, err
		}
		l.log("link", "lists", act+" "+f["item"], cause)
		switch {
		case st["added"] > 0:
			l.List = append(l.List, f["item"])
			return Outcome{Status: "confirmed", Rule: fired[0]}, nil
		case st["there"] > 0:
			return Outcome{Status: "declined", Reason: "already", Rule: fired[0]}, nil
		case len(fired) > 0:
			return Outcome{Status: "confirmed", Rule: fired[0]}, nil
		}
		return Outcome{Status: "declined", Reason: "cannot"}, nil
	}
	var who *Plugin
	var intent string
	n := 0
	for _, name := range pluginNames(l.Plugins) {
		// the most particular offer that fits the frame: a condition beats the default
		best := -1
		for _, o := range l.Plugins[name].Bridge.Offers {
			if o.Act == act && l.V.within(class, o.Class) && o.fits(f) && len(o.Where) > best {
				best, who, intent = len(o.Where), l.Plugins[name], o.Intent
			}
		}
		if best >= 0 {
			n++
		}
	}
	switch {
	case n == 0:
		return Outcome{Status: "declined", Reason: "no_plugin"}, nil
	case n > 1:
		return Outcome{Status: "declined", Reason: "ambiguous"}, nil
	}
	return l.Call(who.Bridge.Plugin, intent, f, cause)
}

func pluginNames(m map[string]*Plugin) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sortStrings(out)
	return out
}

// Call is one of a plugin's own intents: from its card (the voice), or from the bridge. Its rules decide; its
// reports become requests through the bridge's asks, or notes for the model.
func (l *Link) Call(plugin, verb string, f Frame, cause string) (Outcome, error) {
	p := l.Plugins[plugin]
	if p == nil {
		return Outcome{Status: "declined", Reason: "no_plugin"}, nil
	}
	cmd := p.Bridge.Verbs[verb]
	if cmd == "" {
		return Outcome{Status: "declined", Reason: "cannot"}, nil
	}
	in := []string{"ask_" + p.Bridge.Domain, cmd}
	if p.Readings != nil {
		in = append(in, p.Readings(verb, f)...)
	}
	l.log("link", plugin, verb, cause)
	fired, st, err := l.beat(p.M, in...)
	if err != nil {
		return Outcome{}, err
	}
	out := withPrefix(st, "done(", "refused(")
	var events []string
	for _, a := range p.Bridge.Asks {
		if st[a.When] > 0 {
			events = append(events, a.When)
		}
	}
	if _, err := p.M.Take(append(append(append([]string{"advanced", "finished"}, in...), out...), events...)...); err != nil {
		return Outcome{}, err
	}
	if st["advanced"] > 0 && p.Advanced != nil {
		p.Advanced()
	}
	for _, a := range p.Bridge.Asks {
		if st[a.When] == 0 {
			continue
		}
		if l.Propose != nil { // the model reads it in the next slot
			l.Notes = append(l.Notes, Note{plugin, a.When, f})
			l.log(plugin, "model", a.When, verb)
		} else if _, err := l.admit(a.Act, a.Class, "agent", f, plugin+": "+a.When); err != nil {
			return Outcome{}, err
		}
	}
	rule := ""
	if len(fired) > 0 {
		rule = fired[len(fired)-1]
	}
	switch {
	case len(out) == 0:
		return Outcome{Status: "declined", Reason: "cannot"}, nil // no rule took it
	case strings.HasPrefix(out[0], "refused("):
		reason := p.Bridge.Reasons[rule]
		if reason == "" {
			reason = "cannot"
		}
		return Outcome{Status: "declined", Reason: reason, Rule: rule}, nil
	}
	return Outcome{Status: "confirmed", Rule: rule}, nil
}

// Person is a person's request in the ontology's terms. Who may ask is the ontology's table, looked up before
// anything runs; then it goes straight to whoever carries it out, and the director gets a copy of what was done.
func (l *Link) Person(act, class, role string, f Frame) (Outcome, error) {
	cause := fmt.Sprintf("%s: %s on a %s", role, act, class)
	if l.V.Barred[[2]string{role, act}] {
		l.log(role, "link", "turned away at the port", cause)
		return Outcome{Status: "declined", Reason: "not_allowed"}, nil
	}
	if !l.V.applies(act, class) {
		return Outcome{Status: "declined", Reason: "cannot"}, nil
	}
	o, err := l.carry(act, class, f, cause)
	if err != nil || o.Status != "confirmed" {
		return o, err
	}
	return o, l.observe(fmt.Sprintf("noted(%s,%s)", act, class), cause)
}

// observe gives the director a copy: an observation, never a request. What the director concludes from it is its
// own initiative, carried out without a second admission (it is the director that decided).
func (l *Link) observe(atom, cause string) error {
	l.log("link", "director", atom, cause)
	out, err := l.director(cause, atom)
	if err != nil {
		return err
	}
	for _, o := range out {
		var act, class string
		if _, err := fmt.Sscanf(strings.NewReplacer("(", " ", ",", " ", ")", " ").Replace(o), "propose %s %s", &act, &class); err == nil {
			if _, err := l.carry(act, class, Frame{}, "the director, on "+atom); err != nil {
				return err
			}
		}
	}
	return nil
}

// NextSlot is the model's turn on the notes it was left: each proposal is put to the director as an agent's.
func (l *Link) NextSlot() ([]Outcome, error) {
	notes := l.Notes
	l.Notes = nil
	var out []Outcome
	for _, n := range notes {
		act, class, ok := l.Propose(n)
		if !ok {
			continue
		}
		o, err := l.admit(act, class, "agent", n.Frame, "the model, on "+n.Plugin+": "+n.When)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, nil
}

// TimerDue: one of her timers' time has come. The director hears it and may conclude something across domains.
func (l *Link) TimerDue() error {
	_, st, err := l.beat(l.Timers, "due")
	if err != nil {
		return err
	}
	if _, err := l.Timers.Take("rang", "due"); err != nil {
		return err
	}
	if st["rang"] == 0 {
		return nil
	}
	return l.observe("timer_rang", "a timer rang")
}
