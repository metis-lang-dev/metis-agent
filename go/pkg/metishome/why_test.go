package metishome

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	semhome "github.com/metis-lang-dev/metis-worlds/libs/semantic-world/go/home"

	"github.com/metis-lang-dev/metis-agent/go/internal/dagent"
	"github.com/metis-lang-dev/metis-agent/go/internal/host"
)

type whyRef struct {
	Run   string
	Seq   int
	Event string
}

func refOf(r Reasoning) (whyRef, bool) {
	ref, _ := r.Reply["ref"].(map[string]any)
	run, _ := ref["run"].(string)
	seq, _ := ref["seq"].(float64)
	ev, _ := ref["event"].(string)
	return whyRef{run, int(seq), ev}, run != "" && ev != "" && seq > 0
}

// opened: the simulated home, with every reasoning's ref of the domain kept.
func opened(t *testing.T, o Options, domain string) (*Service, func() []whyRef) {
	t.Helper()
	t.Setenv("METIS_HOME_HA", "")
	var mu sync.Mutex
	var refs []whyRef
	root := filepath.Join(t.TempDir(), "home") // a real copy, as gated() makes it; the composition's image built
	if out, err := exec.Command("cp", "-rL", homeWorld(t), root).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if o.Composed {
		// the real layout: nina-narratives' devices as the domains, its ontology beside them (the director includes
		// ../../ontology/ontology.llp), so the director's questions are ones its rules know
		mc, nar := os.Getenv("METISC"), os.Getenv("WHY_NARRATIVES")
		if mc == "" || nar == "" {
			t.Skip("METISC and WHY_NARRATIVES (a nina-narratives checkout with devices/ and ontology/) are needed")
		}
		for _, x := range [][2]string{{"devices", "domains"}, {"ontology", "ontology"}} {
			os.RemoveAll(filepath.Join(root, x[1]))
			if out, err := exec.Command("cp", "-rL", filepath.Join(nar, x[0]), filepath.Join(root, x[1])).CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
		}
		c := exec.Command(mc, "build", ".")
		c.Dir = filepath.Join(root, "domains")
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("metisc build: %v: %s", err, out)
		}
	}
	m, err := semhome.LoadMap(host.HomeMapPath(root))
	if err != nil {
		t.Fatal(err)
	}
	w := semhome.New(m, semhome.DefaultParams)
	now := float64(time.Now().Unix())
	for _, e := range []string{"fan.lab_supply_fan", "fan.lab_extract_fan", "switch.lab_heater", "switch.lab_winter"} {
		if _, err := w.Apply(semhome.Event{At: now, Kind: "ha_state", HA: &semhome.HAState{EntityID: e, State: "off"}}); err != nil {
			t.Fatal(err)
		}
	}
	o.Root, o.Records, o.Sem, o.Device = root, "off", w, &fakeDevice{}
	o.OnReasoning = func(r Reasoning) {
		if r.Domain != domain {
			return
		}
		if ref, ok := refOf(r); ok {
			mu.Lock()
			refs = append(refs, ref)
			mu.Unlock()
		}
	}
	s, err := Open(o)
	if err != nil {
		t.Fatal(err)
	}
	return s, func() []whyRef {
		mu.Lock()
		defer mu.Unlock()
		return append([]whyRef(nil), refs...)
	}
}

func airOn(t *testing.T, s *Service) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// done where the home has a lab unit, refused where it has none: either is a rule's row with a cone
	if o := s.Call(ctx, "home_air", map[string]any{"intent": "ON", "device": "lab ventilation"}); o.Status != "done" && o.Status != "refused" {
		t.Fatalf("the lab ventilation on: %+v", o)
	}
}

