package portlink

import (
	"errors"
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
	Status string // admitted (Ask: go ahead) | confirmed | declined | failed
	Reason string // for declined and failed: one of Reasons
	Rule   string // the rule that answered, when a rule did
	Act    string // for failed: what was asked, so the voice can ask about it
	Class  string
}

// ErrDirectorFailed: the director could not be asked (an error, not a "no"). Every act fails then, the ones easily
// taken back too, and the model is told so it can clarify (the user, 2026-12-01).
var ErrDirectorFailed = errors.New("portlink: the director failed")

func directorFailed(act, class string) Outcome {
	return Outcome{Status: "failed", Reason: "director_failed", Act: act, Class: class}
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
	Wait         string // ... and which of its waits ("": none)
	ask          Ask
}

// Timer is one of her running timers, as the link knows it (the rules hold only a count).
type Timer struct {
	ID      string
	For     string // the procedure it was started for ("": nobody's, e.g. the tea)
	Wait    string // which wait of that procedure ("": none)
	Minutes string
	What    string
}

type proc struct {
	plugin, class string
	waits         int  // how many waits it has had: the last is w<waits>
	waiting       bool // the last one is still open
}

func (p proc) wait() string {
	if !p.waiting {
		return ""
	}
	return fmt.Sprintf("w%d", p.waits)
}

// Ticket is an admitted request, between Ask and Done: the choice made once (which plugin, which offer, which
// procedure), so that what was held and what is carried out are the same thing.
type Ticket struct {
	ID                             int
	Role, Plugin, Verb, Act, Class string
	Proc                           string // the procedure it begins or is about ("": none)
	Held                           bool   // it was held until the director agreed
	Read                           bool   // a question or one of the plugin's own verbs: no act of the ontology
}

type ticket struct {
	Ticket
	p     *Plugin
	offer Offer
	f     Frame
	began string // the procedure this request began (undone if it is not done)
	prev  string // the plugin's procedure before that
}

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
	tickets map[int]*ticket // asked, not yet done
	nticket int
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

// knows: the director's image admits something for the role. One it names nowhere is nobody's, for a plugin's own verbs
// too.
func (l *Link) knows(role string) bool {
	l.allowed("", "", "")
	for k := range l.admits {
		if k[0] == role {
			return true
		}
	}
	return false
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

// agrees puts a request to the director as the role. Agreement is to THIS act on this class: something else the
// director proposes in the same beat is not agreement. An error is a failure of the director, never a "no".
func (l *Link) agrees(act, class, role, cause string) (bool, string, error) {
	l.log(role, "director", fmt.Sprintf("asked(%s,%s)", act, class), cause)
	out, err := l.director(cause, fmt.Sprintf("asked(%s,%s)", act, class), fmt.Sprintf("acting(%s)", role))
	if err != nil {
		l.log("director", "link", "FAILED: "+err.Error(), cause)
		return false, "", fmt.Errorf("%w: %v", ErrDirectorFailed, err)
	}
	reason := "held"
	for _, o := range out {
		switch {
		case o == fmt.Sprintf("propose(%s,%s)", act, class),
			class == "timer" && o == fmt.Sprintf("to_timers(%s)", act),
			class == "consumable" && o == fmt.Sprintf("to_lists(%s)", act):
			return true, "", nil
		case strings.HasPrefix(o, "turned_away("):
			reason = "not_allowed"
		}
	}
	return false, reason, nil
}

// ── choosing who carries an act out, once ──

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

func own(class string) bool { return class == "timer" || class == "consumable" } // her own members carry these out

// choose: the plugin and the offer for an act, decided once. An act on a procedure under way (the frame's `for`)
// belongs to the plugin that owns it.
func (l *Link) choose(act, class string, f Frame) (Frame, *Plugin, Offer, string) {
	if own(class) {
		return f, nil, Offer{}, ""
	}
	if f["plugin"] == "" && f["for"] != "" {
		if p, ok := l.procs[f["for"]]; ok {
			f = f.with("plugin", p.plugin)
		}
	}
	who, o, reason := l.offer(act, class, f)
	return f, who, o, reason
}

func pluginNames(m map[string]*Plugin) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sortStrings(out)
	return out
}

