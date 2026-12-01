package ontolink

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/metis-lang-dev/metis-agent/go/pkg/metishome"
	"github.com/metis-lang-dev/metis-agent/go/pkg/portlink"
)

// Frame is what rides beside an atom: which room, which recipe, which timer, how long. The rules never see it.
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

// Director is the composition's own director, as the link needs it: one question, as one beat. The atoms go in, the
// rules run to quiescence, and what the beat left that was not there before comes back and is taken away again,
// except the ontology's own memory (going(..)). An error is a FAILURE of the director, never an answer.
type Director interface {
	Question(atoms ...string) ([]string, error)
}

// MemberDirector is the director as a member on its own runtime (a test, or a host with no tick).
type MemberDirector struct{ M *portlink.Member }

func keeps(atom string) bool { return strings.HasPrefix(atom, "going(") }

func (d MemberDirector) Question(atoms ...string) ([]string, error) {
	before, err := d.M.Counts()
	if err != nil {
		return nil, err
	}
	_, after, err := d.M.Beat(atoms...)
	if err != nil {
		return nil, err
	}
	var left, take []string
	for a, n := range after {
		if n > before[a] && !keeps(a) {
			left, take = append(left, a), append(take, a)
		}
	}
	if len(take) > 0 { // all of a kind: a question leaves nothing behind
		lines := make([]string, len(take))
		for i, a := range take {
			lines[i] = fmt.Sprintf("-%s %d", a, after[a]-before[a])
		}
		if _, err := d.M.P.Do(lines...); err != nil {
			return nil, err
		}
	}
	sortStrings(left)
	return left, nil
}

// Outcome is a request's answer.
type Outcome struct {
	// admitted (Ask: go ahead) | confirmed (done) | sent (asked of a device, not yet confirmed by a reading) |
	// declined | doubted (held, and something speaks against it: a person may say yes) | failed | expired
	Status  string
	Reason  string   // declined: not_allowed, unmarked, cannot, no_plugin, held, doubted, refused; failed: director_failed
	Because []string // doubted: the director's reasons
	Deed    string
	Class   string
}

// ErrDirectorFailed: the director could not be asked. Every act of that request fails (the user, 2026-12-01).
var ErrDirectorFailed = errors.New("ontolink: the director failed")

// ErrDirectorBusy: the director is routing: nothing was asked. It is well; the host asks again at a later beat.
var ErrDirectorBusy = metishome.ErrDirectorBusy

// owed is something the director has not been told yet, because it was busy: an act that happened, an edge, a report.
// It is told before anything else is asked, in the order it came, and is never dropped for being late.
type owed struct {
	f     Frame
	cause string
	atoms []string
}

func declined(reason string) Outcome { return Outcome{Status: "declined", Reason: reason} }

// Ticket is an admitted request between Ask and Done: the choice made once.
type Ticket struct {
	ID                              int
	Role, Plugin, Verb, Deed, Class string
	Proc                            string // the procedure it begins or is about ("": none)
	Held                            bool   // it was lasting: weighed, and nothing spoke against it
	Read                            bool   // no deed of hers: a question, or one of the plugin's own verbs
	Doubted                         bool   // it waits for a person's yes, until Expires
	Expires                         time.Time
}

type ticket struct {
	Ticket
	f     Frame
	began string
	prev  string
	sent  bool
}

// Plugin is whatever carries deeds out. M nil: a skill of the composition, which its host runs (Ask and Done only).
type Plugin struct {
	Bridge   *Bridge
	M        *portlink.Member
	Readings func(verb string, f Frame) []string // its host's readings for a call (its own semantic world's part)
	Report   func(report string) Frame           // its host's payload for a report (how long a wait is)
}

// Proposal is one of her own ideas that somebody else must carry out: the host runs it and answers with Done.
type Proposal struct {
	Ticket Ticket
	Frame  Frame
}

// Said is something for her voice: a suggestion (a person decides), an alert, or a proposal of her own that nothing
// here can carry out (cannot: not silence; Why is no_plugin or ambiguous).
type Said struct {
	Kind        string // suggest | alert | cannot
	Deed, Class string
	Why         string
	Because     []string
}

