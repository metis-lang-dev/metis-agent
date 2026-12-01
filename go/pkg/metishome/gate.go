package metishome

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"
)

// The gate is the ontology's part of a call: the persona's director in its own image, beside the packages' rules
// (nina-live's plugin and ontology design, subject s-968cccb5). Off (Options.Gate nil), a call is as it was.
//
// On, a call has two steps around the package's rules, so that nothing waits inside the gate for an act that takes
// time (its outcome can come at a later beat, after Call has answered pending):
//
//	Ask   before the rules see the request: who may ask, the director's copy, and the hold
//	Done  once, with the outcome that ends the request, whenever that comes; or with "expired" when none has come
//	      in GateWait (a package reloaded, an outcome lost): nothing stays open for ever
//
// Both are called with the service's lock held, in the order the requests and their outcomes came: they must be
// short (no model's turn, no network) and must not call the Service.

// Request is one call, as the gate sees it. Role is who asks (WithRole); "" when the caller did not say, and the gate
// must not take that for anybody.
type Request struct {
	ID, Role, Domain, Verb string
	Args                   map[string]any
}

// Verdict is the gate's answer. Not OK: the request goes no further, and Text says why. Token is the gate's own, given
// back to Done.
type Verdict struct {
	OK    bool
	Text  string
	Token any
}

// Gate decides on a call before the rules and hears how it ended. Ask's error is the gate's FAILURE (its director did
// not answer), never a refusal: the call fails, nothing is sent, and the model is told so it can ask the person.
type Gate interface {
	Ask(Request) (Verdict, error)
	Done(Request, Verdict, Outcome) error
}

// Asker puts a question to the composition's own director (Service.Question, for a gate: the service's lock is held,
// so it may be used only within Ask, Done and Beat).
type Asker func(owns, keep func(atom string) bool, atoms ...string) ([]string, error)

// DirectorGate is a gate on the composition's own director. Attach gives it the director, once, before any call. Beat
// is called after every beat's routing, before the requests that wait are asked again: what it could not tell the
// director then, it tells now. Its ErrDirectorBusy is no failure.
type DirectorGate interface {
	Gate
	Attach(Asker)
	Beat() error
}

// A gate whose Ask answers ErrDirectorBusy was not asked: the request waits, and is asked again after each beat's
// routing, first come first asked (a new request waits behind the ones that wait), at most GateBeats beats. Beats and
// not seconds, so that a replay ends the same. Then it ends as "busy": nothing was done, and nothing refused it.
var GateBeats = 10

// GateBusy is what the model is told when the director stayed busy.
const GateBusy = "Nothing was done: the part of me that checks a request is busy with something else in the home. It was not refused and nothing failed. Say 'in a moment', and you may ask for it once more."

type waits struct {
	q     Request
	out   chan Outcome
	beats int
}

// askWaiting: after a beat's routing. Under s.mu.
func (s *Service) askWaiting() {
	if g, ok := s.o.Gate.(DirectorGate); ok {
		if err := guarded("the gate", g.Beat); err != nil && !errors.Is(err, ErrDirectorBusy) {
			s.gateRow("not-told", Request{}, err.Error())
			text := "Something that happened was not told to the part of me that keeps track of it."
			s.tell(Reasoning{Kind: "error", Status: "error", Text: text, Line: "gate error: " + text})
		}
	}
	busy := false
	var still []waits
	for _, w := range s.waiting {
		w.beats++
		var o *Outcome
		if !busy {
			o, busy = s.askGate(w.q)
		}
		switch {
		case busy && w.beats < GateBeats:
			still = append(still, w)
			continue
		case busy:
			s.gateRow("busy", w.q, fmt.Sprintf("for %d beats", w.beats))
			o = &Outcome{"busy", GateBusy}
		case o == nil:
			s.send(w.q, w.out)
			continue
		}
		// the call may no longer be waiting for it (it answered pending): its end is told as any other's
		w.out <- *o
		s.tell(Reasoning{Domain: w.q.Domain, Kind: "result", Status: o.Status, Text: o.Text,
			Line: fmt.Sprintf("%s %s: %s", w.q.Domain, o.Status, o.Text)})
	}
	s.waiting = still
}

type roleKey struct{}