// TestWhyChecksRunRowAndRule: a reply's ref names its run, row and rule; Why answers that one, and refuses another
// run, a row not kept and another rule with their reasons. Two services opened within one second have two runs.
func TestWhyChecksRunRowAndRule(t *testing.T) {
	s, refs := opened(t, Options{Packages: []string{"air"}}, "air")
	defer beating(s)()
	airOn(t, s)
	rs := refs()
	if len(rs) == 0 {
		t.Fatal("no air reasoning with a ref")
	}
	r := rs[len(rs)-1]
	if r.Run != s.WhyRun("air") {
		t.Fatalf("ref run %q, the shell's %q", r.Run, s.WhyRun("air"))
	}
	c := s.Why("air", r.Run, r.Seq, r.Event, WhyStopRule{})
	if c.Status != "ok" || len(c.Entries) == 0 || c.Entries[len(c.Entries)-1].Row != r.Seq {
		t.Fatalf("the cone of %+v: %+v", r, c)
	}
	for _, x := range []struct {
		run, rule string
		row       int
		want      string
	}{
		{"another-run", r.Event, r.Seq, "another run"},
		{r.Run, r.Event + "_not", r.Seq, "not that rule"},
		{r.Run, r.Event, r.Seq + 100000, "not kept"},
	} {
		if c := s.Why("air", x.run, x.row, x.rule, WhyStopRule{}); c.Status != x.want || len(c.Entries) != 0 {
			t.Fatalf("%+v: %+v", x, c)
		}
	}
	s2, _ := opened(t, Options{Packages: []string{"air"}}, "air")
	if s2.WhyRun("air") == s.WhyRun("air") || s2.WhyRun("air") == "" {
		t.Fatalf("two runs share an id: %q", s.WhyRun("air"))
	}
	if c := s2.Why("air", r.Run, r.Seq, r.Event, WhyStopRule{}); c.Status != "another run" {
		t.Fatalf("the other service answered: %+v", c)
	}
}

// TestAReloadedPackageRefusesTheOldReference: a reload makes a new shell, whose rows are numbered from 1 again.
func TestAReloadedPackageRefusesTheOldReference(t *testing.T) {
	s, refs := opened(t, Options{Packages: []string{"air"}}, "air")
	stop := beating(s)
	airOn(t, s)
	stop()
	r := refs()[len(refs())-1]
	before := s.WhyRun("air")
	s.Reload([]string{"air"}, "test")
	if s.WhyRun("air") == before {
		t.Fatalf("the reload kept the run %q", before)
	}
	if c := s.Why("air", r.Run, r.Seq, r.Event, WhyStopRule{}); c.Status != "another run" {
		t.Fatalf("the old reference: %+v", c)
	}
}

// TestDirectorQuestionsLeaveOtherConesAlone: questions to the composed home's director (Tick.Question), answered
// and put back between beats, change no cone of a row before them.
func TestDirectorQuestionsLeaveOtherConesAlone(t *testing.T) {
	s, refs := opened(t, Options{Composed: true}, "air")
	stop := beating(s)
	airOn(t, s)
	stop()
	rs := refs()
	if len(rs) == 0 {
		t.Fatal("no air reasoning")
	}
	r := rs[len(rs)-1]
	before := s.Why("air", r.Run, r.Seq, r.Event, WhyStopRule{})
	if before.Status != "ok" {
		t.Fatalf("%+v", before)
	}
	owns, keep := func(string) bool { return true }, func(string) bool { return false }
	left, err := s.Question(owns, keep, "asker(owner)", "asked(begin,airing)")
	if err != nil || !contains(left, "go(begin,airing)") {
		t.Fatalf("the owner asks to begin airing: %v, err %v (want go(begin,airing))", left, err)
	}
	s.Beat()
	left2, err := s.Question(owns, keep, "asker(guest)", "asked(open,lock)")
	if err != nil || !contains(left2, "turned_away(open,lock)") || contains(left2, "asked(open,lock)") {
		t.Fatalf("a guest asks to open the lock: %v, err %v (want turned_away(open,lock), and nothing unanswered)", left2, err)
	}
	s.Beat()
	after := s.Why("air", r.Run, r.Seq, r.Event, WhyStopRule{})
	if !reflect.DeepEqual(after, before) {
		t.Fatalf("the questions changed the cone:\n before %+v\n after  %+v", before, after)
	}
	t.Logf("asked: %v, then %v; the cone of %s row %d is the same", left, left2, r.Event, r.Seq)
}