// Note is a question her ontology could not answer, waiting for the model's turn.
type Note struct {
	Atom  string // why(humidity,high), short(food)
	Frame Frame
}

type Crossing struct{ From, To, What, Cause string }

type proc struct {
	plugin, class string
	waits         int
	waiting       bool
}

func (p proc) wait() string {
	if !p.waiting {
		return ""
	}
	return fmt.Sprintf("w%d", p.waits)
}

// Link joins the director to what carries deeds out. Its methods may be called from any goroutine.
type Link struct {
	D       Director
	T       *Tables
	Plugins map[string]*Plugin
	// Reserved: names no plugin may take (Add): the home's own, when the link does not hold them itself.
	Reserved map[string]bool
	// World: the semantic world's readings for a question about the frame's place (at(..), level_is(..), part(..))
	World func(f Frame) []string
	// Carry: one of her own proposals for a skill its host runs. nil: such a proposal is journaled and dropped.
	Carry func(Proposal)
	// Say: a suggestion or an alert, for her voice
	Say func(Said)
	// Propose: the model's turn on a question the ontology left open: a deed on a class, or nothing
	Propose func(Note) (deed, class string, ok bool)
	Now     func() time.Time
	YesFor  time.Duration // how long a person's yes to a doubted deed may come (default two minutes)

	// Log takes each crossing as it happens (the host's own log). nil: they are kept in Journal (a test). With it
	// nothing grows: the link runs as long as the home does, and Context and Notes keep their last 64.
	Log func(Crossing)

	Notes   []Note
	Context []string // what she concluded besides acts: causes, warnings, what stands (for her voice and the log)
	Journal []Crossing
	Beats   map[string]int

	mu      sync.Mutex
	procs   map[string]proc
	current map[string]string
	nproc   int
	tickets map[int]*ticket
	nticket int
	owes    []owed
}

func (l *Link) log(from, to, what, cause string) {
	if l.Log != nil {
		l.Log(Crossing{from, to, what, cause})
		if n := len(l.Context); n > 64 {
			l.Context = append([]string(nil), l.Context[n-64:]...)
		}
		if n := len(l.Notes); n > 64 {
			l.Notes = append([]Note(nil), l.Notes[n-64:]...)
		}
		return
	}
	l.Journal = append(l.Journal, Crossing{from, to, what, cause})
}

func (l *Link) now() time.Time {
	if l.Now != nil {
		return l.Now()
	}
	return time.Now()
}

var atom2 = regexp.MustCompile(`^(\w+)\((\w+),(\w+)\)$`)