// WithRole says who asks in the calls made with the context (owner, visitor, agent).
func WithRole(ctx context.Context, role string) context.Context {
	return context.WithValue(ctx, roleKey{}, role)
}

type passed struct {
	q  Request
	v  Verdict
	at time.Time
}

// GateWait is how long a request the gate let through may go without the outcome that ends it. Then the gate is told
// it expired: not that it was done, and not that it was not (it may still happen). An outcome that comes later is the
// caller's and the reasoning's as before; the gate has closed the request, and the row says so ("late").
var GateWait = 10 * time.Minute

// GateFailed is what the model is told when the gate failed (the user, 2026-12-01: "if the director fails, they fail
// too with feedback to LLM to clarify").
const GateFailed = "Nothing was done: the part of me that checks a request did not answer. Say so plainly, do not say it was refused, and ask the person whether to try again or leave it."

func guarded(what string, f func() error) (err error) {
	defer func() {
		if e := recover(); e != nil {
			err = fmt.Errorf("%s panicked: %v", what, e)
		}
	}()
	return f()
}

// ask puts a new request to the gate. → the outcome that ends the call here, or wait: it waits for the director;
// neither: it goes on to the rules. Under s.mu.
func (s *Service) ask(q Request, out chan Outcome) (o *Outcome, wait bool) {
	if s.o.Gate == nil {
		return nil, false
	}
	if len(s.waiting) > 0 {
		wait = true
	} else {
		o, wait = s.askGate(q)
	}
	if wait {
		s.gateRow("waits", q, "")
		s.waiting = append(s.waiting, waits{q: q, out: out})
	}
	return o, wait
}

// askGate asks once. → the outcome that ends the request, or busy; neither: it passed. Under s.mu.
func (s *Service) askGate(q Request) (o *Outcome, busy bool) {
	var v Verdict
	err := guarded("the gate", func() (err error) { v, err = s.o.Gate.Ask(q); return })
	switch {
	case errors.Is(err, ErrDirectorBusy):
		return nil, true
	case err != nil:
		s.gateRow("failed", q, err.Error())
		return &Outcome{"error", GateFailed}, false
	case !v.OK:
		s.gateRow("refused", q, v.Text)
		return &Outcome{"refused", v.Text}, false
	}
	s.gateRow("passed", q, "")
	s.passed[q.ID] = passed{q, v, time.Now()}
	return nil, false
}

// ended tells the gate, once, how a request it let through ended. Its failure here undoes nothing: the outcome stands,
// and the failure is told. Under s.mu.
func (s *Service) ended(id string, o Outcome) {
	p, ok := s.passed[id]
	if !ok {
		if q, was := s.expired[id]; was {
			delete(s.expired, id)
			s.gateRow("late", q, o.Status)
		}
		return
	}
	delete(s.passed, id)
	if err := guarded("the gate", func() error { return s.o.Gate.Done(p.q, p.v, o) }); err != nil {
		s.gateRow("not-told", p.q, err.Error())
		text := fmt.Sprintf("%s %s ended as %s, but the part of me that keeps track of it was not told.", p.q.Domain, p.q.Verb, o.Status)
		s.tell(Reasoning{Domain: p.q.Domain, Kind: "error", Status: "error", Text: text, Line: p.q.Domain + " error: " + text})
		return
	}
	s.gateRow("ended", p.q, o.Status)
}

// sweep closes the requests whose outcome has not come in GateWait, in the order they were made. Under s.mu, at a beat.
func (s *Service) sweep(now time.Time) {
	var ids []string
	for id, p := range s.passed {
		if now.Sub(p.at) >= GateWait {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return s.passed[ids[i]].at.Before(s.passed[ids[j]].at) })
	for _, id := range ids {
		q := s.passed[id].q
		s.ended(id, Outcome{"expired", "no outcome came"})
		if len(s.expired) >= 256 { // only to name a late outcome: not a memory
			s.expired = map[string]Request{}
		}
		s.expired[id] = q
	}
}

func (s *Service) gateRow(what string, q Request, why string) {
	if s.o.OnTick != nil {
		s.o.OnTick("gate", map[string]any{"what": what, "id": q.ID, "role": q.Role, "domain": q.Domain, "verb": q.Verb, "why": why})
	}
}
