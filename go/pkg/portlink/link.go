package portlink

import (
	"fmt"
	"regexp"
	"strings"
	"sync"
)

// Frame is what rides beside an atom: which recipe, which item, how long, what it is for. The rules never see it.
type Frame map[string]string

func (f Frame) with(kv ...string) Frame {
	out := Frame{}
	for k, v := range f {
		out[k] = v
	}
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i+1] != "" {
			out[kv[i]] = kv[i+1]
		}
	}
	return out
}

// Outcome is a request's answer.
type Outcome struct {
	Status string // confirmed | declined
	Reason string // for declined: one of Reasons
	Rule   string // the rule that answered, when a rule did
}

var (
	declined = func(reason string) Outcome { return Outcome{Status: "declined", Reason: reason} }
)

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
	// Report is the host's payload for one of the plugin's reports (how long a wait is): nil for none
	Report func(when string) Frame
}

// Note is a plugin's report waiting for the model: read in the next time slot.
type Note struct {
	Plugin, When string
	Frame        Frame
	Proc         string // the procedure it is about ("": none)
	ask          Ask
}

// Timer is one of her running timers, as the link knows it (the rules hold only a count).
type Timer struct {
	ID      string
	For     string // the procedure it was started for ("": nobody's, e.g. the tea)
	Minutes string
	What    string
}

type proc struct{ plugin, class string }

// Link joins the persona's image and the plugins' images. Its methods may be called from any goroutine: one request
// at a time crosses it (a runtime handle is not safe for concurrent use).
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
	Running []Timer  // her running timers, the oldest first
	Beats   map[string]int

	mu      sync.Mutex
	admits  map[[3]string]bool // (role, act, class) the director's image admits: its ground events, read once
	procs   map[string]proc    // the procedures under way, by their id
	current map[string]string  // plugin → its procedure under way
	nproc   int
	ntimer  int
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

// ── who may ask: the director's image, as it was certified ──

var bindRe = regexp.MustCompile(`(\w+)=(\w+)`)

// allowed: the director's image has a ground admission of this act on this class for this role. The tables are read
// from the image's own events (the rules as grounded at the build), never from a source that may have changed since.
func (l *Link) allowed(role, act, class string) bool {
	if l.admits == nil {
		l.admits = map[[3]string]bool{}
		for _, e := range l.Director.P.Events {
			rule := strings.SplitN(e.Name, "[", 2)[0]
			if !strings.HasPrefix(rule, "admit") {
				continue
			}
			b := map[string]string{}
			for _, m := range bindRe.FindAllStringSubmatch(e.Name, -1) {
				b[m[1]] = m[2]
			}
			c := b["C"]
			switch rule { // her own members' classes are in the rule, not a variable
			case "admit_timer":
				c = "timer"
			case "admit_list":
				c = "consumable"
			}
			l.admits[[3]string{b["R"], b["A"], c}] = true
		}
	}
	return l.admits[[3]string{role, act, class}]
}

// applies: the image admits the act on the class for somebody.
func (l *Link) applies(act, class string) bool {
	l.allowed("", "", "")
	for k := range l.admits {
		if k[1] == act && k[2] == class {
			return true
		}
	}
	return false
}

// ── the director ──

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

// agrees puts a request to the director as the role: whether it admits it.
func (l *Link) agrees(act, class, role, cause string) (bool, string, error) {
	l.log(role, "director", fmt.Sprintf("asked(%s,%s)", act, class), cause)
	out, err := l.director(cause, fmt.Sprintf("asked(%s,%s)", act, class), fmt.Sprintf("acting(%s)", role))
	if err != nil {
		return false, "", err
	}
	for _, o := range out {
		if strings.HasPrefix(o, "turned_away(") {
			return false, "not_allowed", nil
		}
	}
	if len(out) == 0 {
		return false, "cannot", nil
	}
	return true, "", nil
}

