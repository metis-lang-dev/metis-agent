package ontolink

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/metis-lang-dev/metis-agent/go/pkg/metishome"
)

// Gate is the link as metishome's gate: each call is asked of the composition's own director before its package's
// rules see it, and the link hears how it ended. Its methods are called with the service's lock held, so the link's
// own methods that question the director (Ask, Done, Tell, Flush…) must not be called beside it: a link has one host.
type Gate struct {
	L *Link
	// As is the role a request is asked as; nil: the role the caller gave. For now everybody is the owner (Everybody:
	// the user, 2026-12-01, until there is a security ontology). Where a request came from is journaled either way.
	As func(metishome.Request) string

	sent []sentTicket // asked of a device, and no reading has shown it yet
}

type sentTicket struct {
	t    Ticket
	rule string // the rule that did it, with the device it chose
	at   time.Time
}

// Everybody asks as the owner.
func Everybody(metishome.Request) string { return "owner" }

var _ metishome.DirectorGate = (*Gate)(nil)
var _ metishome.Confirmer = (*Gate)(nil)

// routing are the director's own predicates (director_domain). An ontology with one of them would let a question
// touch the routing.
var routing = []string{"active", "inactive", "attention", "sent", "pending", "fresh", "rerouted", "seen", "idle",
	"wake", "sleep", "forward", "ask", "ended"}

// NewGate: the link's director is the service's (Attach sets it).
func NewGate(l *Link) (*Gate, error) {
	if len(l.T.Preds) == 0 {
		return nil, fmt.Errorf("ontolink: no predicate of the ontology is known")
	}
	for _, p := range routing {
		if l.T.Preds[p] {
			return nil, fmt.Errorf("ontolink: %s is the director's routing, and the ontology's too", p)
		}
	}
	return &Gate{L: l}, nil
}

type attached struct {
	ask  metishome.Asker
	owns func(string) bool
}

func (a attached) Question(atoms ...string) ([]string, error) { return a.ask(a.owns, keeps, atoms...) }

func (g *Gate) Attach(ask metishome.Asker) {
	g.L.D = attached{ask, func(atom string) bool {
		n, _, _ := strings.Cut(atom, "(")
		return g.L.T.Preds[n]
	}}
}

// Beat tells the director what it is owed, and closes a sent act no reading has shown in metishome.GateWait: not as
// done, and not as proof that it was not.
func (g *Gate) Beat() error {
	now, still := g.L.now(), g.sent[:0]
	var first error
	for _, s := range g.sent {
		if now.Sub(s.at) < metishome.GateWait {
			still = append(still, s)
		} else if err := g.L.Done(s.t, Outcome{Status: "expired"}); err != nil && first == nil {
			first = err
		}
	}
	g.sent = still
	if err := g.L.Flush(); err != nil && first == nil {
		first = err
	}
	return first
}

func (g *Gate) Ask(q metishome.Request) (metishome.Verdict, error) {
	role := q.Role
	if g.As != nil {
		role = g.As(q)
	}
	g.L.Note(fmt.Sprintf("%s %s came from %q, asked as %q", q.Domain, q.Verb, q.Role, role), q.ID)
	f := Frame{}
	for k, v := range q.Args {
		if v != nil {
			f[k] = fmt.Sprint(v)
		}
	}
	if t, ok := g.L.replayed(role, q.Domain, q.Verb, q.ID); ok {
		return metishome.Verdict{OK: true, Token: t}, nil
	}
	t, o, err := g.L.Ask(role, q.Domain, q.Verb, f)
	if err != nil {
		return metishome.Verdict{}, err
	}
	switch o.Status {
	case "admitted":
		return metishome.Verdict{OK: true, Token: t}, nil
	case "doubted":
		return metishome.Verdict{Token: t, Until: t.Expires, Text: "Not done yet: this is not easily taken back, and something speaks against it (" +
			strings.Join(o.Because, ", ") + "). Say why, and ask the person whether to do exactly this."}, nil
	}
	return metishome.Verdict{Text: declinedText(o)}, nil
}

func declinedText(o Outcome) string {
	switch o.Reason {
	case "not_allowed":
		return "Not done: whoever asked may not ask for this."
	case "unmarked":
		return "Not done: I do not know how easily this is taken back, so I do not do it."
	case "doubted":
		return "Not done: something speaks against it (" + strings.Join(o.Because, ", ") + "), and no person asked for it."
	}
	return "Not done: this is nothing I can do (" + o.Reason + ")."
}

// Confirm: a person's yes to what the verdict doubted. → the verdict it now has.
func (g *Gate) Confirm(q metishome.Request, v metishome.Verdict, role string) (metishome.Verdict, error) {
	t, ok := v.Token.(Ticket)
	if !ok {
		return metishome.Verdict{}, fmt.Errorf("ontolink: no ticket for %s", q.ID)
	}
	t, o, err := g.L.Confirm(t, role)
	switch {
	case err != nil:
		return metishome.Verdict{}, err
	case o.Status == "admitted":
		return metishome.Verdict{OK: true, Token: t}, nil
	case o.Status == "expired":
		return metishome.Verdict{Text: "Not done: the yes came too late. Ask for it again."}, nil
	}
	return metishome.Verdict{Text: declinedText(o)}, nil
}

