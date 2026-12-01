package metishome

import (
	"context"
	"fmt"
)

// The gate is the ontology's part of a call: the persona's director in its own image, beside the packages' rules
// (nina-live's plugin and ontology design, subject s-968cccb5). Off (Options.Gate nil), a call is as it was.
//
// On, a call has two steps around the package's rules, so that nothing waits inside the gate for an act that takes
// time (its outcome can come at a later beat, after Call has answered pending):
//
//	Ask   before the rules see the request: who may ask, the director's copy, and the hold
//	Done  once, with the outcome that ends the request, whenever that comes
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

type roleKey struct{}

// WithRole says who asks in the calls made with the context (owner, visitor, agent).
func WithRole(ctx context.Context, role string) context.Context {
	return context.WithValue(ctx, roleKey{}, role)
}

type passed struct {
	q Request
	v Verdict
}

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

// ask puts the request to the gate. → the outcome that ends the call here, or nil: it goes on to the rules. Under s.mu.
func (s *Service) ask(q Request) *Outcome {
	if s.o.Gate == nil {
		return nil
	}
	var v Verdict
	if err := guarded("the gate", func() (err error) { v, err = s.o.Gate.Ask(q); return }); err != nil {
		s.gateRow("failed", q, err.Error())
		return &Outcome{"error", GateFailed}
	}
	if !v.OK {
		s.gateRow("refused", q, v.Text)
		return &Outcome{"refused", v.Text}
	}
	s.gateRow("passed", q, "")
	s.passed[q.ID] = passed{q, v}
	return nil
}

// ended tells the gate, once, how a request it let through ended. Its failure here undoes nothing: the outcome stands,
// and the failure is told. Under s.mu.
func (s *Service) ended(id string, o Outcome) {
	p, ok := s.passed[id]
	if !ok {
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

func (s *Service) gateRow(what string, q Request, why string) {
	if s.o.OnTick != nil {
		s.o.OnTick("gate", map[string]any{"what": what, "id": q.ID, "role": q.Role, "domain": q.Domain, "verb": q.Verb, "why": why})
	}
}