func has(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

func person(role string) bool { return role == "owner" || role == "member" || role == "guest" }

// question puts one question to the director with the world's readings for its place.
func (l *Link) question(f Frame, cause string, atoms ...string) ([]string, error) {
	l.beat("director")
	in := append([]string{}, atoms...)
	if l.World != nil {
		in = append(in, l.World(f)...)
	}
	l.log("link", "director", strings.Join(atoms, " "), cause)
	out, err := l.D.Question(in...)
	if errors.Is(err, ErrDirectorBusy) {
		l.log("director", "link", "busy: not asked", cause)
		return nil, ErrDirectorBusy
	}
	if err != nil {
		l.log("director", "link", "FAILED: "+err.Error(), cause)
		return nil, fmt.Errorf("%w: %v", ErrDirectorFailed, err)
	}
	var said []string // what the beat left, less the readings and the question itself
	for _, a := range out {
		if !has(in, a) {
			said = append(said, a)
		}
	}
	l.log("director", "link", strings.Join(said, " "), cause)
	return out, nil
}

// ── a request ──

// Ask: one of a plugin's or a skill's verbs, with its slots, asked by a role. The verb is its deed on its class;
// the director answers. It runs nothing and waits for nothing.
//
//	go                      admitted
//	held, weigh left        admitted (Held): it was weighed and nothing spoke against it
//	held, doubt             a person: doubted, with the reasons, and a ticket a yes may release (Confirm);
//	                        anybody else: declined
//	turned_away             declined: not_allowed
//	no answer               declined: unmarked (the deed is not marked on that class), or cannot
//	the director failed     ErrDirectorFailed, and the outcome "failed"
func (l *Link) Ask(role, plugin, verb string, slots Frame) (Ticket, Outcome, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.ask(role, plugin, verb, slots)
}

func (l *Link) ask(role, plugin, verb string, slots Frame) (Ticket, Outcome, error) {
	cause := fmt.Sprintf("%s: %s of %s", role, verb, plugin)
	p := l.Plugins[plugin]
	if p == nil {
		return Ticket{}, declined("no_plugin"), nil
	}
	if role == "" {
		l.log("nobody", "link", "declined at the port: no role", cause)
		return Ticket{}, declined("not_allowed"), nil
	}
	o, offered := p.Bridge.Offers[verb]
	if !offered {
		own, mine := p.Bridge.Own[verb]
		switch {
		case p.Bridge.Kind == "replays":
			l.log(role, "link", verb+" replays an earlier request: ask for that request itself", cause)
			return Ticket{}, declined("cannot"), nil
		case p.Bridge.Kind == "reads" && p.Bridge.Verbs[verb], mine && own.Effects == "state":
			l.log(role, "link", verb+": no deed of hers, passed", cause)
			return Ticket{Role: role, Plugin: plugin, Verb: verb, Read: true}, Outcome{Status: "admitted"}, nil
		case mine:
			return Ticket{}, declined("held"), nil
		}
		return Ticket{}, declined("cannot"), nil
	}
	f := Frame(slots).with("plugin", plugin)
	err := l.flush() // what she is owed comes first: the answer may depend on it
	var out []string
	if err == nil {
		out, err = l.question(f, cause, fmt.Sprintf("asked(%s,%s)", o.Deed, o.Class), fmt.Sprintf("asker(%s)", role))
	}
	if errors.Is(err, ErrDirectorBusy) {
		return Ticket{}, Outcome{Status: "busy", Reason: "director_busy", Deed: o.Deed, Class: o.Class}, ErrDirectorBusy
	}
	if err != nil {
		return Ticket{}, Outcome{Status: "failed", Reason: "director_failed", Deed: o.Deed, Class: o.Class}, err
	}
	l.keep(out)
	dk := fmt.Sprintf("(%s,%s)", o.Deed, o.Class)
	t := &ticket{Ticket: Ticket{Role: role, Plugin: plugin, Verb: verb, Deed: o.Deed, Class: o.Class}, f: f}
	switch {
	case has(out, "turned_away"+dk):
		return Ticket{}, Outcome{Status: "declined", Reason: "not_allowed", Deed: o.Deed, Class: o.Class}, nil
	case has(out, "doubt"+dk):
		var because []string
		for _, a := range out {
			if strings.HasPrefix(a, "because(") {
				because = append(because, a)
			}
		}
		if !person(role) {
			l.log("link", role, "declined: doubted, and no person asked", cause)
			return Ticket{}, Outcome{Status: "declined", Reason: "doubted", Because: because, Deed: o.Deed, Class: o.Class}, nil
		}
		wait := l.YesFor
		if wait == 0 {
			wait = 2 * time.Minute
		}
		t.Held, t.Doubted, t.Expires = true, true, l.now().Add(wait)
		l.file(t)
		return t.Ticket, Outcome{Status: "doubted", Reason: "doubted", Because: because, Deed: o.Deed, Class: o.Class}, nil
	case has(out, "go"+dk):
	case has(out, "held"+dk) && has(out, "weigh"+dk):
		t.Held = true
	default:
		reason := "cannot"
		if k := [2]string{o.Deed, o.Class}; l.T.Applying[k] && !l.T.Mild[k] && !l.T.Lasting[k] {
			reason = "unmarked"
		}
		l.log("link", role, "declined: no answer ("+reason+")", cause)
		return Ticket{}, Outcome{Status: "declined", Reason: reason, Deed: o.Deed, Class: o.Class}, nil
	}
	l.file(t)
	l.open(t)
	return t.Ticket, Outcome{Status: "admitted", Deed: o.Deed, Class: o.Class}, nil
}

func (l *Link) file(t *ticket) {
	if l.tickets == nil {
		l.tickets = map[int]*ticket{}
	}
	l.nticket++
	t.ID = l.nticket
	l.tickets[t.ID] = t
}

// open: an admitted request. A begin of a procedure begins it here, before anything runs, so that what the plugin
// reports during the act is already tied to it.
func (l *Link) open(t *ticket) {
	if l.procs == nil {
		l.procs, l.current = map[string]proc{}, map[string]string{}
	}
	switch {
	case t.Deed == "begin" && l.T.within(t.Class, "procedure"):
		t.prev = l.current[t.Plugin]
		l.nproc++
		t.began = fmt.Sprintf("p%d", l.nproc)
		l.procs[t.began], l.current[t.Plugin] = proc{plugin: t.Plugin, class: t.Class}, t.began
		t.Proc = t.began
		l.log("link", "link", "procedure "+t.began+" of "+t.Plugin+" begins", "")
	case t.f["for"] != "":
		t.Proc = t.f["for"]
	default:
		t.Proc = l.current[t.Plugin]
	}
	l.tickets[t.ID].Ticket = t.Ticket
}

// Confirm: a person's yes to a doubted deed. It releases only that request, only while it has not expired, and only
// for a role that may ask it. What spoke against it may have changed since: the yes is to what she said then.
func (l *Link) Confirm(t Ticket, role string) (Ticket, Outcome, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	tk := l.tickets[t.ID]
	cause := fmt.Sprintf("%s: yes to %s on a %s (ticket %d)", role, t.Deed, t.Class, t.ID)
	switch {
	case tk == nil || !tk.Doubted:
		l.log(role, "link", "declined: no such doubted request", cause)
		return Ticket{}, declined("cannot"), nil
	case l.now().After(tk.Expires):
		delete(l.tickets, tk.ID)
		l.log(role, "link", "declined: the yes came too late", cause)
		return Ticket{}, Outcome{Status: "expired", Reason: "expired", Deed: tk.Deed, Class: tk.Class}, nil
	case !person(role) || !l.T.Allowed[[3]string{role, tk.Deed, tk.Class}]:
		l.log(role, "link", "declined: not allowed", cause)
		return Ticket{}, declined("not_allowed"), nil
	}
	tk.Doubted, tk.Role = false, role
	l.open(tk)
	l.log(role, "link", "released by a yes", cause)
	return tk.Ticket, Outcome{Status: "admitted", Deed: tk.Deed, Class: tk.Class}, nil
}

// Done: what became of the ticket's act. confirmed: it happened, and the director hears noted(deed, class). sent: it
// was asked of a device, and nothing is noted until Confirmed says a reading showed it. Anything else: it did not
// happen, and a procedure the request began is undone. A second Done, and one for a ticket that is not open, do
// nothing. expired is not proof that nothing happened: only that she was never told.
func (l *Link) Done(t Ticket, o Outcome) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.done(t, o)
}