// admit: a request that is not a person's (a plugin's, the model's) is carried out only if the director admits it.
func (l *Link) admit(act, class, role string, f Frame, cause string) (Outcome, error) {
	ok, reason, err := l.agrees(act, class, role, cause)
	if err != nil {
		return Outcome{}, err
	}
	if !ok {
		l.log("link", role, "declined: "+reason, cause)
		return declined(reason), nil
	}
	o, err := l.carry(act, class, f, cause)
	if err == nil {
		l.log("link", role, o.Status+" "+o.Reason, cause)
	}
	return o, err
}

// ── carrying an act out ──

// offer: the one plugin whose bridge offers the act on the class (or a class above it) for this frame. The frame may
// name the plugin (an act on a procedure under way goes to the plugin that owns it).
func (l *Link) offer(act, class string, f Frame) (*Plugin, Offer, string) {
	var who *Plugin
	var the Offer
	n := 0
	for _, name := range pluginNames(l.Plugins) {
		if f["plugin"] != "" && f["plugin"] != name {
			continue
		}
		best := -1 // the most particular offer that fits the frame: a condition beats the default
		for _, o := range l.Plugins[name].Bridge.Offers {
			if o.Act == act && l.V.within(class, o.Class) && o.fits(f) && len(o.Where) > best {
				best, who, the = len(o.Where), l.Plugins[name], o
			}
		}
		if best >= 0 {
			n++
		}
	}
	switch {
	case n == 0:
		return nil, the, "no_plugin"
	case n > 1:
		return nil, the, "ambiguous"
	}
	return who, the, ""
}

// irreversible: carrying it out moves something outside that cannot be taken back (the plugin's bridge says its
// effects are the world's). Such an act is held until the director agrees.
func (l *Link) irreversible(act, class string, f Frame) bool {
	if class == "timer" || class == "consumable" {
		return false
	}
	p, _, _ := l.offer(act, class, f)
	return p != nil && p.Bridge.Effects == "world"
}

func pluginNames(m map[string]*Plugin) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sortStrings(out)
	return out
}

// carry gives an act to whoever carries it out: her own member, or the one plugin whose bridge offers it.
func (l *Link) carry(act, class string, f Frame, cause string) (Outcome, error) {
	switch class {
	case "timer":
		return l.timer(act, f, cause)
	case "consumable":
		return l.list(act, f, cause)
	}
	// an act on a procedure under way belongs to the plugin that owns it
	if f["plugin"] == "" && f["for"] != "" {
		if p, ok := l.procs[f["for"]]; ok {
			f = f.with("plugin", p.plugin)
		}
	}
	who, o, reason := l.offer(act, class, f)
	if who == nil {
		l.log("link", "nobody", fmt.Sprintf("%s on a %s: %s", act, class, reason), cause)
		return declined(reason), nil
	}
	name := who.Bridge.Plugin
	out, err := l.call(name, o.Intent, f, cause)
	if err != nil || out.Status != "confirmed" {
		return out, err
	}
	switch act { // a procedure begins and ends: the link keeps which plugin's it is
	case "start":
		if l.V.within(o.Class, "procedure") || l.V.within(class, "procedure") {
			l.begin(name, class)
		}
	case "stop":
		if id := l.current[name]; id != "" {
			if err := l.end(id, "stopped", false); err != nil {
				return out, err
			}
		}
	}
	return out, nil
}

func (l *Link) begin(plugin, class string) {
	if l.procs == nil {
		l.procs, l.current = map[string]proc{}, map[string]string{}
	}
	l.nproc++
	id := fmt.Sprintf("p%d", l.nproc)
	l.procs[id], l.current[plugin] = proc{plugin, class}, id
	l.log("link", "link", "procedure "+id+" of "+plugin+" begins", "")
}

