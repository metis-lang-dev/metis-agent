package metishome

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/metis-lang-dev/metis-agent/go/internal/host"
	semhome "github.com/metis-lang-dev/metis-worlds/libs/semantic-world/go/home"
	sw "github.com/metis-lang-dev/metis-worlds/libs/semantic-world/go/semworld"
)

func homeWorld(t *testing.T) string {
	for _, d := range []string{os.Getenv("METIS_HOME_WORLD"), "../../../../../nina-live/catalog", "../../../../metis-worlds-home/home", "../../../../metis-worlds/home"} {
		if d == "" {
			continue
		}
		if abs, err := filepath.Abs(d); err == nil {
			if _, err := os.Stat(filepath.Join(abs, "world", "home.map.json")); err == nil {
				return abs
			}
		}
	}
	t.Skip("no metis-worlds home world (METIS_HOME_WORLD)")
	return ""
}

// beating runs the rules' clock until the returned stop is called.
func beating(s *Service) (stop func()) {
	done := make(chan struct{})
	go func() {
		tk := time.NewTicker(40 * time.Millisecond)
		defer tk.Stop()
		for {
			select {
			case <-done:
				return
			case <-tk.C:
				s.Beat()
			}
		}
	}()
	return func() { close(done) }
}

// TestTheLibraryServesTheHome: the simulated home, its five tools, a call answered by the rules.
func TestTheLibraryServesTheHome(t *testing.T) {
	t.Setenv("METIS_HOME_HA", "")
	var mu sync.Mutex
	var said []string
	s, err := Open(Options{Root: homeWorld(t), Records: "off", OnReasoning: func(r Reasoning) {
		mu.Lock()
		said = append(said, r.Line)
		mu.Unlock()
	}})
	if err != nil {
		t.Fatal(err)
	}
	if b := s.Backend(); b != "sim" {
		t.Fatalf("backend %s", b)
	}
	var names []string
	for _, tl := range s.Tools() {
		names = append(names, tl.Function.Name)
	}
	if strings.Join(names, " ") != "home_lights home_air home_media home_scenes home_comfort" {
		t.Fatalf("tools %v", names)
	}
	defer beating(s)()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	o := s.Call(ctx, "home_air", map[string]any{"intent": "ON", "device": "lab ventilation"})
	if o.Status != "done" {
		t.Fatalf("the lab ventilation on: %+v", o)
	}
	if o := s.Call(ctx, "home_nothing", map[string]any{"intent": "ON"}); o.Status != "error" {
		t.Fatalf("an unknown package: %+v", o)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(said) == 0 || !strings.HasPrefix(said[0], "air done: ") {
		t.Fatalf("the reasoning: %q", said)
	}
}

// TestACommandNoRuleTakesIsAnswered: a request no rule takes ends the call as failed, at once, and is told in the
// reasoning. It was not final (2026-12-01): the call waited out its context, answered "pending: the outcome will
// come", and none came. The home here is a copy whose air package has lost the rule that starts a stopped unit.
func TestACommandNoRuleTakesIsAnswered(t *testing.T) {
	t.Setenv("METIS_HOME_HA", "")
	root := filepath.Join(t.TempDir(), "home")
	if out, err := exec.Command("cp", "-rL", homeWorld(t), root).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	f := filepath.Join(root, "domains", "air", "air.llp")
	b, err := os.ReadFile(f)
	if err != nil {
		t.Fatal(err)
	}
	const rule = "  air_on [dyn] : cmd_air_on(U) * $power(off, U) * $unit_ok(U) -o done(on).\n"
	cut := strings.Replace(string(b), "  %% I start {U}.\n"+rule, "", 1)
	if cut == string(b) {
		t.Fatal("air.llp has no air_on as this test knows it")
	}
	if err := os.WriteFile(f, []byte(cut), 0o644); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var said []string
	m, err := semhome.LoadMap(host.HomeMapPath(root))
	if err != nil {
		t.Fatal(err)
	}
	w := semhome.New(m, semhome.DefaultParams) // the units' levels (power) are the semantic world's
	now := float64(time.Now().Unix())
	for _, e := range []string{"fan.lab_supply_fan", "fan.lab_extract_fan", "switch.lab_heater", "switch.lab_winter"} {
		if _, err := w.Apply(semhome.Event{At: now, Kind: "ha_state", HA: &semhome.HAState{EntityID: e, State: "off"}}); err != nil {
			t.Fatal(err)
		}
	}
	s, err := Open(Options{Root: root, Packages: []string{"air"}, Records: "off", Sem: w, Device: &fakeDevice{}, OnReasoning: func(r Reasoning) {
		mu.Lock()
		said = append(said, r.Line)
		mu.Unlock()
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer beating(s)()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	t0 := time.Now()
	o := s.Call(ctx, "home_air", map[string]any{"intent": "ON", "device": "lab ventilation"})
	if o.Status != "failed" || o.Text != "No rule took the command." {
		t.Fatalf("after %s: %+v", time.Since(t0).Round(time.Millisecond), o)
	}
	if took := time.Since(t0); took > 3*time.Second {
		t.Fatalf("answered only after %s", took)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Contains(said, "air failed: No rule took the command.") {
		t.Fatalf("the reasoning: %q", said)
	}
}

type fakeDevice struct {
	mu   sync.Mutex
	done []string
}

func (f *fakeDevice) Do(kind, role, op string, value any) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.done = append(f.done, kind+" "+role+" "+op)
	return true
}

// TestTheEventLogIsTheWorldsWriter: with Sem and Apply, every change the rules make to the world
// is an event given to Apply (a command's prediction, the beats' settles), the device gets the
// command, and a fresh world replaying the logged events reaches the same checkpoint.
func TestTheEventLogIsTheWorldsWriter(t *testing.T) {
	t.Setenv("METIS_HOME_HA", "")
	root := homeWorld(t)
	m, err := semhome.LoadMap(host.HomeMapPath(root))
	if err != nil {
		t.Fatal(err)
	}
	w := semhome.New(m, semhome.DefaultParams)
	var mu sync.Mutex
	var evs []semhome.Event
	apply := func(ev semhome.Event) (semhome.Out, error) {
		mu.Lock()
		defer mu.Unlock()
		evs = append(evs, ev)
		return w.Apply(ev)
	}
	now := float64(time.Now().Unix())
	for _, p := range []string{"lab", "bedroom_badriom"} {
		for _, e := range []string{"fan." + p + "_supply_fan", "fan." + p + "_extract_fan", "switch." + p + "_heater", "switch." + p + "_winter"} {
			st := &semhome.HAState{EntityID: e, State: "off"}
			if _, err := apply(semhome.Event{At: now, Kind: "ha_state", HA: st}); err != nil {
				t.Fatal(err)
			}
		}
	}
	dev := &fakeDevice{}
	s, err := Open(Options{Root: root, Records: "off", Sem: w, Apply: apply, Device: dev})
	if err != nil {
		t.Fatal(err)
	}
	if b := s.Backend(); b != "semworld" {
		t.Fatalf("backend %s", b)
	}
	stop := beating(s)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	o := s.Call(ctx, "home_air", map[string]any{"intent": "ON", "device": "lab ventilation"})
	stop()
	if o.Status != "done" {
		t.Fatalf("the lab ventilation on: %+v", o)
	}
	dev.mu.Lock()
	sent := strings.Join(dev.done, "; ")
	dev.mu.Unlock()
	if !strings.Contains(sent, "unit u2 on") {
		t.Fatalf("the device got %q", sent)
	}
	mu.Lock()
	defer mu.Unlock()
	kinds := map[string]int{}
	for _, ev := range evs {
		kinds[ev.Kind]++
	}
	if kinds["command"] == 0 || kinds["settle"] == 0 {
		t.Fatalf("the events %v: the command's prediction and the beats must be events", kinds)
	}
	// genesis: the map and the members' manifests (Open joins them); then every logged event
	again := semhome.New(m, semhome.DefaultParams)
	for _, n := range Packages {
		if err := joinOn(again, root, n); err != nil {
			t.Fatal(err)
		}
	}
	for i, ev := range evs {
		if _, err := again.Apply(ev); err != nil {
			t.Fatalf("replay %d: %v", i, err)
		}
	}
	if again.Hash() != w.Hash() {
		t.Fatalf("the replayed world differs from the live one (%d events: %v)\n%s", len(evs), kinds, diffWorlds(w, again))
	}
}

func joinOn(w *semhome.Home, root, pkg string) error {
	man, err := sw.ReadManifest(filepath.Join(root, "domains", pkg, "domain.yaml"), pkg)
	if err != nil {
		return err
	}
	if len(man.Beliefs) == 0 && len(man.Levels) == 0 {
		return nil
	}
	return w.B.Join(man)
}

// TestTheComposedHomeRoutesAScene: the home's composition (nina-live/catalog/domains, its image built)
// under its director, on the tick: the night scene's three wishes are routed by the director's rules to the
// lights, the air and the media (no host fan-out), and each package settles its devices by its sweep rules.
func TestTheComposedHomeRoutesAScene(t *testing.T) {
	t.Setenv("METIS_HOME_HA", "")
	root := homeWorld(t)
	var mu sync.Mutex
	var said []string
	var goals [][2]string
	s, err := Open(Options{Root: root, Records: "off", Composed: true,
		OnReasoning: func(r Reasoning) { mu.Lock(); said = append(said, r.Line); mu.Unlock() },
		OnTick: func(kind string, f map[string]any) {
			if kind == "tick-relay" && f["what"] == "goal" {
				mu.Lock()
				goals = append(goals, [2]string{f["domain"].(string), f["goal"].(string)})
				mu.Unlock()
			}
		}})
	if err != nil {
		t.Skip(err) // no built image: metisc build . in nina-live/catalog/domains
	}
	if len(s.Tools()) != 5 {
		t.Fatalf("%d tools", len(s.Tools()))
	}
	stop := beating(s)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	o := s.Call(ctx, "home_scenes", map[string]any{"intent": "NIGHT"})
	if o.Status != "done" {
		stop()
		t.Fatalf("the night scene: %+v", o)
	}
	time.Sleep(600 * time.Millisecond)
	stop()
	mu.Lock()
	defer mu.Unlock()
	want := map[[2]string]bool{{"lights", "scene_lights(night)"}: true, {"air", "scene_air(night)"}: true, {"media", "scene_media(night)"}: true}
	for _, g := range goals {
		delete(want, g)
	}
	if len(want) != 0 {
		t.Fatalf("not routed: %v (goals %v)", want, goals)
	}
	joined := strings.Join(said, "\n")
	for _, p := range []string{"lights ", "air ", "media "} {
		if !strings.Contains(joined, p) {
			t.Fatalf("no line from %s after the scene:\n%s", p, joined)
		}
	}
	t.Logf("goals %v\n%s", goals, joined)
}

// TestIntentsRouteThroughTheDirector: with RouteIntents, a card's intent arrives at the director as the
// person's goal kind ask_<pkg> (an instance that declares it: nina-narratives' devices since the redesign's
// step 4), the director wakes the card and forwards it, and the card answers as before; the director's
// attention follows the card spoken to.
func TestIntentsRouteThroughTheDirector(t *testing.T) {
	t.Setenv("METIS_HOME_HA", "")
	root := homeWorld(t)
	if b, err := os.ReadFile(filepath.Join(root, "domains", "composition.yaml")); err != nil || !strings.Contains(string(b), "person:") {
		t.Skip("the catalog's composition declares no person's goals (person: ask_<pkg>)")
	}
	var mu sync.Mutex
	var arrivals, relays []string
	s, err := Open(Options{Root: root, Records: "off", Composed: true, RouteIntents: true,
		OnTick: func(kind string, f map[string]any) {
			mu.Lock()
			defer mu.Unlock()
			switch {
			case kind == "tick-director" && f["intent"] != nil:
				arrivals = append(arrivals, fmt.Sprint(f["arrival"]))
			case kind == "tick-relay" && f["what"] == "intent":
				relays = append(relays, fmt.Sprint(f["domain"]))
			case kind == "tick-intent-bypass":
				relays = append(relays, "bypass:"+fmt.Sprint(f["domain"]))
			}
		}})
	if err != nil {
		t.Skip(err)
	}
	stop := beating(s)
	defer stop()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, c := range []struct {
		tool string
		args map[string]any
	}{{"home_scenes", map[string]any{"intent": "NIGHT"}}, {"home_media", map[string]any{"intent": "ON", "device": "tv"}}, {"home_media", map[string]any{"intent": "OFF", "device": "tv"}}} {
		if o := s.Call(ctx, c.tool, c.args); o.Status == "error" {
			t.Fatalf("%s: %+v", c.tool, o)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(arrivals, " ") != "ask_scenes ask_media ask_media" || strings.Join(relays, " ") != "scenes media media" {
		t.Fatalf("arrivals %v, relays %v", arrivals, relays)
	}
}

// TestTheWorldKeepsItsOwnClock: with OwnClock the rules' beats never settle the world; Settle does, once a call,
// however many beats run between (nina-live's redesign: the semantic world on its own tick).
func TestTheWorldKeepsItsOwnClock(t *testing.T) {
	t.Setenv("METIS_HOME_HA", "")
	root := homeWorld(t)
	m, err := semhome.LoadMap(host.HomeMapPath(root))
	if err != nil {
		t.Fatal(err)
	}
	w := semhome.New(m, semhome.DefaultParams)
	var mu sync.Mutex
	settles := 0
	apply := func(ev semhome.Event) (semhome.Out, error) {
		if ev.Kind == "settle" {
			mu.Lock()
			settles++
			mu.Unlock()
		}
		return w.Apply(ev)
	}
	s, err := Open(Options{Root: root, Records: "off", Composed: true, OwnClock: true, Sem: w, Apply: apply, Device: &fakeDevice{}})
	if err != nil {
		t.Skip(err)
	}
	for i := 0; i < 5; i++ {
		s.Beat()
	}
	mu.Lock()
	n := settles
	mu.Unlock()
	if n != 0 {
		t.Fatalf("%d settles in 5 beats with the world on its own clock", n)
	}
	for i := 0; i < 3; i++ {
		if !s.Settle() {
			t.Fatal("no semantic world")
		}
		s.Beat()
		s.Beat()
	}
	mu.Lock()
	defer mu.Unlock()
	if settles != 3 {
		t.Fatalf("%d settles for 3 calls", settles)
	}
}