// open makes the ticket for an act whose plugin and offer are chosen: a start of a procedure begins it here, before
// anything runs, so that what the plugin reports during the act is already tied to it.
func (l *Link) open(role, act, class string, f Frame, who *Plugin, o Offer, held bool) *ticket {
	if l.tickets == nil {
		l.tickets = map[int]*ticket{}
	}
	l.nticket++
	t := &ticket{Ticket: Ticket{ID: l.nticket, Role: role, Verb: o.Intent, Act: act, Class: class, Held: held}, p: who, offer: o, f: f}
	if who != nil {
		t.Plugin = who.Bridge.Plugin
		if act == "start" && (l.V.within(o.Class, "procedure") || l.V.within(class, "procedure")) {
			t.prev = l.current[t.Plugin]
			t.began = l.begin(t.Plugin, class)
			t.Proc = t.began
		} else if f["for"] != "" {
			t.Proc = f["for"]
		} else {
			t.Proc = l.current[t.Plugin]
		}
	}
	l.tickets[t.ID] = t
	return t
}

// gate is the way in for a request in the ontology's terms: who may ask (the director's image's own table), the
// director's copy at the input, and the hold. An act whose effects are not known to be easily taken back is held
// until the director agrees to it; any other goes ahead whatever the director says. A director that FAILS fails
// every act. who and o: the plugin and offer when the caller has chosen them (Ask); nil to choose here.
func (l *Link) gate(role, act, class string, f Frame, who *Plugin, o Offer, cause string) (*ticket, Outcome, error) {
	if !l.allowed(role, act, class) {
		reason := "not_allowed"
		if !l.applies(act, class) {
			reason = "cannot"
		}
		l.log(role, "link", "declined at the port: "+reason, cause)
		return nil, declined(reason), nil
	}
	if f == nil {
		f = Frame{}
	}
	why := ""
	if who == nil {
		f, who, o, why = l.choose(act, class, f)
	}
	held := who != nil && who.Bridge.effectsOf(o) != "state"
	ok, reason, err := l.agrees(act, class, role, cause+" (the copy)") // the director's copy, at the input
	if err != nil {
		return nil, directorFailed(act, class), err
	}
	if held && !ok {
		l.log("link", role, "held, and the director did not agree: "+reason, cause)
		return nil, declined(reason), nil
	}
	if who == nil && !own(class) {
		l.log("link", "nobody", fmt.Sprintf("%s on a %s: %s", act, class, why), cause)
		return nil, declined(why), nil
	}
	return l.open(role, act, class, f, who, o, held), Outcome{Status: "admitted"}, nil
}

// run carries a ticket's act out: her own member, or the plugin chosen for it.
func (l *Link) run(t *ticket, cause string) (Outcome, error) {
	switch t.Class {
	case "timer":
		return l.timer(t.Act, t.f, cause)
	case "consumable":
		return l.list(t.Act, t.f, cause)
	}
	return l.call(t.Plugin, t.offer.Intent, t.f, cause)
}

// finish closes a ticket with what became of its act. Done: a stop ends the procedure, a resume ends its wait, and
// (told) the director hears noted(act, class). Not done: a procedure the request began is undone.
func (l *Link) finish(t *ticket, o Outcome, told bool, cause string) error {
	if _, open := l.tickets[t.ID]; !open {
		l.log("link", "link", fmt.Sprintf("ticket %d was already closed: nothing more is done", t.ID), cause)
		return nil
	}
	delete(l.tickets, t.ID)
	if o.Status != "confirmed" {
		if t.began != "" {
			l.undo(t)
		}
		return nil
	}
	switch t.Act {
	case "stop":
		if t.Proc != "" {
			if err := l.end(t.Proc, "stopped", false); err != nil {
				return err
			}
		}
	case "resume":
		if err := l.waitOver(t.Proc, "resumed"); err != nil {
			return err
		}
	}
	if !told {
		return nil
	}
	return l.observe(fmt.Sprintf("noted(%s,%s)", t.Act, t.Class), cause, t.f)
}