// end: the procedure is over: its timers are cancelled and its waiting reports dropped; when it ended by itself
// (told), the director hears that it is over.
func (l *Link) end(id, how string, told bool) error {
	p, ok := l.procs[id]
	if !ok {
		return nil
	}
	delete(l.procs, id)
	if l.current[p.plugin] == id {
		delete(l.current, p.plugin)
	}
	l.log("link", "link", "procedure "+id+" "+how, "")
	var keep []Timer
	for _, t := range l.Running {
		if t.For != id {
			keep = append(keep, t)
			continue
		}
		if _, _, err := l.beat(l.Timers, "to_timers(stop)"); err != nil {
			return err
		}
		if _, err := l.Timers.Take("cancelled", "to_timers(stop)"); err != nil {
			return err
		}
		l.log("link", "timers", "stop "+t.ID, "its procedure "+id+" "+how)
	}
	l.Running = keep
	var notes []Note
	for _, n := range l.Notes {
		if n.Proc != id {
			notes = append(notes, n)
		} else {
			l.log("link", "model", "report dropped: "+n.When, "its procedure "+id+" "+how)
		}
	}
	l.Notes = notes
	if told {
		return l.observe(fmt.Sprintf("noted(stop,%s)", p.class), "procedure "+id+" "+how, Frame{})
	}
	return nil
}

func (l *Link) timer(act string, f Frame, cause string) (Outcome, error) {
	fired, _, err := l.beat(l.Timers, fmt.Sprintf("to_timers(%s)", act))
	if err != nil {
		return Outcome{}, err
	}
	if _, err := l.Timers.Take("set", "cancelled", fmt.Sprintf("to_timers(%s)", act)); err != nil {
		return Outcome{}, err
	}
	if len(fired) == 0 {
		l.log("link", "timers", act+": no rule took it", cause)
		return declined("cannot"), nil
	}
	switch act {
	case "start":
		l.ntimer++
		t := Timer{ID: fmt.Sprintf("t%d", l.ntimer), For: f["for"], Minutes: f["minutes"], What: f["what"]}
		l.Running = append(l.Running, t)
		l.log("link", "timers", fmt.Sprintf("start %s (%s min, for %q)", t.ID, t.Minutes, t.For), cause)
	case "stop": // the one named, else the newest that is nobody's
		at := -1
		for i, t := range l.Running {
			if (f["id"] != "" && t.ID == f["id"]) || (f["id"] == "" && t.For == "") {
				at = i
			}
		}
		if at < 0 && len(l.Running) > 0 {
			at = len(l.Running) - 1
		}
		if at >= 0 {
			l.log("link", "timers", "stop "+l.Running[at].ID, cause)
			l.Running = append(l.Running[:at:at], l.Running[at+1:]...)
		}
	}
	return Outcome{Status: "confirmed", Rule: fired[0]}, nil
}

func (l *Link) list(act string, f Frame, cause string) (Outcome, error) {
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
	case st["removed"] > 0:
		var keep []string
		for _, x := range l.List {
			if x != f["item"] {
				keep = append(keep, x)
			}
		}
		l.List = keep
	case st["there"] > 0:
		return Outcome{Status: "declined", Reason: "already", Rule: fired[0]}, nil
	default:
		return declined("cannot"), nil // no rule took it: nothing happened
	}
	return Outcome{Status: "confirmed", Rule: fired[0]}, nil
}

// safely runs a plugin host's part: its panic is an error, not the end of the process.
func safely(what string, f func()) (err error) {
	defer func() {
		if e := recover(); e != nil {
			err = fmt.Errorf("%s panicked: %v", what, e)
		}
	}()
	f()
	return nil
}

