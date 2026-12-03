package metishome

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/metis-lang-dev/metis-agent/go/internal/dagent"
	"gopkg.in/yaml.v3"
)

// ChoiceView is a copy of the member's settled rule state. The projection runs
// under the service lock and must not call back into the service.
type ChoiceView struct {
	Member string
	Beat   int
	Counts map[string]int
}

// ChoiceHooks describes how a host presents a member's live offers. Omitting
// the hook leaves the port isolated.
type ChoiceHooks struct {
	Offers func(ChoiceView) []ChoiceOffer
}

// ChoiceOption maps a public meaning to a single ground reading that its
// member consumes. The reading is private to the runtime binding.
type ChoiceOption struct {
	ID      string `json:"id"`
	Meaning string `json:"meaning"`
	Reading string `json:"-"`
}

type ChoiceOffer struct {
	ID         string         `json:"id"`
	Addressees []string       `json:"addressees"`
	Options    []ChoiceOption `json:"options"`
	Premises   []string       `json:"premises"`
}

type ChoiceCard struct {
	ChoiceOffer
	Member     string `json:"member"`
	Generation string `json:"generation"`
}

type ChoiceAnswer struct {
	Card       string `json:"card"`
	Generation string `json:"generation"`
	Option     string `json:"option"`
	Speaker    string `json:"speaker"`
}

type choiceStage struct {
	Rules    []string `yaml:"rules" json:"rules"`
	Isolated string   `yaml:"when_isolated" json:"when_isolated"`
	Mode     string   `yaml:"mode" json:"mode"`
}

type choiceSpec struct {
	Port   string                 `yaml:"port"`
	Stages map[string]choiceStage `yaml:"stages"`
}

type choiceMember struct {
	counts   func() map[string]int
	readings map[string]bool
}

type choiceBinding struct {
	members map[string]*choiceMember
	cards   map[string]ChoiceCard
	pending []ChoiceAnswer
	next    int
}

var chosenAtom = regexp.MustCompile(`^chosen\([a-z][a-zA-Z0-9_]*(,[a-z][a-zA-Z0-9_]*)*\)$`)

func (s *Service) choiceSpecs(names []string, composed bool) (map[string]map[string]choiceStage, error) {
	out := make(map[string]map[string]choiceStage)
	for _, name := range names {
		path := filepath.Join(s.o.Root, "domains", name, "choices.yaml")
		data, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		var spec choiceSpec
		decoder := yaml.NewDecoder(bytes.NewReader(data))
		decoder.KnownFields(true)
		if err := decoder.Decode(&spec); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if spec.Port != "choice" || len(spec.Stages) == 0 {
			return nil, fmt.Errorf("%s: need port choice and at least one stage", path)
		}
		for _, stage := range choiceKeys(spec.Stages) {
			entry := spec.Stages[stage]
			if entry.Mode == "" {
				entry.Mode = "hold"
			}
			if entry.Isolated == "" {
				entry.Isolated = "sample"
			}
			if len(entry.Rules) == 0 || (entry.Mode != "async" && entry.Mode != "hold") ||
				(entry.Isolated != "sample" && entry.Isolated != "refuse") {
				return nil, fmt.Errorf("%s: invalid choice stage %q", path, stage)
			}
			bound := composed && entry.Mode == "async" && s.o.Choices != nil && s.o.Choices.Offers != nil
			if !bound && entry.Isolated == "refuse" {
				return nil, fmt.Errorf("%s: stage %s needs a choice binding for %s", path, stage, entry.Mode)
			}
			if !bound {
				s.choiceTrace("unbound", map[string]any{"member": name, "stage": stage, "declaration": entry})
				continue
			}
			if out[name] == nil {
				out[name] = map[string]choiceStage{}
			}
			out[name][stage] = entry
		}
	}
	return out, nil
}

func (s *Service) bindChoices(c *dagent.Composition, domains *dagent.Domains) error {
	var names []string
	for _, member := range c.Members {
		names = append(names, member.Name)
	}
	specs, err := s.choiceSpecs(names, true)
	if err != nil || len(specs) == 0 {
		return err
	}
	b := &choiceBinding{members: map[string]*choiceMember{}, cards: map[string]ChoiceCard{}}
	for _, name := range names {
		stages := specs[name]
		if len(stages) == 0 {
			continue
		}
		p := domains.Agents[name].P
		m := &choiceMember{readings: map[string]bool{}, counts: func() map[string]int {
			return domains.Agents[name].Sh.Counts.Map()
		}}
		matched := map[string]map[string]bool{}
		var mask []int
		needsPerson := false
		for i, event := range p.Wire.Events {
			for _, atom := range event.Consume {
				if chosenAtom.MatchString(atom.Atom) {
					m.readings[atom.Atom] = true
				}
			}
			for _, atom := range event.Persist {
				needsPerson = needsPerson || atom.Atom == "person_chooses"
			}
			stage := p.Stages[event.Stage]
			rule, _, _ := strings.Cut(event.Name, "[")
			if event.Post < 0 && slices.Contains(stages[stage].Rules, rule) {
				mask = append(mask, i)
				if matched[stage] == nil {
					matched[stage] = map[string]bool{}
				}
				matched[stage][rule] = true
			}
		}
		for _, stage := range choiceKeys(stages) {
			for _, rule := range stages[stage].Rules {
				if !matched[stage][rule] {
					return fmt.Errorf("%s: no clause %s in choice stage %s", name, rule, stage)
				}
			}
		}
		if len(m.readings) == 0 {
			return fmt.Errorf("%s: no grounded chosen reading for its choice binding", name)
		}
		if err := p.MaskClauses(mask); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if needsPerson && m.counts()["person_chooses"] == 0 && !s.tick.TakeReading(name, "person_chooses") {
			return fmt.Errorf("%s: could not activate choice offer rules", name)
		}
		b.members[name] = m
		s.choiceTrace("bound", map[string]any{"member": name, "image": c.Hash, "stages": stages, "mask": mask})
	}
	s.choice = b
	return nil
}

