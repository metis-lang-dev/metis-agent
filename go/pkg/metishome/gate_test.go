package metishome

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/metis-lang-dev/metis-agent/go/internal/host"
	semhome "github.com/metis-lang-dev/metis-worlds/libs/semantic-world/go/home"
)

type fakeGate struct {
	mu      sync.Mutex
	ask     func(Request) (Verdict, error)
	doneErr error
	asked   []Request
	ended   []string
	rules   []string
}

func (g *fakeGate) Ask(q Request) (Verdict, error) {
	g.mu.Lock()
	g.asked = append(g.asked, q)
	g.mu.Unlock()
	return g.ask(q)
}

func (g *fakeGate) Done(q Request, v Verdict, o Outcome) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	tok, _ := v.Token.(string)
	g.ended = append(g.ended, q.ID+" "+tok+" "+o.Status)
	g.rules = append(g.rules, q.Rule)
	return g.doneErr
}

func (g *fakeGate) ends() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.ended...)
}

// gated: the air package on the semantic world (its units off), with the gate and a device that counts.
func gated(t *testing.T, g Gate) (*Service, *fakeDevice, func() []string) {
	t.Helper()
	t.Setenv("METIS_HOME_HA", "")
	root := filepath.Join(t.TempDir(), "home") // the packages are links to their plugins' repositories: a real copy
	if out, err := exec.Command("cp", "-rL", homeWorld(t), root).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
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
	dev := &fakeDevice{}
	var mu sync.Mutex
	var said []string
	s, err := Open(Options{Root: root, Packages: []string{"air"}, Records: "off", Sem: w, Device: dev, Gate: g,
		OnReasoning: func(r Reasoning) { mu.Lock(); said = append(said, r.Line); mu.Unlock() }})
	if err != nil {
		t.Fatal(err)
	}
	return s, dev, func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), said...) }
}

func (f *fakeDevice) count() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.done) }

func on(s *Service, role string, wait time.Duration) Outcome {
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	if role != "" {
		ctx = WithRole(ctx, role)
	}
	return s.Call(ctx, "home_air", map[string]any{"intent": "ON", "device": "lab ventilation"})
}

func pass(Request) (Verdict, error) { return Verdict{OK: true, Token: "tok"}, nil }

// Off, and on with a gate that lets it through, the rules do the same; the gate sees who, what, and the end, once.
func TestAGateThatPassesChangesNothing(t *testing.T) {
	s, dev, _ := gated(t, nil)
	stop := beating(s)
	off := on(s, "owner", 5*time.Second)
	n := dev.count()
	stop()
	if off.Status != "done" || n == 0 {
		t.Fatalf("CONTROL: off: %+v, %d device commands", off, n)
	}
	g := &fakeGate{ask: pass}
	s, dev, _ = gated(t, g)
	defer beating(s)()
	if o := on(s, "owner", 5*time.Second); o != off || dev.count() != n {
		t.Errorf("on: %+v and %d commands, off: %+v and %d", o, dev.count(), off, n)
	}
	q := g.asked[0]
	if len(g.asked) != 1 || q.Role != "owner" || q.Domain != "air" || q.Verb != "ON" || q.Args["device"] != "lab ventilation" {
		t.Errorf("the gate was asked %+v", g.asked)
	}
	if e := g.ends(); len(e) != 1 || e[0] != q.ID+" tok done" {
		t.Errorf("the gate was told %q", e)
	}
}