// call is one of a plugin's intents: its rules decide; its reports become requests through the bridge's asks, or
// notes for the model.
func (l *Link) call(plugin, verb string, f Frame, cause string) (Outcome, error) {
	p := l.Plugins[plugin]
	if p == nil {
		return declined("no_plugin"), nil
	}
	cmd := p.Bridge.Verbs[verb]
	if cmd == "" {
		return declined("cannot"), nil
	}
	in := []string{"ask_" + p.Bridge.Domain, cmd}
	if p.Readings != nil {
		if err := safely(plugin+"'s host", func() { in = append(in, p.Readings(verb, f)...) }); err != nil {
			l.log("link", plugin, verb+": "+err.Error(), cause)
			return Outcome{}, err
		}
	}
	l.log("link", plugin, verb, cause)
	fired, st, err := l.beat(p.M, in...)
	if err != nil {
		return Outcome{}, err
	}
	out := withPrefix(st, "done(", "refused(")
	take := append(append([]string{"advanced"}, in...), out...)
	for _, a := range p.Bridge.Asks {
		take = append(take, a.When)
	}
	take = append(take, p.Bridge.Ends...)
	if _, err := p.M.Take(take...); err != nil {
		return Outcome{}, err
	}
	if st["advanced"] > 0 && p.Advanced != nil {
		if err := safely(plugin+"'s host", p.Advanced); err != nil {
			return Outcome{}, err
		}
	}
	rule := ""
	if len(fired) > 0 {
		rule = fired[len(fired)-1]
	}
	var o Outcome
	switch {
	case len(out) == 0:
		o = declined("cannot") // no rule took it
	case strings.HasPrefix(out[0], "refused("):
		reason := p.Bridge.Reasons[rule]
		if reason == "" {
			reason = "cannot"
		}
		o = Outcome{Status: "declined", Reason: reason, Rule: rule}
	default:
		o = Outcome{Status: "confirmed", Rule: rule}
	}
	l.log(plugin, "link", o.Status+" "+o.Reason+" ("+rule+")", verb)
	id := l.current[plugin]
	for _, a := range p.Bridge.Asks { // its reports: a request through the bridge, or a note for the model
		if st[a.When] == 0 {
			continue
		}
		fr := f.with("plugin", "")
		delete(fr, "plugin")
		if p.Report != nil {
			var more Frame
			if err := safely(plugin+"'s host", func() { more = p.Report(a.When) }); err != nil {
				return o, err
			}
			for k, v := range more {
				fr[k] = v
			}
		}
		if a.Frame["for"] == "this" {
			fr["for"] = id
		}
		if l.Propose != nil {
			l.Notes = append(l.Notes, Note{Plugin: plugin, When: a.When, Frame: fr, Proc: id, ask: a})
			l.log(plugin, "model", a.When, verb)
		} else if _, err := l.admit(a.Act, a.Class, "agent", fr, plugin+": "+a.When); err != nil {
			return o, err
		}
	}
	for _, e := range p.Bridge.Ends { // the procedure ended by itself
		if st[e] > 0 && id != "" {
			if err := l.end(id, e, true); err != nil {
				return o, err
			}
		}
	}
	return o, nil
}

// Call is one of a plugin's own verbs, from its card (the voice). A verb the bridge offers as one of the ontology's
// acts is not taken here: it comes through Person, where who may ask is looked up.
func (l *Link) Call(plugin, verb string, f Frame, cause string) (Outcome, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	p := l.Plugins[plugin]
	if p == nil {
		return declined("no_plugin"), nil
	}
	if !has(p.Bridge.Own, verb) {
		l.log("card", "link", verb+" is not one of "+plugin+"'s own verbs", cause)
		return declined("not_allowed"), nil
	}
	return l.call(plugin, verb, f.with("for", l.current[plugin]), cause)
}