func (l *Link) done(t Ticket, o Outcome) error {
	if t.Read {
		return nil
	}
	cause := fmt.Sprintf("%s: %s on a %s (ticket %d)", t.Role, t.Deed, t.Class, t.ID)
	tk := l.tickets[t.ID]
	if tk == nil || tk.Doubted {
		l.log("link", "link", fmt.Sprintf("ticket %d is not open: nothing is done", t.ID), cause)
		return nil
	}
	switch o.Status {
	case "sent":
		tk.sent = true
		l.log("link", "link", fmt.Sprintf("ticket %d: sent, not yet confirmed", t.ID), cause)
		return nil
	case "confirmed":
		delete(l.tickets, tk.ID)
		return l.happened(tk, cause)
	}
	delete(l.tickets, tk.ID)
	if tk.began != "" {
		l.unbegin(tk)
		l.log("link", "link", "procedure "+tk.began+" did not begin", cause)
	}
	return nil
}

// unbegin takes back a procedure that did not begin. The plugin's current one changes only if this was it: then it is
// the one before it, if that is still open. A begin after this one now follows the one before it: else its own failure
// would bring back one that never began, or lose one that is open.
func (l *Link) unbegin(tk *ticket) {
	delete(l.procs, tk.began)
	for _, x := range l.tickets {
		if x.prev == tk.began {
			x.prev = tk.prev
		}
	}
	if l.current[tk.Plugin] != tk.began {
		return
	}
	if _, open := l.procs[tk.prev]; open {
		l.current[tk.Plugin] = tk.prev
	} else {
		delete(l.current, tk.Plugin)
	}
}