// act: gate's ticket, carried out and closed (her own path; Ask and Done are the same in two steps).
func (l *Link) act(t *ticket, told bool, cause string) (Outcome, error) {
	o, err := l.run(t, cause)
	if err != nil {
		l.finish(t, Outcome{Status: "failed"}, false, cause)
		return o, err
	}
	return o, l.finish(t, o, told, cause)
}

// admit: a request that is not a person's (a plugin's, the model's) is carried out only if the director agrees to it.
func (l *Link) admit(act, class, role string, f Frame, cause string) (Outcome, error) {
	if act == "start" && class == "timer" && f["for"] != "" { // one timer for one wait
		for _, t := range l.Running {
			if t.For == f["for"] && t.Wait == f["wait"] {
				l.log("link", role, "declined: already (this wait has its timer, "+t.ID+")", cause)
				return declined("already"), nil
			}
		}
	}
	ok, reason, err := l.agrees(act, class, role, cause)
	if err != nil {
		return directorFailed(act, class), err
	}
	if !ok {
		if reason == "held" {
			reason = "cannot"
		}
		l.log("link", role, "declined: "+reason, cause)
		return declined(reason), nil
	}
	o, err := l.own(act, class, f, cause)
	if err == nil {
		l.log("link", role, o.Status+" "+o.Reason, cause)
	}
	return o, err
}

// own carries out an act the director has agreed to or proposed itself: chosen once, no second question.
func (l *Link) own(act, class string, f Frame, cause string) (Outcome, error) {
	f, who, o, why := l.choose(act, class, f)
	if who == nil && !own(class) {
		l.log("link", "nobody", fmt.Sprintf("%s on a %s: %s", act, class, why), cause)
		return declined(why), nil
	}
	return l.act(l.open("director", act, class, f, who, o, false), false, cause)
}

// ── procedures and their waits ──

func (l *Link) begin(plugin, class string) string {
	if l.procs == nil {
		l.procs, l.current = map[string]proc{}, map[string]string{}
	}
	l.nproc++
	id := fmt.Sprintf("p%d", l.nproc)
	l.procs[id], l.current[plugin] = proc{plugin: plugin, class: class}, id
	l.log("link", "link", "procedure "+id+" of "+plugin+" begins", "")
	return id
}

// undo: the request that began a procedure was not done.
func (l *Link) undo(t *ticket) {
	delete(l.procs, t.began)
	if l.current[t.Plugin] == t.began {
		if t.prev != "" {
			l.current[t.Plugin] = t.prev
		} else {
			delete(l.current, t.Plugin)
		}
	}
	l.dropFor(t.began, "", "it did not begin")
	l.log("link", "link", "procedure "+t.began+" did not begin", "")
}

