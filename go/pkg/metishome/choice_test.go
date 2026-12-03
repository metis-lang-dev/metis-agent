package metishome

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/metis-lang-dev/metis-agent/go/internal/dagent"
	"github.com/metis-lang-dev/metis-agent/go/internal/rt"
)

func choiceFixture(t *testing.T) (string, string) {
	t.Helper()
	metisc := os.Getenv("METISC")
	if metisc == "" {
		t.Skip("set METISC to the compiler")
	}
	root := t.TempDir()
	files := map[string]string{
		"composition.yaml":            "name: choicefixture\ncapacity: capacity.llp\ndirect: choice_director\nspecialists: [observer]\n",
		"capacity.llp":                "catalog choice_capacity 1.\ntype domain {observer}.\n",
		"observer/domain.yaml":        "program: observer.llp\n",
		"observer/observer.llp":       "catalog choice_observer 1.\nlayers (dyn).\nstages (watch).\ninclude \"../capacity.llp\".\n",
		"choice_director/domain.yaml": "program: director.llp\n",
		"choice_director/director.llp": `catalog choice_fixture 1.
layers (dyn).
stages (act).
include "../capacity.llp".
bwd specialist(domain).
specialist(observer).
type way {airing}.
namespace choices produce (dyn).
pred pending : choices.
pred person_chooses : choices.
pred offered(way) : choices.
pred chosen(way) : choices.
pred waiting : choices.
pred ended : choices.
pred did_sample : choices.
pred did_choose : choices.
pred continued : choices.
stage act {
  %% The isolated sampler chooses.
  sample [dyn] : pending -o did_sample.
  %% Offer a way to help.
  offer [dyn] : pending * $person_chooses -o offered(airing) * waiting.
  %% Time passes while the offer is open.
  progress [dyn] : waiting -o continued.
  %% The reason to offer it has ended.
  withdraw [dyn] : ended * offered(airing) -o ().
}
%% Act on the answer after checking that the offer survived.
qui accept [dyn] : act * offered(airing) * chosen(airing) -o act * did_choose.
#init pending 1
`,
		"choice_director/choices.yaml": "port: choice\nstages:\n  act:\n    rules: [sample]\n    mode: async\n    when_isolated: sample\n",
	}
	for name, content := range files {
		path := filepath.Join(root, "domains", name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(metisc, "build", ".")
	cmd.Dir = filepath.Join(root, "domains")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fixture: %v\n%s", err, out)
	}
	return root, metisc
}

func TestChoicePortUsesOneReadingAndReplays(t *testing.T) {
	if !rt.CanMaskClauses() {
		t.Skip("libmetis_rt lacks choice masks")
	}
	root, metisc := choiceFixture(t)
	projection := &ChoiceHooks{Offers: func(view ChoiceView) []ChoiceOffer {
		if view.Counts["offered(airing)"] == 0 || view.Counts["ended"] > 0 {
			return nil
		}
		return []ChoiceOffer{{
			ID: "heat", Addressees: []string{"host"}, Premises: []string{"world:heat"},
			Options: []ChoiceOption{{ID: "air", Meaning: "Open the window", Reading: "chosen(airing)"}},
		}}
	}}
	run := func(replayed *ChoiceAnswer) ([]string, ChoiceAnswer) {
		var trace []string
		s, err := Open(Options{
			Root: root, Metisc: metisc, Composed: true, Packages: []string{"choice_director"},
			Session: "fixture", Choices: projection, Records: "off",
			OnTick: func(kind string, row map[string]any) {
				if kind == "tick-choice" {
					b, _ := json.Marshal(row)
					trace = append(trace, string(b))
				}
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer s.srv.(*dagent.Domains).Close()
		s.Beat()
		cards := s.ChoiceCards()
		if len(cards) != 1 || cards[0].Premises[0] != "world:heat" {
			t.Fatalf("cards: %+v", cards)
		}
		counts := s.tick.D.Agents["choice_director"].Sh.Counts.N
		if counts["did_sample"] != 0 || counts["continued"] != 1 {
			t.Fatalf("bound member did not continue: %v", counts)
		}
		a := ChoiceAnswer{Card: cards[0].ID, Generation: cards[0].Generation, Option: "air", Speaker: "host"}
		if replayed != nil {
			a = *replayed
		}
		if err := s.ObserveChoice(a); err != nil || len(s.ChoiceCards()) != 1 || counts["did_choose"] != 0 {
			t.Fatalf("shadow choice changed the member: %v", err)
		}
		wrong := a
		wrong.Speaker = "guest"
		if s.Choose(wrong) == nil {
			t.Fatal("guest addressed the owner's card")
		}
		if err := s.Choose(a); err != nil {
			t.Fatal(err)
		}
		if s.Choose(a) == nil || counts["did_choose"] != 0 {
			t.Fatal("duplicate or premature answer")
		}
		s.Beat()
		if counts["did_choose"] != 1 || len(s.ChoiceCards()) != 0 || s.Choose(a) == nil {
			t.Fatalf("answer did not become one native reading: %v", counts)
		}
		if !s.tick.TakeReading("choice_director", "offered(airing)") {
			t.Fatal("could not present second offer")
		}
		s.Beat()
		cards = s.ChoiceCards()
		if len(cards) != 1 || cards[0].Generation == a.Generation {
			t.Fatalf("reopened generation: %+v", cards)
		}
		next := ChoiceAnswer{Card: cards[0].ID, Generation: cards[0].Generation, Option: "air", Speaker: "host"}
		if err := s.Choose(next); err != nil || !s.tick.TakeReading("choice_director", "ended") {
			t.Fatalf("queue and invalidate: %v", err)
		}
		s.Beat()
		if counts["did_choose"] != 1 || len(s.ChoiceCards()) != 0 || s.Choose(next) == nil {
			t.Fatalf("obsolete choice escaped withdrawal: %v", counts)
		}
		return trace, a
	}
	recorded, answer := run(nil)
	replayed, _ := run(&answer)
	if !reflect.DeepEqual(recorded, replayed) ||
		!strings.Contains(strings.Join(recorded, "\n"), `"reading":"chosen(airing)"`) ||
		!strings.Contains(strings.Join(recorded, "\n"), `"what":"withdrawn"`) {
		t.Fatalf("choice journal diverged or omitted records:\n%v\n%v", recorded, replayed)
	}
}

func TestChoicePortHonorsIsolatedPolicy(t *testing.T) {
	root, metisc := choiceFixture(t)
	opt := Options{Root: root, Metisc: metisc, Composed: true, Packages: []string{"choice_director"}, Records: "off"}
	s, err := Open(opt)
	if err != nil {
		t.Fatal(err)
	}
	defer s.srv.(*dagent.Domains).Close()
	s.Beat()
	if !strings.Contains(strings.Join(s.tick.D.Agents["choice_director"].Sh.Fired, " "), "sample") {
		t.Fatal("isolated composition did not sample")
	}
	path := filepath.Join(root, "domains", "choice_director", "choices.yaml")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(b), "when_isolated: sample", "when_isolated: refuse", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(opt); err == nil || !strings.Contains(err.Error(), "needs a choice binding for async") {
		t.Fatalf("isolated refusal: %v", err)
	}
}