// beat counts a beat of the director's or a plugin's.
func (l *Link) beat(of string) {
	if l.Beats == nil {
		l.Beats = map[string]int{}
	}
	l.Beats[of]++
}

// Confirmed: a reading showed that a sent act happened.
func (l *Link) Confirmed(t Ticket) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	tk := l.tickets[t.ID]
	if tk == nil || !tk.sent {
		l.log("link", "link", fmt.Sprintf("ticket %d was not sent and open: nothing is noted", t.ID), "")
		return nil
	}
	delete(l.tickets, tk.ID)
	return l.happened(tk, fmt.Sprintf("%s: %s on a %s (ticket %d), confirmed by a reading", t.Role, t.Deed, t.Class, t.ID))
}

// happened: the deed was done: the procedure it ends is over, the wait it ends is closed, and the director hears it.
func (l *Link) happened(tk *ticket, cause string) error {
	switch tk.Deed {
	case "end":
		if _, on := l.procs[tk.Proc]; on {
			delete(l.procs, tk.Proc)
			if l.current[tk.Plugin] == tk.Proc {
				delete(l.current, tk.Plugin)
			}
			l.log("link", "link", "procedure "+tk.Proc+" is over", cause)
		}
	case "resume":
		if p, on := l.procs[tk.Proc]; on && p.waiting {
			l.log("link", "link", "procedure "+tk.Proc+": wait "+p.wait()+" is over", cause)
			p.waiting = false
			l.procs[tk.Proc] = p
		}
	}
	_, err := l.tell(tk.f.with("for", tk.Proc), cause, fmt.Sprintf("noted(%s,%s)", tk.Deed, tk.Class))
	return err
}

// ── what the world and the plugins tell her ──

// Tell gives the director one of the world's edges (became(..), joined(..), ahead(..), short(..), differ(..)) about
// the frame's place, and acts on what she concludes. → the director's conclusions.
func (l *Link) Tell(f Frame, atoms ...string) ([]string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.tell(f, "the world", atoms...)
}

func (l *Link) keep(out []string) {
	for _, a := range out {
		for _, p := range []string{"cause(", "carried(", "foreseen(", "next_up(", "stands(", "overruled(", "unsure(", "wanted_for(", "because", "alert("} {
			if strings.HasPrefix(a, p) {
				l.Context = append(l.Context, a)
			}
		}
	}
}

// tell: nothing is told before what she is already owed. When she is busy it is owed too (no error: it will be told).
func (l *Link) tell(f Frame, cause string, atoms ...string) ([]string, error) {
	if f == nil {
		f = Frame{}
	}
	if len(l.owes) > 0 {
		l.owes = append(l.owes, owed{f, cause, atoms})
		return nil, nil
	}
	out, err := l.told(f, cause, atoms...)
	if errors.Is(err, ErrDirectorBusy) {
		l.owes = append(l.owes, owed{f, cause, atoms})
		return nil, nil
	}
	return out, err
}

// Flush tells the director what she is owed (the host calls it at each beat). ErrDirectorBusy: the rest waits.
func (l *Link) Flush() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.flush()
}