// TestWhyWhileItBeats: Why and beats at once (run with -race).
func TestWhyWhileItBeats(t *testing.T) {
	s, refs := opened(t, Options{Packages: []string{"air"}}, "air")
	stop := beating(s)
	defer stop()
	airOn(t, s)
	r := refs()[len(refs())-1]
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				if c := s.Why("air", r.Run, r.Seq, r.Event, WhyStopRule{Kind: WhyRepeat}); c.Status != "ok" {
					t.Errorf("%+v", c)
					return
				}
			}
		}()
	}
	wg.Wait()
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

// TestAPutBackQuestionIsNoMaker: a question whose beat routed is taken back whole, so it made nothing. In the
// director's OWN cones (a question changes no other shell), what it made is no later row's maker, and what it used up
// and got back has the makers it had. To make its beat route, with no rule changed, next_up is said not to be the
// asker's. The control is the same evening without that question.
func TestAPutBackQuestionIsNoMaker(t *testing.T) {
	cones := func(put bool) (out map[string][]string) {
		s, _ := opened(t, Options{Composed: true}, "air")
		name := s.tick.Dir.Name
		sh := dagent.ServedAgent(s.srv, name).Sh
		keep := func(x string) bool { return strings.HasPrefix(x, "going(") }
		all := func(string) bool { return true }
		ask := func(owns func(string) bool, want error, atoms ...string) {
			t.Helper()
			if _, err := s.Question(owns, keep, atoms...); !errors.Is(err, want) {
				t.Fatalf("%v: %v, want %v", atoms, err, want)
			}
		}
		ask(all, nil, "noted(begin,music)")
		ask(all, nil, "noted(begin,cooking)")
		if put {
			n := len(sh.Rows)
			ask(func(x string) bool { return !strings.HasPrefix(x, "next_up(") }, ErrDirectorBusy, "noted(begin,music)", "noted(end,cooking)")
			if len(sh.Rows) < n+5 || sh.Counts.N["going(music)"] != 1 || sh.Counts.N["going(cooking)"] != 1 {
				t.Fatalf("the question did not run and go back: %d rows, %v", len(sh.Rows)-n, sh.Counts.Map())
			}
		}
		out = map[string][]string{}
		for _, k := range []string{"music", "cooking"} {
			n := len(sh.Rows)
			ask(all, nil, "noted(end,"+k+")")
			for i := n; i < len(sh.Rows); i++ {
				ev := sh.Rows[i].Ev.Name
				if sh.Rows[i].Kind == "exo" || !strings.HasPrefix(ev, "see_end") {
					continue
				}
				c := s.Why(name, sh.Run, i+1, ev, WhyStopRule{})
				if c.Status != "ok" {
					t.Fatalf("%s: %+v", ev, c)
				}
				for _, e := range c.Entries {
					for _, g := range e.Gave {
						out[k] = append(out[k], fmt.Sprintf("%s gave %s, one of %v", e.Rule, g.Atom, g.OneOf))
					}
				}
				for _, x := range c.Stops {
					out[k] = append(out[k], fmt.Sprintf("%s %s for %s, one of %v", x.Kind, x.Rule, x.Atom, x.OneOf))
				}
				sort.Strings(out[k])
			}
		}
		return out
	}
	want, got := cones(false), cones(true)
	for _, k := range []string{"music", "cooking"} {
		if len(want[k]) == 0 || !reflect.DeepEqual(got[k], want[k]) {
			t.Errorf("the end of the %s:\n  with the question put back %q\n  without it                 %q", k, got[k], want[k])
		}
	}
}
