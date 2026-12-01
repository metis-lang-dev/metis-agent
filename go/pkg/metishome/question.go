package metishome

import "github.com/metis-lang-dev/metis-agent/go/internal/dagent"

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