// flush: one that fails is told as failed and dropped (trying it again cannot help); the others are still told. What
// comes up meanwhile is owed behind them.
func (l *Link) flush() (err error) {
	for len(l.owes) > 0 {
		o := l.owes[0]
		_, e := l.told(o.f, o.cause+" (told late)", o.atoms...)
		if errors.Is(e, ErrDirectorBusy) {
			return e
		}
		l.owes = l.owes[1:]
		if e != nil && err == nil {
			err = e
		}
	}
	return err
}

// Owed is how many things the director has still to be told.
func (l *Link) Owed() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.owes)
}

func (l *Link) told(f Frame, cause string, atoms ...string) ([]string, error) {
	out, err := l.question(f, cause, atoms...)
	if err != nil {
		return nil, err
	}
	l.keep(out)
	var because []string
	explained := false
	for _, a := range out {
		if strings.HasPrefix(a, "because") {
			because = append(because, a)
		}
		explained = explained || strings.HasPrefix(a, "cause(") || strings.HasPrefix(a, "carried(") || strings.HasPrefix(a, "idea(") ||
			strings.HasPrefix(a, "propose(") || strings.HasPrefix(a, "suggest(")
	}
	seen := map[string]bool{}
	for _, a := range out {
		m := atom2.FindStringSubmatch(a)
		switch {
		case seen[a]: // two equal conclusions in one beat are one
		case m != nil && m[1] == "propose":
			if err := l.hers(m[2], m[3], f, cause, because); err != nil {
				return out, err
			}
		case m != nil && m[1] == "suggest":
			l.say(Said{Kind: "suggest", Deed: m[2], Class: m[3], Because: because})
		case strings.HasPrefix(a, "alert("):
			l.say(Said{Kind: "alert", Because: []string{a}})
		case (strings.HasPrefix(a, "why(") || strings.HasPrefix(a, "short(")) && !explained:
			l.Notes = append(l.Notes, Note{Atom: a, Frame: f})
			l.log("link", "model", a, "nothing she knows explains it")
		}
		seen[a] = true
	}
	return out, nil
}

func (l *Link) say(s Said) {
	l.log("link", "voice", strings.TrimSpace(s.Kind+" "+s.Deed+" "+s.Class), strings.Join(s.Because, " "))
	if l.Say != nil {
		l.Say(s)
	}
}

// offering: the one plugin offering the deed on the class (or on a class above it); the frame's procedure names it.
func (l *Link) offering(deed, class string, f Frame) (string, string, string) {
	find := func(only string) (who, verb []string, why string) {
		for _, name := range sorted(l.Plugins) {
			if only != "" && name != only {
				continue
			}
			v, no := verbFor(l.Plugins[name].Bridge, l.T, deed, class, f)
			switch {
			case v != "":
				who, verb = append(who, name), append(verb, v)
			case no == "ambiguous": // it offers the deed, and the frame does not say by which verb
				why = no
			}
		}
		return
	}
	var who, verb []string
	why := ""
	if p, ok := l.procs[f["for"]]; ok { // a deed on the procedure itself goes to the plugin that owns it
		who, verb, why = find(p.plugin)
	}
	if len(who) == 0 && why == "" {
		who, verb, why = find("")
	}
	switch {
	case len(who) > 1 || why != "":
		return "", "", "ambiguous"
	case len(who) == 0:
		return "", "", "no_plugin"
	}
	return who[0], verb[0], ""
}

