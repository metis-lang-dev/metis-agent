package metishome

// The why-cone of one fired rule row, inside one domain (dagent whycone.go; s-eacd047d). A row is named by its
// domain, its shell's run (the reply's ref.run), its number in that run (ref.seq) and its rule (ref.event): all four
// are checked, and anything that differs is refused with its reason, never answered with a nearby row.

import "github.com/metis-lang-dev/metis-agent/go/internal/dagent"

// The answer's types: data, no text.
type (
	WhyCone  = dagent.WhyCone
	WhyEntry = dagent.WhyEntry
	WhyLink  = dagent.WhyLink
	WhyGave  = dagent.WhyGave
	WhyStop  = dagent.WhyStop
)

// The stop rules (dagent): full, window (makers before a beat are "already so"), repeat (a ground rule already in
// the cone is not expanded again).
const (
	WhyFull   = dagent.WhyFull
	WhyWindow = dagent.WhyWindow
	WhyRepeat = dagent.WhyRepeat
)

// WhyStopRule is where the walk stops: Kind full | window | repeat; FromBeat for window; MaxRows the walk's limit
// (0: 200).
type WhyStopRule struct {
	Kind     string
	FromBeat int
	MaxRows  int
}

// Why is the cone of row `row` of domain's run `run`, which must be the rule `rule`. Status ok, or the reason it is
// not given: another run (the package was reloaded, or Nina restarted), not kept, not that rule, unavailable.
func (s *Service) Why(domain, run string, row int, rule string, stop WhyStopRule) WhyCone {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := dagent.ServedAgent(s.srv, domain)
	switch {
	case a == nil || a.Sh == nil:
		return WhyCone{Status: "unavailable", Why: "no domain " + domain, Root: row}
	case a.Sh.Run != run:
		return WhyCone{Status: "another run", Why: "the row is of a run that is over (a reload or a restart)", Root: row}
	}
	if stop.Kind == "" {
		stop.Kind = WhyFull
	}
	return a.Sh.Why.Cone(dagent.WhyAsk{Row: row, Rule: rule, Stop: stop.Kind, FromBeat: stop.FromBeat, MaxRows: stop.MaxRows})
}

// WhyRun is a domain's current run ("" none): the run a reference made now would name.
func (s *Service) WhyRun(domain string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a := dagent.ServedAgent(s.srv, domain); a != nil && a.Sh != nil {
		return a.Sh.Run
	}
	return ""
}
