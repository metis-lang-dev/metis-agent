package metishome

import (
	"fmt"

	"github.com/metis-lang-dev/metis-agent/go/internal/dagent"
)

// ErrDirectorBusy: the director is routing: ask again at a later beat. ErrDirectorFailed: it did not answer (never a
// "no", never silence); after a failed clean-up every later question fails too, until the composition is loaded again.
var (
	ErrDirectorBusy   = dagent.ErrDirectorBusy
	ErrDirectorFailed = dagent.ErrDirectorFailed
)

// Question asks the composition's own director one question of the rules it includes beside its routing, as one beat
// (dagent Tick.Question). owns: the asker's atoms, the only ones it puts in, reads or takes away; keep: those of them
// that are the rules' memory. → what they concluded, already taken away again.
func (s *Service) Question(owns, keep func(atom string) bool, atoms ...string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.question(owns, keep, atoms...)
}

// question: Question, under s.mu (a DirectorGate's Asker).
func (s *Service) question(owns, keep func(atom string) bool, atoms ...string) ([]string, error) {
	if s.tick == nil {
		return nil, ErrDirectorFailed
	}
	return s.tick.Question(atoms, dagent.Asked{Owns: owns, Keep: keep})
}

// directorRules are the running director's ground rules, by name.
func (s *Service) directorRules() ([]string, error) {
	if s.tick == nil || s.tick.Dir == nil {
		return nil, fmt.Errorf("the home has no director (it is not a composition)")
	}
	a := s.tick.D.Agents[s.tick.Dir.Name]
	if a == nil || len(a.Sh.P.Events) == 0 {
		return nil, fmt.Errorf("the director %s has no ground rules", s.tick.Dir.Name)
	}
	out := make([]string, len(a.Sh.P.Events))
	for i, e := range a.Sh.P.Events {
		out[i] = e.Name
	}
	return out, nil
}

// Hold runs f with the home held, as a request of its own is: no beat and no other request runs meanwhile. A
// DirectorGate's Asker may be used only in a beat, in a request, or here (a plugin's request that is not the
// composition's). f must not call the Service, and must not wait for anything.
func (s *Service) Hold(f func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f()
}