// hers: one of her own proposals. The director has decided: there is no second question. The member's own rules
// still decide whether it can be done; their refusal is final.
func (l *Link) hers(deed, class string, f Frame, cause string, because []string) error {
	plugin, verb, why := l.offering(deed, class, f)
	if plugin == "" {
		l.log("link", "nobody", fmt.Sprintf("her own: %s on a %s: %s", deed, class, why), cause)
		l.say(Said{Kind: "cannot", Deed: deed, Class: class, Why: why, Because: because})
		return nil
	}
	o := l.Plugins[plugin].Bridge.Offers[verb]
	missing := ""
	if len(o.Takes) == 0 && (l.T.which(deed, class) || l.T.which(o.Deed, o.Class)) {
		missing = "what" // which one? The verb has no place to be told, and its default is not hers to take
	}
	for _, slot := range sorted(o.Takes) {
		v := strings.TrimSpace(f[o.Takes[slot]])
		if v == "" {
			missing = o.Takes[slot]
			break
		}
		f = f.with(slot, v)
	}
	if missing != "" {
		l.log("link", "nobody", fmt.Sprintf("her own: %s on a %s by %s %s: no %s", deed, class, plugin, verb, missing), cause)
		l.say(Said{Kind: "cannot", Deed: deed, Class: class, Why: "no " + missing, Because: because})
		return nil
	}
	t := &ticket{Ticket: Ticket{Role: "nina", Plugin: plugin, Verb: verb, Deed: deed, Class: class}, f: f.with("plugin", plugin)}
	l.file(t)
	l.open(t)
	l.log("link", plugin, "her own: "+verb, cause)
	p := l.Plugins[plugin]
	if p.M == nil {
		if l.Carry == nil {
			delete(l.tickets, t.ID)
			l.log("link", "nobody", "no host carries proposals out: dropped", cause)
			return nil
		}
		l.Carry(Proposal{Ticket: t.Ticket, Frame: t.f})
		return nil
	}
	out, err := l.run(p, p.Bridge.Offers[verb].Cmd, verb, t.f, cause)
	if err != nil {
		l.done(t.Ticket, Outcome{Status: "failed"})
		return err
	}
	return l.done(t.Ticket, out)
}

// run: one of a plugin's commands on its own runtime: its rules decide; its reports go to her.
func (l *Link) run(p *Plugin, cmd, verb string, f Frame, cause string) (o Outcome, err error) {
	in := []string{"cmd(" + cmd + ")"}
	name := p.Bridge.Plugin
	defer func() {
		if e := recover(); e != nil {
			o, err = Outcome{}, fmt.Errorf("%s's host panicked: %v", name, e)
		}
	}()
	if p.Readings != nil {
		in = append(in, p.Readings(verb, f)...)
	}
	l.beat(name)
	l.log("link", name, verb, cause)
	before, err := p.M.Counts()
	if err != nil {
		return Outcome{}, err
	}
	_, st, err := p.M.Beat(in...)
	if err != nil {
		return Outcome{}, err
	}
	take := append(append([]string{}, in...), "done("+cmd+")", "refused("+cmd+")", "advanced")
	var reports []string
	for _, r := range sorted(p.Bridge.Reports) {
		take = append(take, r)
		if st[r] > before[r] {
			reports = append(reports, r)
		}
	}
	if _, err := p.M.Take(take...); err != nil {
		return Outcome{}, err
	}
	o = Outcome{Status: "declined", Reason: "refused"}
	if st["done("+cmd+")"] > 0 {
		o = Outcome{Status: "confirmed"}
	}
	l.log(name, "link", o.Status, verb)
	id := l.current[name]
	for _, r := range reports {
		m := p.Bridge.Reports[r]
		fr := f.with("for", id)
		if p.Report != nil {
			about, has := fr["for"]
			for k, v := range p.Report(r) {
				fr[k] = v
			}
			if delete(fr, "for"); has { // the link's own, whatever the report says: which procedure it is about
				fr["for"] = about
			}
		}
		if m.Waits && id != "" {
			pr := l.procs[id]
			pr.waits, pr.waiting = pr.waits+1, true
			l.procs[id] = pr
			fr["wait"] = pr.wait()
		}
		l.log(name, "link", "reports "+r, verb)
		atoms := append(append([]string{}, m.Edges...), m.Readings...)
		if len(m.Noted) == 2 {
			atoms = append(atoms, fmt.Sprintf("noted(%s,%s)", m.Noted[0], m.Noted[1]))
			if m.Noted[0] == "end" && id != "" { // it ended by itself
				delete(l.procs, id)
				delete(l.current, name)
				l.log("link", "link", "procedure "+id+" is over", r)
			}
		}
		if len(m.Idea) == 2 {
			atoms = append(atoms, fmt.Sprintf("idea(%s,%s)", m.Idea[0], m.Idea[1]))
		}
		if len(atoms) > 0 {
			if _, err := l.tell(fr, name+": "+r, atoms...); err != nil {
				return o, err
			}
		}
	}
	return o, nil
}