// A refusal, a failure and a panic each end the call before any rule or device; only the last two ask the model to clarify.
func TestAGateThatDoesNotPassSendsNothing(t *testing.T) {
	for _, c := range []struct {
		name, status, text string
		ask                func(Request) (Verdict, error)
	}{
		{"refused", "refused", "That is not for a visitor to ask.", func(Request) (Verdict, error) { return Verdict{Text: "That is not for a visitor to ask."}, nil }},
		{"failed", "error", GateFailed, func(Request) (Verdict, error) { return Verdict{OK: true}, errors.New("the director did not answer") }},
		{"panicked", "error", GateFailed, func(Request) (Verdict, error) { panic("no director") }},
	} {
		g := &fakeGate{ask: c.ask}
		s, dev, _ := gated(t, g)
		stop := beating(s)
		o := on(s, "visitor", 5*time.Second)
		time.Sleep(300 * time.Millisecond) // a beat or more: nothing may come later either
		stop()
		if o.Status != c.status || o.Text != c.text || dev.count() != 0 || len(g.ends()) != 0 {
			t.Errorf("%s: %+v, %d device commands, told %q", c.name, o, dev.count(), g.ends())
		}
		g.ask = pass // and the next one, with the gate well, goes through
		defer beating(s)()
		if o := on(s, "owner", 5*time.Second); o.Status != "done" || dev.count() == 0 {
			t.Errorf("%s, then well again: %+v, %d device commands", c.name, o, dev.count())
		}
	}
}

// A caller that does not say who asks is nobody to the gate.
func TestACallWithNoRoleIsNobodys(t *testing.T) {
	g := &fakeGate{ask: func(q Request) (Verdict, error) { return Verdict{OK: q.Role != "", Text: "who asks?"}, nil }}
	s, dev, _ := gated(t, g)
	defer beating(s)()
	if o := on(s, "", 5*time.Second); o.Status != "refused" || g.asked[0].Role != "" || dev.count() != 0 {
		t.Errorf("%+v, asked %+v, %d device commands", o, g.asked, dev.count())
	}
}