// dropFor cancels the timers and drops the waiting reports of a procedure (wait "": all of them; else that wait's).
func (l *Link) dropFor(id, wait, how string) error {
	var keep []Timer
	for _, t := range l.Running {
		if t.For != id || (wait != "" && t.Wait != wait) {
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
		if n.Proc != id || (wait != "" && n.Wait != wait) {
			notes = append(notes, n)
		} else {
			l.log("link", "model", "report dropped: "+n.When, "its procedure "+id+" "+how)
		}
	}
	l.Notes = notes
	return nil
}

// waitOver: the procedure goes on: its open wait is closed, with that wait's timers and reports.
func (l *Link) waitOver(id, how string) error {
	p, ok := l.procs[id]
	if !ok || !p.waiting {
		return nil
	}
	w := p.wait()
	p.waiting = false
	l.procs[id] = p
	l.log("link", "link", "procedure "+id+": wait "+w+" is over", how)
	return l.dropFor(id, w, how)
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
	if err := l.dropFor(id, "", how); err != nil {
		return err
	}
	if told {
		return l.observe(fmt.Sprintf("noted(stop,%s)", p.class), "procedure "+id+" "+how, Frame{})
	}
	return nil
}

// ── her own members ──

func (l *Link) timer(act string, f Frame, cause string) (Outcome, error) {
	at := -1
	if act == "stop" { // which one, BEFORE anything runs: the one named, else the newest that is nobody's, else the newest
		for i, t := range l.Running {
			if (f["id"] != "" && t.ID == f["id"]) || (f["id"] == "" && t.For == "") {
				at = i
			}
		}
		if f["id"] != "" && at < 0 {
			l.log("link", "timers", "stop "+f["id"]+": it does not run", cause)
			return declined("cannot"), nil
		}
		if at < 0 && len(l.Running) > 0 {
			at = len(l.Running) - 1
		}
	}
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
		t := Timer{ID: fmt.Sprintf("t%d", l.ntimer), For: f["for"], Wait: f["wait"], Minutes: f["minutes"], What: f["what"]}
		l.Running = append(l.Running, t)
		l.log("link", "timers", fmt.Sprintf("start %s (%s min, for %q %s)", t.ID, t.Minutes, t.For, t.Wait), cause)
	case "stop":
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
		wait := ""
		if a.Frame["for"] == "this" && id != "" { // the report opens a wait of the procedure
			pr := l.procs[id]
			pr.waits, pr.waiting = pr.waits+1, true
			l.procs[id] = pr
			wait = pr.wait()
			fr["for"], fr["wait"] = id, wait
		}
		if l.Propose != nil {
			l.Notes = append(l.Notes, Note{Plugin: plugin, When: a.When, Frame: fr, Proc: id, Wait: wait, ask: a})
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
// acts is not taken here: it comes through Person, where who may ask is looked up. An own verb is not an act of the
// ontology, so the director cannot agree to it: one whose effects are not known to be easily taken back is declined.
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
	if p.Bridge.effectsOfOwn(verb) != "state" {
		l.log("card", "link", verb+", one of "+plugin+"'s own verbs, is not marked as easily taken back: it must be offered as an act", cause)
		return declined("held"), nil
	}
	return l.call(plugin, verb, f.with("for", l.current[plugin]), cause)
}

// Person is a person's request in the ontology's terms: the gate, the act, and what the director hears of it.
// A director that fails gives the outcome "failed" (director_failed) with the act and class, and nothing is run.
func (l *Link) Person(act, class, role string, f Frame) (Outcome, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	cause := fmt.Sprintf("%s: %s on a %s", role, act, class)
	t, o, err := l.gate(role, act, class, f, nil, Offer{}, cause)
	if errors.Is(err, ErrDirectorFailed) {
		return o, nil
	}
	if err != nil || t == nil {
		return o, err
	}
	return l.act(t, true, cause)
}

// Ask is the first of two steps for a host that carries the act out itself (metishome: the package runs in its own
// composition): one of a plugin's intents, with its slots. It is mapped to ONE offer; then the gate. It returns a
// ticket, or a refusal with its reason; nothing is run and nothing is waited for. A verb that is no act of the
// ontology: a question, or an own verb marked as easily taken back, passes with a ticket that says Read; a replay is
// declined (the request it repeats is asked as itself). A director failure is ErrDirectorFailed, never a refusal.
func (l *Link) Ask(role, plugin, domain, verb string, slots Frame) (Ticket, Outcome, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	cause := fmt.Sprintf("%s: %s of %s", role, verb, plugin)
	p := l.Plugins[plugin]
	if p == nil || p.Bridge.Domain != domain {
		return Ticket{}, declined("no_plugin"), nil
	}
	if role == "" {
		l.log("nobody", "link", "declined at the port: no role", cause)
		return Ticket{}, declined("not_allowed"), nil
	}
	if !l.knows(role) {
		l.log(role, "link", "declined at the port: no table names this role", cause)
		return Ticket{}, declined("not_allowed"), nil
	}
	if p.Bridge.Verbs[verb] == "" {
		l.log(role, "link", "declined at the port: "+plugin+" has no "+verb, cause)
		return Ticket{}, declined("cannot"), nil
	}
	best, the := -1, Offer{}
	for _, o := range p.Bridge.Offers {
		if o.Intent == verb && o.fits(slots) && len(o.Where) > best {
			best, the = len(o.Where), o
		}
	}
	if best < 0 {
		switch {
		case p.Bridge.Kind == "replays":
			l.log(role, "link", verb+" replays an earlier request: ask for that request itself", cause)
			return Ticket{}, declined("cannot"), nil
		case p.Bridge.Kind == "reads", has(p.Bridge.Own, verb) && p.Bridge.effectsOfOwn(verb) == "state":
			l.log(role, "link", verb+": no act of the ontology, passed", cause)
			return Ticket{Role: role, Plugin: plugin, Verb: verb, Read: true}, Outcome{Status: "admitted"}, nil
		case has(p.Bridge.Own, verb):
			return Ticket{}, declined("held"), nil
		}
		return Ticket{}, declined("cannot"), nil
	}
	f := Frame{}.with("plugin", plugin)
	for k, v := range slots {
		f[k] = v
	}
	t, o, err := l.gate(role, the.Act, the.Class, f, p, the, cause)
	if t == nil {
		return Ticket{}, o, err
	}
	return t.Ticket, o, nil
}

// Done is the second step: what became of the ticket's act. It may come late, and twice: only the first counts.
// The director hears noted(act, class) only for an act that was done.
func (l *Link) Done(t Ticket, o Outcome) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if t.Read {
		return nil
	}
	cause := fmt.Sprintf("%s: %s on a %s (ticket %d)", t.Role, t.Act, t.Class, t.ID)
	tk := l.tickets[t.ID]
	if tk == nil {
		l.log("link", "link", fmt.Sprintf("ticket %d is not open: nothing is done", t.ID), cause)
		return nil
	}
	return l.finish(tk, o, true, cause)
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
		res, err := l.own(m[1], m[2], Frame{"for": f["for"]}, "the director, on "+atom)
		if err != nil {
			return err
		}
		l.log("link", "director", res.Status+" "+res.Reason, "its own: "+o)
	}
	return nil
}