// ChoiceCards returns independent copies of the currently published cards.
func (s *Service) ChoiceCards() []ChoiceCard {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []ChoiceCard
	if s.choice != nil {
		for _, id := range choiceKeys(s.choice.cards) {
			card := s.choice.cards[id]
			card.ChoiceOffer = copyOffer(card.ChoiceOffer)
			out = append(out, card)
		}
	}
	return out
}

// Choose queues a single authorized option for the next composition beat.
// The runtime checks the generation, addressee, option and pending submission.
// The caller supplies speaker identity and authorization from its own dialogue gate.
func (s *Service) Choose(a ChoiceAnswer) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.choiceOption(a); !ok {
		return fmt.Errorf("choice: stale card or invalid speaker or option")
	}
	for _, prior := range s.choice.pending {
		if prior.Card == a.Card && prior.Generation == a.Generation {
			return fmt.Errorf("choice: answer already queued")
		}
	}
	s.choice.pending = append(s.choice.pending, a)
	s.choiceTrace("answer", map[string]any{"answer": a})
	return nil
}

// ObserveChoice records a shadow reply. It validates the same open card but
// leaves its generation available and adds no reading to the member.
func (s *Service) ObserveChoice(a ChoiceAnswer) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.choiceOption(a)
	s.choiceTrace("shadow", map[string]any{"answer": a, "valid": ok})
	if !ok {
		return fmt.Errorf("choice: stale card or invalid speaker or option")
	}
	return nil
}

func (s *Service) choiceOption(a ChoiceAnswer) (ChoiceOption, bool) {
	if s.choice != nil {
		card, ok := s.choice.cards[a.Card]
		if ok && card.Generation == a.Generation && slices.Contains(card.Addressees, a.Speaker) {
			for _, opt := range card.Options {
				if opt.ID == a.Option {
					return opt, true
				}
			}
		}
	}
	return ChoiceOption{}, false
}

func (s *Service) applyChoices() {
	if s.choice == nil || len(s.choice.pending) == 0 {
		return
	}
	b := s.choice
	s.refreshChoices()
	for _, a := range b.pending {
		opt, ok := s.choiceOption(a)
		if !ok {
			s.choiceTrace("dropped", map[string]any{"answer": a, "reason": "stale"})
			continue
		}
		card := b.cards[a.Card]
		if !s.tick.TakeReading(card.Member, opt.Reading) {
			s.choiceTrace("dropped", map[string]any{"answer": a, "reason": "could not take reading"})
			continue
		}
		delete(b.cards, a.Card)
		s.choiceTrace("taken", map[string]any{"answer": a, "member": card.Member, "reading": opt.Reading, "applies_on": s.tick.Beat + 1})
	}
	b.pending = nil
}

func (s *Service) refreshChoices() {
	b := s.choice
	if b == nil {
		return
	}
	proposed := make(map[string]ChoiceCard)
	seen := make(map[string]bool)
	for _, name := range choiceKeys(b.members) {
		member := b.members[name]
		for _, offer := range s.o.Choices.Offers(ChoiceView{name, s.tick.Beat, member.counts()}) {
			id := name + "/" + offer.ID
			if seen[id] || !validOffer(offer, member.readings) {
				seen[id] = true
				s.choiceTrace("invalid", map[string]any{"member": name, "offer": offer.ID})
				delete(proposed, id)
				continue
			}
			seen[id] = true
			offer = copyOffer(offer)
			offer.ID = id
			proposed[id] = ChoiceCard{ChoiceOffer: offer, Member: name}
		}
	}
	for _, id := range choiceKeys(b.cards) {
		old := b.cards[id]
		if next, ok := proposed[id]; !ok || !reflect.DeepEqual(next.ChoiceOffer, old.ChoiceOffer) {
			delete(b.cards, id)
			s.choiceTrace("withdrawn", map[string]any{"card": old})
		}
	}
	for _, id := range choiceKeys(proposed) {
		if _, exists := b.cards[id]; exists {
			continue
		}
		card := proposed[id]
		b.next++
		card.Generation = fmt.Sprintf("%s:%d", s.o.Session, b.next)
		b.cards[id] = card
		s.choiceTrace("offered", map[string]any{"card": card})
	}
}

func validOffer(o ChoiceOffer, known map[string]bool) bool {
	if o.ID == "" || len(o.Addressees) == 0 || slices.Contains(o.Addressees, "") || len(o.Options) == 0 {
		return false
	}
	seen := map[string]bool{}
	for _, opt := range o.Options {
		if opt.ID == "" || opt.Meaning == "" || !known[opt.Reading] || seen[opt.ID] {
			return false
		}
		seen[opt.ID] = true
	}
	return true
}

func copyOffer(o ChoiceOffer) ChoiceOffer {
	o.Addressees = slices.Clone(o.Addressees)
	o.Options = slices.Clone(o.Options)
	o.Premises = slices.Clone(o.Premises)
	return o
}

func choiceKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func (s *Service) choiceTrace(what string, f map[string]any) {
	if s.o.OnTick != nil {
		f["what"] = what
		f["session"] = s.o.Session
		if s.tick != nil {
			f["beat"] = s.tick.Beat
		}
		s.o.OnTick("tick-choice", f)
	}
}