// Person is a person's request in the ontology's terms.
//
// Who may ask is the director's image's own table, looked up before anything runs. Then the request is copied at the
// input: one copy to the director, one to whoever carries it out. An act that cannot be taken back (the offering
// plugin's effects are the world's) is held until the director agrees; any other goes ahead at once. After it is
// done the director hears so (noted), and what it concludes from that is its own initiative.
func (l *Link) Person(act, class, role string, f Frame) (Outcome, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	cause := fmt.Sprintf("%s: %s on a %s", role, act, class)
	if !l.allowed(role, act, class) {
		reason := "not_allowed"
		if !l.applies(act, class) {
			reason = "cannot"
		}
		l.log(role, "link", "declined at the port: "+reason, cause)
		return declined(reason), nil
	}
	if f == nil {
		f = Frame{}
	}
	hold := l.irreversible(act, class, f)
	ok, reason, err := l.agrees(act, class, role, cause+" (the copy)") // the director's copy, at the input
	if err != nil {
		return Outcome{}, err
	}
	if hold && !ok {
		l.log("link", role, "held, and the director did not agree: "+reason, cause)
		return declined(reason), nil
	}
	o, err := l.carry(act, class, f, cause)
	if err != nil || o.Status != "confirmed" {
		return o, err
	}
	return o, l.observe(fmt.Sprintf("noted(%s,%s)", act, class), cause, f)
}

// observe tells the director what was done or what happened: an observation, never a request. What the director
// concludes from it is its own initiative, carried out by the link (the frame says which procedure it is about).
func (l *Link) observe(atom, cause string, f Frame) error {
	l.log("link", "director", atom, cause)
	out, err := l.director(cause, atom)
	if err != nil {
		return err
	}
	for _, o := range out {
		m := regexp.MustCompile(`^propose\((\w+),(\w+)\)$`).FindStringSubmatch(o)
		if m == nil {
			continue
		}
		res, err := l.carry(m[1], m[2], Frame{"for": f["for"]}, "the director, on "+atom)
		if err != nil {
			return err
		}
		l.log("link", "director", res.Status+" "+res.Reason, "its own: "+o)
	}
	return nil
}

// NextSlot is the model's turn on the notes it was left: each proposal is put to the director as an agent's. A report
// the model passes over is acted on by the bridge's own ask when the bridge says it must be; else it is dropped, and
// the journal says so. One note's error does not lose the others.
func (l *Link) NextSlot() ([]Outcome, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	notes := l.Notes
	l.Notes = nil
	var out []Outcome
	var first error
	for _, n := range notes {
		if n.Proc != "" {
			if _, on := l.procs[n.Proc]; !on { // what it was about is over
				l.log("link", "model", "report dropped: "+n.When, "its procedure "+n.Proc+" is over")
				continue
			}
		}
		var act, class string
		var ok bool
		err := safely("the proposer", func() { act, class, ok = l.Propose(n) })
		if err != nil || !ok {
			if !n.ask.Must {
				l.log("model", "link", "passed over: "+n.When, n.Plugin)
				continue
			}
			l.log("model", "link", "passed over: "+n.When+", which must be acted on: the bridge's own ask is used", n.Plugin)
			act, class = n.ask.Act, n.ask.Class
		}
		o, err := l.admit(act, class, "agent", n.Frame, "the model, on "+n.Plugin+": "+n.When)
		if err != nil {
			if first == nil {
				first = err
			}
			continue
		}
		out = append(out, o)
	}
	return out, first
}

// TimerDue: the oldest of her running timers' time has come.
func (l *Link) TimerDue() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.Running) == 0 {
		return nil
	}
	return l.due(l.Running[0].ID)
}

// TimerDueID: this timer's time has come. Only a timer that was started for a procedure still under way reaches the
// director; any other is hers to say.
func (l *Link) TimerDueID(id string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.due(id)
}

func (l *Link) due(id string) error {
	at := -1
	for i, t := range l.Running {
		if t.ID == id {
			at = i
		}
	}
	if at < 0 {
		l.log("timers", "link", "a ring for "+id+", which does not run", "")
		return nil
	}
	t := l.Running[at]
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
	l.Running = append(l.Running[:at:at], l.Running[at+1:]...)
	if _, on := l.procs[t.For]; t.For == "" || !on {
		l.log("timers", "voice", fmt.Sprintf("%s rang (%s)", t.ID, t.What), "nobody's procedure")
		return nil
	}
	return l.observe("timer_rang", t.ID+" rang, for "+t.For, Frame{"for": t.For})
}