// live: what the note is about is still so (its procedure is under way, and its wait still open).
func (l *Link) live(n Note) bool {
	if n.Proc == "" {
		return true
	}
	p, on := l.procs[n.Proc]
	return on && (n.Wait == "" || p.wait() == n.Wait)
}

// NextSlot is the model's turn on the notes it was left: each proposal is put to the director as an agent's. The
// link is NOT held while the model thinks: a person's request goes through meanwhile, and a note is checked again
// afterwards. A report the model passes over is acted on by the bridge's own ask when the bridge says it must be;
// else it is dropped, and the journal says so. One note's error does not lose the others.
func (l *Link) NextSlot() ([]Outcome, error) {
	l.mu.Lock()
	notes := l.Notes
	l.Notes = nil
	propose := l.Propose
	l.mu.Unlock()
	var out []Outcome
	var first error
	for _, n := range notes {
		l.mu.Lock()
		ok := l.live(n)
		if !ok {
			l.log("link", "model", "report dropped: "+n.When, "what it was about is over")
		}
		l.mu.Unlock()
		if !ok {
			continue
		}
		var act, class string
		var said bool
		err := safely("the proposer", func() { act, class, said = propose(n) }) // the model's turn: seconds, unlocked
		l.mu.Lock()
		if !l.live(n) {
			l.log("link", "model", "report dropped: "+n.When, "what it was about ended while the model thought")
			l.mu.Unlock()
			continue
		}
		if err != nil || !said {
			if !n.ask.Must {
				l.log("model", "link", "passed over: "+n.When, n.Plugin)
				l.mu.Unlock()
				continue
			}
			l.log("model", "link", "passed over: "+n.When+", which must be acted on: the bridge's own ask is used", n.Plugin)
			act, class = n.ask.Act, n.ask.Class
		}
		o, err := l.admit(act, class, "agent", n.Frame, "the model, on "+n.Plugin+": "+n.When)
		l.mu.Unlock()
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
	p, on := l.procs[t.For]
	if t.For == "" || !on {
		l.log("timers", "voice", fmt.Sprintf("%s rang (%s)", t.ID, t.What), "nobody's procedure")
		return nil
	}
	if t.Wait != "" && p.wait() != t.Wait {
		l.log("timers", "link", fmt.Sprintf("%s rang for %s of %s, which is over", t.ID, t.Wait, t.For), "")
		return nil
	}
	return l.observe("timer_rang", t.ID+" rang, for "+t.For, Frame{"for": t.For})
}