// The outcome that comes after Call has answered pending still reaches the gate, once.
func TestALateOutcomeReachesTheGate(t *testing.T) {
	g := &fakeGate{ask: pass}
	s, _, _ := gated(t, g)
	if o := on(s, "owner", time.Millisecond); o.Status != "pending" { // no beats yet: the rules cannot decide
		t.Fatalf("CONTROL: %+v, want pending", o)
	}
	if e := g.ends(); len(e) != 0 {
		t.Fatalf("told before the outcome: %q", e)
	}
	defer beating(s)()
	for i := 0; i < 50 && len(g.ends()) == 0; i++ {
		time.Sleep(100 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond)
	if e := g.ends(); len(e) != 1 || !strings.HasSuffix(e[0], " done") {
		t.Errorf("the gate was told %q", e)
	}
}

// When the gate cannot be told, the act stands as it ended, and the failure is told.
func TestAGateThatCannotBeToldUndoesNothing(t *testing.T) {
	g := &fakeGate{ask: pass, doneErr: errors.New("the director did not answer")}
	s, dev, said := gated(t, g)
	defer beating(s)()
	if o := on(s, "owner", 5*time.Second); o.Status != "done" || dev.count() == 0 {
		t.Fatalf("%+v, %d device commands", o, dev.count())
	}
	time.Sleep(200 * time.Millisecond)
	if all := strings.Join(said(), "\n"); !strings.Contains(all, "ended as done, but the part of me that keeps track of it was not told") {
		t.Errorf("the reasoning: %q", all)
	}
}

func TestTheGateAndRouteIntentsAreNotBothOn(t *testing.T) {
	if _, err := Open(Options{Root: homeWorld(t), Gate: &fakeGate{ask: pass}, RouteIntents: true}); err == nil || !strings.Contains(err.Error(), "two directors") {
		t.Errorf("both on: %v", err)
	}
}

// A request whose outcome never comes is closed as expired, once; an outcome that comes after is not told as done.
func TestARequestWithNoOutcomeExpires(t *testing.T) {
	was := GateWait
	GateWait = 50 * time.Millisecond
	defer func() { GateWait = was }()
	g := &fakeGate{ask: pass}
	s, _, _ := gated(t, g)
	if o := on(s, "owner", time.Millisecond); o.Status != "pending" {
		t.Fatalf("CONTROL: %+v, want pending", o)
	}
	id := g.asked[0].ID
	s.mu.Lock()
	s.sweep(time.Now())
	s.mu.Unlock()
	if e := g.ends(); len(e) != 0 {
		t.Fatalf("CONTROL: told before its time: %q", e)
	}
	time.Sleep(80 * time.Millisecond)
	s.mu.Lock()
	s.sweep(time.Now())
	s.sweep(time.Now())
	s.ended(id, "", Outcome{"done", "late"})
	left, late := len(s.passed), len(s.expired)
	s.mu.Unlock()
	if e := g.ends(); len(e) != 1 || e[0] != id+" tok expired" || left != 0 || late != 0 {
		t.Errorf("told %q, %d still open, %d waiting for a late outcome", e, left, late)
	}
}

// The sweep runs at the beat, with no call made.
func TestTheBeatClosesWhatHasNoOutcome(t *testing.T) {
	g := &fakeGate{ask: pass}
	s, _, _ := gated(t, g)
	s.mu.Lock()
	s.passed["t99"] = passed{Request{ID: "t99"}, Verdict{OK: true, Token: "tok"}, time.Now().Add(-2 * GateWait)}
	s.passed["t98"] = passed{Request{ID: "t98"}, Verdict{OK: true, Token: "tok"}, time.Now()}
	s.mu.Unlock()
	s.Beat()
	s.mu.Lock()
	_, young := s.passed["t98"]
	s.mu.Unlock()
	if e := g.ends(); len(e) != 1 || e[0] != "t99 tok expired" || !young {
		t.Errorf("told %q, the young one still open: %v", e, young)
	}
}

// busyGate is busy for its first n questions.
type busyGate struct {
	fakeGate
	n, beats int
}

func (g *busyGate) Ask(q Request) (Verdict, error) {
	g.mu.Lock()
	g.asked = append(g.asked, q)
	busy := g.n > 0
	g.n--
	g.mu.Unlock()
	if busy {
		return Verdict{}, ErrDirectorBusy
	}
	return g.ask(q)
}

func (g *busyGate) Attach(Asker) {}
func (g *busyGate) Beat() error  { g.mu.Lock(); g.beats++; g.mu.Unlock(); return ErrDirectorBusy }

// Busy is not a failure: the request waits, is asked again at each beat, and goes on once, as if it had not waited.
func TestARequestWaitsForABusyDirector(t *testing.T) {
	g := &busyGate{fakeGate: fakeGate{ask: pass}, n: 3}
	s, dev, said := gated(t, g)
	defer beating(s)()
	if o := on(s, "owner", 5*time.Second); o.Status != "done" || dev.count() == 0 {
		t.Fatalf("%+v, %d commands; %q", o, dev.count(), said())
	}
	g.mu.Lock()
	n, beats := len(g.asked), g.beats
	g.mu.Unlock()
	if n != 4 || beats < 3 {
		t.Errorf("asked %d times in %d beats, want 4: once when it came and once at each of three beats", n, beats)
	}
	if e := g.ends(); len(e) != 1 || !strings.HasSuffix(e[0], "tok done") {
		t.Errorf("the gate was told %q", e)
	}
	for _, l := range said() {
		if strings.HasPrefix(l, "gate error") {
			t.Errorf("a busy director was told as a failure: %q", l)
		}
	}
}

// It waits a number of beats, and then ends as busy: nothing sent, and nothing for the gate to hear of.
func TestADirectorThatStaysBusyEndsTheRequestAsBusy(t *testing.T) {
	g := &busyGate{fakeGate: fakeGate{ask: pass}, n: 1 << 30}
	s, dev, said := gated(t, g)
	out := make(chan Outcome, 1)
	go func() { out <- on(s, "owner", 20*time.Second) }()
	waitFor(t, func() bool { s.mu.Lock(); defer s.mu.Unlock(); return len(s.waiting) == 1 })
	for i := 0; i < GateBeats-1; i++ {
		s.Beat()
	}
	select {
	case o := <-out:
		t.Fatalf("after %d beats: %+v", GateBeats-1, o)
	case <-time.After(50 * time.Millisecond):
	}
	s.Beat()
	if o := <-out; o != (Outcome{"busy", GateBusy}) {
		t.Errorf("%+v", o)
	}
	if dev.count() != 0 || len(g.ends()) != 0 || len(s.waiting) != 0 || len(s.pending) != 0 || len(s.passed) != 0 {
		t.Errorf("%d commands, told %q, %d waiting, %d pending, %d passed", dev.count(), g.ends(), len(s.waiting), len(s.pending), len(s.passed))
	}
	if l := said(); len(l) != 1 || !strings.HasPrefix(l[0], "air busy: ") {
		t.Errorf("said %q", l)
	}
}

// First come, first asked: a new request waits behind one that waits, though the director would answer it.
func TestWaitingRequestsKeepTheirOrder(t *testing.T) {
	g := &busyGate{fakeGate: fakeGate{ask: func(Request) (Verdict, error) { return Verdict{Text: "no"}, nil }}, n: 1}
	s, _, _ := gated(t, g)
	var mu sync.Mutex
	var ended []string
	var wg sync.WaitGroup
	for i, who := range []string{"first", "second", "third"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			o := on(s, who, 20*time.Second)
			mu.Lock()
			ended = append(ended, who+" "+o.Status)
			mu.Unlock()
		}()
		waitFor(t, func() bool { s.mu.Lock(); defer s.mu.Unlock(); return len(s.waiting) == i+1 })
	}
	s.Beat()
	wg.Wait()
	var order []string
	for _, q := range g.asked {
		order = append(order, q.Role)
	}
	if strings.Join(order, " ") != "first first second third" {
		t.Errorf("asked in the order %q", order)
	}
	if len(ended) != 3 || !strings.HasSuffix(ended[0], "refused") {
		t.Errorf("ended %q", ended)
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("it did not happen")
}

// doubtGate doubts every request, and releases one on a yes by the owner.
type doubtGate struct {
	fakeGate
	until time.Duration
	said  []Request
}

func (g *doubtGate) Confirm(q Request, v Verdict, role string) (Verdict, error) {
	g.said = append(g.said, q)
	if role != "owner" {
		return Verdict{Text: "not you"}, nil
	}
	return Verdict{OK: true, Token: v.Token}, nil
}

func doubting(t *testing.T, until time.Duration) (*doubtGate, *Service, *fakeDevice) {
	g := &doubtGate{until: until}
	g.ask = func(Request) (Verdict, error) {
		return Verdict{Text: "are you sure?", Token: "tok", Until: time.Now().Add(g.until)}, nil
	}
	s, dev, _ := gated(t, g)
	return g, s, dev
}

func yes(s *Service, id, role string) Outcome {
	ctx, cancel := context.WithTimeout(WithRole(context.Background(), role), 5*time.Second)
	defer cancel()
	return s.Yes(ctx, id)
}

// A yes releases exactly the request that was doubted, with the arguments it had then, once.
func TestAYesReleasesExactlyWhatWasAsked(t *testing.T) {
	g, s, dev := doubting(t, time.Minute)
	defer beating(s)()
	args := map[string]any{"intent": "ON", "device": "lab ventilation"}
	if o := s.Call(WithRole(context.Background(), "owner"), "home_air", args); o.Status != "doubted" || dev.count() != 0 {
		t.Fatalf("%+v, %d commands", o, dev.count())
	}
	args["device"] = "another"
	ds := s.Doubts()
	if len(ds) != 1 || ds[0].Verb != "ON" || ds[0].Args["device"] != "lab ventilation" {
		t.Fatalf("doubts: %+v", ds)
	}
	ds[0].Args["device"] = "a third"
	if o := yes(s, "t999", "owner"); o.Status != "refused" || dev.count() != 0 || len(s.Doubts()) != 1 {
		t.Fatalf("a yes to another request: %+v, %d commands, %d doubts", o, dev.count(), len(s.Doubts()))
	}
	if o := yes(s, ds[0].ID, "owner"); o.Status != "done" || dev.count() == 0 {
		t.Fatalf("the yes: %+v, %d commands", o, dev.count())
	}
	if len(g.said) != 1 || g.said[0].Args["device"] != "lab ventilation" {
		t.Errorf("released %+v", g.said)
	}
	if e := g.ends(); len(e) != 1 || e[0] != ds[0].ID+" tok done" {
		t.Errorf("the gate was told %q", e)
	}
	n := dev.count()
	if o := yes(s, ds[0].ID, "owner"); o.Status != "refused" || dev.count() != n {
		t.Errorf("a second yes: %+v, %d commands more", o, dev.count()-n)
	}
}

// Too late, or not by somebody who may: nothing is sent, and it waits no longer.
func TestAYesThatIsLateOrNotAllowedSendsNothing(t *testing.T) {
	for _, c := range []struct {
		role  string
		until time.Duration
		asked int
	}{{"owner", 30 * time.Millisecond, 0}, {"visitor", time.Minute, 1}} {
		g, s, dev := doubting(t, c.until)
		on(s, "owner", time.Second)
		s.mu.Lock()
		id := ""
		for k := range s.doubted {
			id = k
		}
		s.mu.Unlock()
		if c.until < time.Second {
			time.Sleep(2 * c.until)
		}
		if o := yes(s, id, c.role); id == "" || o.Status != "refused" || dev.count() != 0 || len(g.said) != c.asked {
			t.Errorf("%s after %v: %q %+v, %d commands, the gate asked %d times", c.role, c.until, id, o, dev.count(), len(g.said))
		}
		if len(s.Doubts()) != 0 || len(s.pending) != 0 || len(s.passed) != 0 {
			t.Errorf("%s: %d doubts, %d pending, %d passed", c.role, len(s.Doubts()), len(s.pending), len(s.passed))
		}
	}
}

// The gate hears which rule ended the request and the device it chose, done or refused; at Ask there is no rule yet.
func TestTheGateHearsTheRuleAndWhatItChose(t *testing.T) {
	g := &fakeGate{ask: pass}
	s, dev, _ := gated(t, g)
	defer beating(s)()
	first, second := on(s, "owner", 5*time.Second), on(s, "owner", 5*time.Second)
	if first.Status != "done" || second.Status != "refused" || dev.count() == 0 {
		t.Fatalf("CONTROL: want done, then refused as it is on already: %+v, %+v", first, second)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	t.Logf("rules: %q", g.rules)
	if len(g.rules) != 2 || !strings.Contains(g.rules[0], "[U=u") || !strings.Contains(g.rules[1], "[U=u") || g.rules[0] == g.rules[1] {
		t.Errorf("rules: %q", g.rules)
	}
	if a, b := strings.SplitN(g.rules[0], "[", 2), strings.SplitN(g.rules[1], "[", 2); len(a) == 2 && len(b) == 2 && a[1] != b[1] {
		t.Errorf("one unit, two bindings: %q", g.rules)
	}
	for _, q := range g.asked {
		if q.Rule != "" {
			t.Errorf("a rule before any fired: %+v", q)
		}
	}
}

// A home asked to make its gate never opens without it.
func TestAHomeThatCannotMakeItsGateDoesNotOpen(t *testing.T) {
	t.Setenv("METIS_HOME_HA", "")
	root := filepath.Join(t.TempDir(), "home")
	if out, err := exec.Command("cp", "-rL", homeWorld(t), root).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	open := func(o Options) (*Service, error) {
		m, err := semhome.LoadMap(host.HomeMapPath(root))
		if err != nil {
			t.Fatal(err)
		}
		o.Root, o.Packages, o.Records, o.Sem, o.Device = root, []string{"air"}, "off", semhome.New(m, semhome.DefaultParams), &fakeDevice{}
		return Open(o)
	}
	if s, err := open(Options{}); err != nil || s == nil {
		t.Fatalf("CONTROL: the same home with no gate: %v", err)
	}
	made := false
	of := func([]string) (DirectorGate, error) { made = true; return nil, nil }
	if s, err := open(Options{GateOf: of}); err == nil || s != nil || made || !strings.Contains(err.Error(), "no director") {
		t.Errorf("with no director: %v, opened %v, made %v", err, s != nil, made)
	}
	if s, err := open(Options{GateOf: of, Gate: &fakeGate{ask: pass}}); err == nil || s != nil || made || !strings.Contains(err.Error(), "both") {
		t.Errorf("with both: %v, opened %v, made %v", err, s != nil, made)
	}
}