// Done: the rules' "done" is a fact only for a verb whose bridge says what is noted of it. For any other it is only
// asked of a device: nothing is noted until a reading shows it (Shown).
func (g *Gate) Done(q metishome.Request, v metishome.Verdict, o metishome.Outcome) error {
	t, ok := v.Token.(Ticket)
	if !ok {
		return fmt.Errorf("ontolink: no ticket for %s", q.ID)
	}
	if o.Status != "done" {
		return g.L.Done(t, Outcome{Status: o.Status})
	}
	if t.Read || g.L.noted(t) {
		return g.L.Done(t, Outcome{Status: "confirmed"})
	}
	g.sent = append(g.sent, sentTicket{t, q.Rule, g.L.now()})
	return g.L.Done(t, Outcome{Status: "sent"})
}

// Shown: a reading showed that the sent acts which match happened. match is given the rule that did the act, with the
// device it chose ("light_on[L=l1]"), and when it was sent: a reading from before that shows nothing. → how many.
func (g *Gate) Shown(match func(t Ticket, rule string, sent time.Time) bool) (n int, err error) {
	still := g.sent[:0]
	for _, s := range g.sent {
		if !match(s.t, s.rule, s.at) {
			still = append(still, s)
			continue
		}
		n++
		if e := g.L.Confirmed(s.t); e != nil && err == nil {
			err = e
		}
	}
	g.sent = still
	return n, err
}

// replayed: a verb that only asks for an earlier request again ("again", "the usual") is no deed of its own, so the
// domain's rules may find that request. It does nothing by itself: what it finds comes back through the home's gate as
// a request, and is asked about as itself. Only a known verb of a domain whose bridge says so, and never for nobody.
func (l *Link) replayed(role, plugin, verb, cause string) (Ticket, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	p := l.Plugins[plugin]
	if p == nil || role == "" || p.Bridge.Kind != "replays" || !p.Bridge.Verbs[verb] {
		return Ticket{}, false
	}
	l.log(role, "link", plugin+" "+verb+": finds an earlier request, which is asked about as itself", cause)
	return Ticket{Role: role, Plugin: plugin, Verb: verb, Read: true}, true
}

// Note journals a line of the host's.
func (l *Link) Note(what, cause string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.log("host", "link", what, cause)
}

func (l *Link) noted(t Ticket) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	p := l.Plugins[t.Plugin]
	if p == nil {
		return false
	}
	_, byVerb := p.Bridge.Noted[t.Verb]
	_, byCmd := p.Bridge.Noted[p.Bridge.Offers[t.Verb].Cmd]
	return byVerb || byCmd && p.Bridge.Offers[t.Verb].Cmd != ""
}

// verbFor: the one verb of a bridge for her own proposal of a deed on a class. Several verbs may be one deed: each says
// in where what of the frame tells it apart ("*": it is there), and the one that says most and fits is meant. With
// nothing said, it is the one marked default, or the only verb there is. None, or two that fit as well: "ambiguous",
// never a guess. A verb that is not hers is none. Verbs from skills.yaml say nothing: the first by name, until ported.
func verbFor(b *Bridge, t *Tables, deed, class string, f Frame) (verb, why string) {
	var verbs []string
	said := b.Ontology != ""
	for _, v := range sorted(b.Offers) {
		o := b.Offers[v]
		if o.Deed == deed && t.within(class, o.Class) && (o.Hers == nil || *o.Hers) {
			verbs = append(verbs, v)
			said = said || len(o.Where) > 0 || o.Default
		}
	}
	if len(verbs) == 0 {
		return "", "no_plugin"
	}
	if !said {
		return verbs[0], ""
	}
	best, n := "", -1
	for _, v := range verbs {
		o := b.Offers[v]
		fits := len(o.Where) > 0 || o.Default || len(verbs) == 1
		for k, x := range o.Where {
			fits = fits && f[k] != "" && (x == "*" || f[k] == x)
		}
		switch {
		case fits && len(o.Where) > n:
			best, n = v, len(o.Where)
		case fits && len(o.Where) == n:
			best = ""
		}
	}
	if best == "" {
		return "", "ambiguous"
	}
	return best, ""
}

func whereKey(w map[string]string) string {
	var out []string
	for k, v := range w {
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}

// Bound is what a rule's name says it bound to one of its variables: Bound("vacant_off[R=r2,L=l1]", "L") is "l1", true.
// The variables come in the image's order, so a name is never read by place or by its end.
func Bound(rule, variable string) (string, bool) {
	_, in, ok := strings.Cut(strings.TrimSuffix(rule, "]"), "[")
	if !ok || !strings.HasSuffix(rule, "]") {
		return "", false
	}
	for _, kv := range strings.Split(in, ",") {
		if k, v, ok := strings.Cut(kv, "="); ok && strings.TrimSpace(k) == variable && v != "" {
			return strings.TrimSpace(v), true
		}
	}
	return "", false
}

// HomeGate is the gate of a home whose composition's director has the ontology (metishome's GateOf): its tables from
// the running director's rules, each domain's bridge from devices (or its entry in the ontology's skills.yaml). Every
// domain in domains must have one: one without would have all its requests declined. A bridge that is refused is an
// error, with its reasons.
func HomeGate(rules []string, ontology, devices string, domains []string) (*Gate, error) {
	t, err := TablesOf(rules, ontology)
	if err != nil {
		return nil, err
	}
	bridges, why, err := ReadSkills(t, filepath.Join(ontology, "skills.yaml"), devices)
	if err != nil {
		return nil, err
	}
	l := &Link{T: t, Plugins: map[string]*Plugin{}}
	for name, b := range bridges {
		l.Plugins[name] = &Plugin{Bridge: b}
	}
	for _, d := range domains {
		if l.Plugins[d] == nil {
			why = append(why, d+": it has no bridge")
		}
	}
	if len(why) > 0 {
		sort.Strings(why)
		return nil, fmt.Errorf("ontolink: %s", strings.Join(why, "; "))
	}
	return NewGate(l)
}