// Person: a request for a plugin the link runs itself: Ask, the act, Done.
func (l *Link) Person(role, plugin, verb string, f Frame) (Outcome, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	t, o, err := l.ask(role, plugin, verb, f)
	if errors.Is(err, ErrDirectorFailed) || errors.Is(err, ErrDirectorBusy) {
		return o, nil
	}
	if err != nil || o.Status != "admitted" {
		return o, err
	}
	return l.carry(t)
}

// Go: carry out a ticket of a plugin the link runs (after Ask, or after a yes released it).
func (l *Link) Go(t Ticket) (Outcome, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.carry(t)
}

func (l *Link) carry(t Ticket) (Outcome, error) {
	p := l.Plugins[t.Plugin]
	if p == nil || p.M == nil {
		return declined("no_plugin"), fmt.Errorf("%s is not a plugin the link runs: its host carries the deed out and calls Done", t.Plugin)
	}
	cause := fmt.Sprintf("%s: %s of %s", t.Role, t.Verb, t.Plugin)
	var f Frame
	cmd := p.Bridge.Own[t.Verb].Cmd
	if !t.Read {
		tk := l.tickets[t.ID]
		if tk == nil || tk.Doubted {
			return declined("cannot"), nil
		}
		f, cmd = tk.f, p.Bridge.Offers[t.Verb].Cmd
	}
	o, err := l.run(p, cmd, t.Verb, f.with("for", l.current[t.Plugin]), cause)
	if err != nil {
		l.done(t, Outcome{Status: "failed"})
		return o, err
	}
	o.Deed, o.Class = t.Deed, t.Class
	return o, l.done(t, o)
}

// WaitOver: what a procedure waited on is over (its timer rang). The host names the procedure and the wait the timer
// was started for: only a wait that is still that procedure's open one reaches the director.
func (l *Link) WaitOver(procID, wait string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	p, on := l.procs[procID]
	if !on || p.wait() == "" || p.wait() != wait {
		l.log("timers", "link", fmt.Sprintf("a ring for %s of %s, which is over: nothing is told", wait, procID), "")
		return nil
	}
	_, err := l.tell(Frame{"for": procID}, "the wait "+wait+" of "+procID+" is over", fmt.Sprintf("over_for(%s)", p.class))
	return err
}

// NextSlot is the model's turn on what the ontology left open. Its proposal is hers (an idea): the director decides
// whether she does it or asks. The link is not held while the model thinks.
func (l *Link) NextSlot() error {
	l.mu.Lock()
	notes, propose := l.Notes, l.Propose
	l.Notes = nil
	l.mu.Unlock()
	var first error
	for _, n := range notes {
		if propose == nil {
			continue
		}
		var deed, class string
		var ok bool
		func() {
			defer func() { recover() }()
			deed, class, ok = propose(n)
		}()
		l.mu.Lock()
		if !ok {
			l.log("model", "link", "passed over: "+n.Atom, "")
		} else if !l.T.Applying[[2]string{deed, class}] {
			l.log("model", "link", fmt.Sprintf("proposed %s on a %s, which makes no sense: dropped", deed, class), n.Atom)
		} else if _, err := l.tell(n.Frame, "the model, on "+n.Atom, fmt.Sprintf("idea(%s,%s)", deed, class)); err != nil && first == nil {
			first = err
		}
		l.mu.Unlock()
	}
	return first
}

func sortStrings(xs []string) {
	for i := 1; i < len(xs); i++ {
		for j := i; j > 0 && xs[j] < xs[j-1]; j-- {
			xs[j], xs[j-1] = xs[j-1], xs[j]
		}
	}
}
