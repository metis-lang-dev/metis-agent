package dagent

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/metis-lang-dev/metis-agent/go/internal/rt"
)

func TestMain(m *testing.M) {
	NewRunID = func() string { return TestRun } // a fixed run id in every reply (helpers_test.go withRun)
	os.Exit(m.Run())
}

// -- a row feeder: the shell's own arithmetic (shell.go), the rows given as their events --------------------------

type feeder struct {
	x      *WhyIndex
	counts map[string]int
	n      int
	beat   int
}

func newFeeder(base map[string]int) *feeder {
	c := map[string]int{}
	for a, n := range base {
		c[a] = n
	}
	return &feeder{x: newWhyIndex(base), counts: c}
}

func cnt(spec string) []rt.Count { // "a b:2" -> [{a 1} {b 2}]
	var out []rt.Count
	for _, w := range strings.Fields(spec) {
		a, n := w, 1
		if i := strings.LastIndex(w, ":"); i > 0 {
			fmt.Sscan(w[i+1:], &n)
			a = w[:i]
		}
		out = append(out, rt.Count{Atom: a, N: n})
	}
	return out
}

// row adds one row: kind clause | link | exo; consume, persist, produce as "a b:2".
func (f *feeder) row(kind, name, consume, persist, produce string) int {
	f.n++
	ev := rt.Event{Kind: kind, Name: name, Consume: cnt(consume), Persist: cnt(persist), Produce: cnt(produce)}
	for _, c := range ev.Consume { // an exo retraction takes at most what there is (shell.go Tick, Adopt)
		f.counts[c.Atom] = max(0, f.counts[c.Atom]-c.N)
		if f.counts[c.Atom] == 0 {
			delete(f.counts, c.Atom)
		}
	}
	for _, c := range ev.Produce {
		f.counts[c.Atom] += c.N
	}
	k := kind
	f.x.add(f.n, f.beat, FiredRow{Kind: k, Ev: ev}, f.counts)
	return f.n
}

func rowsOf(c WhyCone) []int {
	var out []int
	for _, e := range c.Entries {
		out = append(out, e.Row)
	}
	return out
}

func stopsOf(c WhyCone) []string {
	var out []string
	for _, s := range c.Stops {
		x := fmt.Sprintf("%s %d %s->%d", s.Kind, s.Row, s.Atom, s.To)
		if s.Count > 1 {
			x += fmt.Sprintf(" x%d", s.Count)
		}
		if s.OneOf {
			x += " oneof"
		}
		out = append(out, x)
	}
	sort.Strings(out)
	return out
}

func eq[T comparable](a, b []T) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// -- claudia's toy: look only reads the light, so it is no cause of turning it off ------------------------------

func TestLookIsNotACauseOfTurningOff(t *testing.T) {
	f := newFeeder(nil)
	f.row("exo", "do +switch_on", "", "", "switch_on")
	on := f.row("clause", "turn_on", "switch_on", "", "on")
	look := f.row("clause", "look", "", "on", "seen")
	f.row("exo", "do +switch_off", "", "", "switch_off")
	off := f.row("clause", "turn_off", "on switch_off", "", "off")
	c := f.x.Cone(WhyAsk{Row: off, Rule: "turn_off", Stop: WhyFull})
	if c.Status != "ok" || !eq(rowsOf(c), []int{on, off}) {
		t.Fatalf("cone of turn_off: %v %+v", rowsOf(c), c)
	}
	if want := []string{"input 1 switch_on->2", "input 4 switch_off->5"}; !eq(stopsOf(c), want) {
		t.Fatalf("stops %v, want %v", stopsOf(c), want)
	}
	// control: a rule that consumes what look made has look in its cone
	used := f.row("clause", "tell", "seen", "", "told")
	c = f.x.Cone(WhyAsk{Row: used, Rule: "tell", Stop: WhyFull})
	if !eq(rowsOf(c), []int{on, look, used}) {
		t.Fatalf("control: cone of tell %v", rowsOf(c))
	}
}

// -- a light's whole history, under each stop rule --------------------------------------------------------------

func sixOnOff() (*feeder, int) {
	f := newFeeder(map[string]int{"off": 1})
	var last int
	for i := 0; i < 3; i++ {
		f.beat++
		f.row("clause", "turn_on", "off", "", "on")
		f.beat++
		last = f.row("clause", "turn_off", "on", "", "off")
	}
	return f, last
}

func TestSixOnOffUnderEachStopRule(t *testing.T) {
	f, last := sixOnOff()
	full := f.x.Cone(WhyAsk{Row: last, Rule: "turn_off", Stop: WhyFull})
	if !eq(rowsOf(full), []int{1, 2, 3, 4, 5, 6}) || !eq(stopsOf(full), []string{"start 0 off->1"}) {
		t.Fatalf("full: %v %v", rowsOf(full), stopsOf(full))
	}
	win := f.x.Cone(WhyAsk{Row: last, Rule: "turn_off", Stop: WhyWindow, FromBeat: 5})
	if !eq(rowsOf(win), []int{5, 6}) || !eq(stopsOf(win), []string{"already 4 off->5"}) {
		t.Fatalf("window: %v %v", rowsOf(win), stopsOf(win))
	}
	rep := f.x.Cone(WhyAsk{Row: last, Rule: "turn_off", Stop: WhyRepeat})
	if !eq(rowsOf(rep), []int{5, 6}) || !eq(stopsOf(rep), []string{"already 4 off->5"}) {
		t.Fatalf("repeat: %v %v", rowsOf(rep), stopsOf(rep))
	}
	lim := f.x.Cone(WhyAsk{Row: last, Rule: "turn_off", Stop: WhyFull, MaxRows: 3})
	if !eq(rowsOf(lim), []int{4, 5, 6}) || !eq(stopsOf(lim), []string{"limit 3 on->4"}) {
		t.Fatalf("limit: %v %v", rowsOf(lim), stopsOf(lim))
	}
}

// A counter that needs three inputs, each made by the same ground rule: repeat expands the newest and shows the
// other two as one stop entry with its count (named, so not a miss); full shows all three.
func TestRepeatShowsTheCounterInputsItHides(t *testing.T) {
	f := newFeeder(nil)
	for i := 0; i < 3; i++ {
		f.row("exo", "do +tick", "", "", "tick")
		f.row("clause", "inc", "tick", "", "n")
	}
	top := f.row("clause", "three", "n:3", "", "done")
	full := f.x.Cone(WhyAsk{Row: top, Rule: "three", Stop: WhyFull})
	if !eq(rowsOf(full), []int{2, 4, 6, 7}) {
		t.Fatalf("full %v", rowsOf(full))
	}
	rep := f.x.Cone(WhyAsk{Row: top, Rule: "three", Stop: WhyRepeat})
	if !eq(rowsOf(rep), []int{6, 7}) || !eq(stopsOf(rep), []string{"already 4 n->7 x2 oneof", "input 5 tick->6"}) {
		t.Fatalf("repeat %v %v", rowsOf(rep), stopsOf(rep))
	}
}

// -- makers -----------------------------------------------------------------------------------------------------

func parentsOf(t *testing.T, f *feeder, row int, rule string) map[string]WhyLink {
	t.Helper()
	c := f.x.Cone(WhyAsk{Row: row, Rule: rule, Stop: WhyFull, MaxRows: 1})
	for _, e := range c.Entries {
		if e.Row == row {
			out := map[string]WhyLink{}
			for _, l := range e.Took {
				out[l.Atom] = l
			}
			return out
		}
	}
	t.Fatalf("no row %d: %+v", row, c)
	return nil
}

func TestTwoMakersThenANewOneAlone(t *testing.T) {
	f := newFeeder(nil)
	f.row("clause", "make1", "", "", "a")
	f.row("clause", "make2", "", "", "a")
	u1 := f.row("clause", "use1", "a", "", "x")
	if l := parentsOf(t, f, u1, "use1")["a"]; !eq(l.Makers, []int{1, 2}) || !l.OneOf() {
		t.Fatalf("two makers: %+v", l)
	}
	u2 := f.row("clause", "use2", "a", "", "y") // the count reaches 0
	if l := parentsOf(t, f, u2, "use2")["a"]; !eq(l.Makers, []int{1, 2}) || !l.OneOf() {
		t.Fatalf("still one of two: %+v", l)
	}
	m := f.row("clause", "make3", "", "", "a")
	u3 := f.row("clause", "use3", "a", "", "z")
	if l := parentsOf(t, f, u3, "use3")["a"]; !eq(l.Makers, []int{m}) || l.OneOf() || l.Base {
		t.Fatalf("after 0, a new maker alone: %+v", l)
	}
}

func TestConsumeAndMakeTheSameAtom(t *testing.T) {
	f := newFeeder(map[string]int{"a": 1}) // count 1: the base is gone, the row alone made it
	r := f.row("clause", "renew", "a", "", "a")
	if l := parentsOf(t, f, r, "renew")["a"]; !l.Base || len(l.Makers) != 0 {
		t.Fatalf("renew took the base's: %+v", l)
	}
	rd := f.row("clause", "read", "", "a", "b")
	if l := parentsOf(t, f, rd, "read")["a"]; !eq(l.Makers, []int{r}) || l.Base || !l.Read {
		t.Fatalf("count 1: %+v", l)
	}
	f = newFeeder(map[string]int{"a": 2}) // count 2: one of the base's is left, so both may have made it
	r = f.row("clause", "renew", "a", "", "a")
	rd = f.row("clause", "read", "", "a", "b")
	if l := parentsOf(t, f, rd, "read")["a"]; !eq(l.Makers, []int{r}) || !l.Base || !l.OneOf() {
		t.Fatalf("count 2: %+v", l)
	}
}

func TestReadOnlyAndConsumeWithRead(t *testing.T) {
	f := newFeeder(nil)
	f.row("clause", "mk_a", "", "", "a")
	f.row("clause", "mk_b", "", "", "b")
	r := f.row("clause", "peek", "", "a", "c") // read only: a stays, its makers too
	r2 := f.row("clause", "both", "b", "a", "d")
	if l := parentsOf(t, f, r, "peek")["a"]; !eq(l.Makers, []int{1}) || !l.Read {
		t.Fatalf("read: %+v", l)
	}
	p := parentsOf(t, f, r2, "both")
	if !eq(p["a"].Makers, []int{1}) || !p["a"].Read || !eq(p["b"].Makers, []int{2}) || p["b"].Read {
		t.Fatalf("consume and read: %+v", p)
	}
}

// -- inputs, the base, links ------------------------------------------------------------------------------------

func TestInputsTheBaseAndALink(t *testing.T) {
	f := newFeeder(map[string]int{"home": 1})
	f.row("exo", "do +a +b", "", "", "a b")
	f.row("exo", "do -b", "b", "", "")
	f.row("exo", "do -a 5", "a:5", "", "") // a retraction of more than there is
	f.row("exo", "do -home +a", "home", "", "a")
	f.row("link", "settle", "", "", "settled")
	u := f.row("clause", "use", "a settled", "", "x")
	c := f.x.Cone(WhyAsk{Row: u, Rule: "use", Stop: WhyFull})
	if c.Status != "ok" || !eq(rowsOf(c), []int{5, 6}) || !eq(stopsOf(c), []string{"input 4 a->6"}) {
		t.Fatalf("cone %v %v %+v", rowsOf(c), stopsOf(c), c)
	}
	g := newFeeder(map[string]int{"home": 1})
	u = g.row("clause", "stay", "", "home", "y")
	if c := g.x.Cone(WhyAsk{Row: u, Rule: "stay", Stop: WhyFull}); !eq(stopsOf(c), []string{"start 0 home->1"}) {
		t.Fatalf("base: %v", stopsOf(c))
	}
	if c := g.x.Cone(WhyAsk{Row: 1, Rule: "nope", Stop: WhyFull}); c.Status != "not that rule" {
		t.Fatalf("rule checked: %+v", c)
	}
}

func TestTheEventAgainstTheShellsCountsTurnsItOff(t *testing.T) {
	f := newFeeder(nil)
	f.row("clause", "mk", "", "", "a")
	f.n++
	f.x.add(f.n, 0, FiredRow{Kind: "clause", Ev: rt.Event{Name: "odd", Produce: cnt("b")}}, map[string]int{"a": 1, "b": 2})
	if c := f.x.Cone(WhyAsk{Row: 1, Rule: "mk", Stop: WhyFull}); c.Status != "unavailable" || !strings.Contains(c.Why, "b is 1 by its event, 2 in the shell") {
		t.Fatalf("%+v", c)
	}
}

// -- limits and faults ------------------------------------------------------------------------------------------

func TestTheLimitsAreShown(t *testing.T) {
	defer func(r, m int) { WhyMaxRecords, WhyMaxMakers = r, m }(WhyMaxRecords, WhyMaxMakers)
	WhyMaxRecords, WhyMaxMakers = 4, 2
	f := newFeeder(nil)
	for i := 0; i < 3; i++ {
		f.row("clause", "mk", "", "", "a")
	}
	u := f.row("clause", "use", "a", "", "x")
	if c := f.x.Cone(WhyAsk{Row: u, Rule: "use", Stop: WhyFull}); !eq(stopsOf(c), []string{"limit 0 a->4 oneof"}) || !eq(rowsOf(c), []int{2, 3, 4}) {
		t.Fatalf("makers limit: %v %v", rowsOf(c), stopsOf(c))
	}
	f.row("clause", "mk2", "", "", "b") // row 5: row 1 is let go
	v := f.row("clause", "use2", "b", "", "y")
	if c := f.x.Cone(WhyAsk{Row: 1, Rule: "mk", Stop: WhyFull}); c.Status != "not kept" {
		t.Fatalf("evicted: %+v", c)
	}
	if f.x.Records() != 4 {
		t.Fatalf("records %d", f.x.Records())
	}
	g := newFeeder(nil)
	g.row("clause", "mk", "", "", "a")
	for i := 0; i < 4; i++ {
		g.row("clause", "other", "", "", "z")
	}
	w := g.row("clause", "use", "a", "", "x") // its maker, row 1, is not kept any more
	if c := g.x.Cone(WhyAsk{Row: w, Rule: "use", Stop: WhyFull}); !eq(stopsOf(c), []string{"earlier 1 a->6"}) {
		t.Fatalf("earlier: %v", stopsOf(c))
	}
	_ = v
}

func TestAFaultTurnsTheIndexOffOnce(t *testing.T) {
	defer func() { whyFault = nil }()
	f := newFeeder(nil)
	var told []string
	f.x.OnOff = func(why string) { told = append(told, why) }
	f.row("clause", "mk", "", "", "a")
	whyFault = func(row int) {
		if row == 2 {
			panic("boom")
		}
	}
	f.row("clause", "mk", "", "", "a") // the caller goes on
	f.row("clause", "mk", "", "", "a")
	if len(told) != 1 || !strings.Contains(told[0], "boom") || f.x.Off() == "" {
		t.Fatalf("told %v off %q", told, f.x.Off())
	}
	if c := f.x.Cone(WhyAsk{Row: 1, Rule: "mk", Stop: WhyFull}); c.Status != "unavailable" {
		t.Fatalf("%+v", c)
	}
}

// -- concurrency ------------------------------------------------------------------------------------------------

func TestWhyWhileRowsAreAdded(t *testing.T) {
	f := newFeeder(nil)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 2000; i++ {
			f.row("clause", "mk", "", "", "a")
			f.row("clause", "use", "a", "", "b")
		}
	}()
	for i := 0; i < 500; i++ {
		c := f.x.Cone(WhyAsk{Row: 2, Rule: "use", Stop: WhyFull})
		if c.Status != "ok" && c.Status != "not kept" {
			t.Fatalf("%+v", c)
		}
	}
	wg.Wait()
}

// -- random small programs: the index against a slow recomputation from every row, written from the definition ---

type slowRow struct {
	kind                      string
	consume, persist, produce map[string]int
}

// slowCone is the definition, replayed from the base for every row it asks about: a row's parents are the makers
// of what it consumes or reads just before it; makers: emptied when the count reaches 0, the row added on produce.
func slowCone(base map[string]int, rows []slowRow, root int) (in map[int]bool, inputs map[int]bool, start bool) {
	makersBefore := func(k int) map[string]map[int]bool { // k: 1-based row; the sets before it, 0 = the base
		counts, mk := map[string]int{}, map[string]map[int]bool{}
		for a, n := range base {
			counts[a] = n
			mk[a] = map[int]bool{0: true}
		}
		for i := 1; i < k; i++ {
			r := rows[i-1]
			for a, n := range r.consume {
				counts[a] -= min(n, counts[a])
				if counts[a] == 0 {
					mk[a] = map[int]bool{}
				}
			}
			for a, n := range r.produce {
				if n > 0 {
					counts[a] += n
					if mk[a] == nil {
						mk[a] = map[int]bool{}
					}
					mk[a][i] = true
				}
			}
		}
		return mk
	}
	in, inputs = map[int]bool{root: true}, map[int]bool{}
	todo := []int{root}
	for len(todo) > 0 {
		k := todo[0]
		todo = todo[1:]
		mk := makersBefore(k)
		for _, side := range []map[string]int{rows[k-1].consume, rows[k-1].persist} {
			for a := range side {
				for m := range mk[a] {
					switch {
					case m == 0:
						start = true
					case rows[m-1].kind == "exo":
						inputs[m] = true
					case !in[m]:
						in[m] = true
						todo = append(todo, m)
					}
				}
			}
		}
	}
	return
}

func TestTheIndexIsTheDefinitionOnRandomPrograms(t *testing.T) {
	atoms := []string{"a", "b", "c", "d", "e"}
	for seed := int64(1); seed <= 300; seed++ {
		rng := rand.New(rand.NewSource(seed))
		base := map[string]int{}
		for _, a := range atoms {
			if rng.Intn(3) == 0 {
				base[a] = 1 + rng.Intn(2)
			}
		}
		f := newFeeder(base)
		var rows []slowRow
		for i := 0; i < 40; i++ {
			kind := "clause"
			if rng.Intn(4) == 0 {
				kind = "exo"
			}
			r := slowRow{kind: kind, consume: map[string]int{}, persist: map[string]int{}, produce: map[string]int{}}
			var held []string
			for a, n := range f.counts {
				if n > 0 {
					held = append(held, a)
				}
			}
			sort.Strings(held)
			if kind == "clause" {
				for _, a := range held {
					switch rng.Intn(4) {
					case 0:
						r.consume[a] = 1
					case 1:
						r.persist[a] = 1
					}
				}
			} else if len(held) > 0 && rng.Intn(2) == 0 {
				r.consume[held[rng.Intn(len(held))]] = 1 + rng.Intn(3) // may retract more than there is
			}
			r.produce[atoms[rng.Intn(len(atoms))]] = 1 + rng.Intn(2)
			spec := func(m map[string]int) string {
				var s []string
				for a, n := range m {
					s = append(s, fmt.Sprintf("%s:%d", a, n))
				}
				sort.Strings(s)
				return strings.Join(s, " ")
			}
			f.row(kind, fmt.Sprintf("r%d", i+1), spec(r.consume), spec(r.persist), spec(r.produce))
			rows = append(rows, r)
		}
		for root := 1; root <= len(rows); root++ {
			if rows[root-1].kind == "exo" {
				continue
			}
			c := f.x.Cone(WhyAsk{Row: root, Rule: fmt.Sprintf("r%d", root), Stop: WhyFull, MaxRows: 1000})
			in, inputs, start := slowCone(base, rows, root)
			var want []int
			for k := range in {
				want = append(want, k)
			}
			sort.Ints(want)
			gotIn := map[int]bool{}
			gotStart := false
			for _, s := range c.Stops {
				switch s.Kind {
				case "input":
					gotIn[s.Row] = true
				case "start":
					gotStart = true
				default:
					t.Fatalf("seed %d root %d: a stop %+v", seed, root, s)
				}
			}
			if c.Status != "ok" || !eq(rowsOf(c), want) || len(gotIn) != len(inputs) || gotStart != start {
				t.Fatalf("seed %d root %d:\n index %v inputs %v start %v\n slow  %v inputs %v start %v",
					seed, root, rowsOf(c), gotIn, gotStart, want, inputs, start)
			}
			for k := range inputs {
				if !gotIn[k] {
					t.Fatalf("seed %d root %d: input %d missing", seed, root, k)
				}
			}
		}
	}
}

// -- in a real shell: the kitchen pair's day (agent_test.go's stream) ---------------------------------------------

// kitchenDay serves the kitchen pair's recorded day: its agents.
func kitchenDay(t *testing.T) []*Agent {
	t.Helper()
	ags, _ := kitchenDayTimed(t)
	return ags
}

// kitchenDayTimed: kitchenDay, and the time its serving loop took (the agents' setup left out).
func kitchenDayTimed(t *testing.T) ([]*Agent, time.Duration) {
	t.Helper()
	var ags []*Agent
	for _, d := range kitchenPair(t) {
		a, err := NewAgent(d, 1, "replay")
		if err != nil {
			t.Fatal(err)
		}
		a.Sink.Path, a.Sink.Session = t.TempDir()+"/records.jsonl", "fixture"
		ags = append(ags, a)
	}
	var srv Server = NewDomains(ags)
	t.Cleanup(func() { srv.Close() })
	var ins []map[string]any
	jsonl(t, "testdata/days/kitchen.out.jsonl", func(raw []byte) {
		var row struct {
			In map[string]any `json:"in"`
		}
		if json.Unmarshal(raw, &row) == nil && row.In != nil {
			ins = append(ins, row.In)
		}
	})
	t0 := time.Now()
	for _, in := range ins {
		srv, _ = Serve(srv, in, nil)
	}
	return ags, time.Since(t0)
}

// TestEveryPathLeavesOneRecordPerRow: Sample, Tick and Adopt each add their row to the index, none skips it.
func TestEveryPathLeavesOneRecordPerRow(t *testing.T) {
	for _, a := range kitchenDay(t) {
		sh := a.Sh
		kinds := map[string]int{}
		for _, r := range sh.Rows {
			kinds[r.Kind]++
		}
		if sh.Why.Off() != "" || sh.Why.Records() != len(sh.Rows) || kinds["clause"] == 0 || kinds["exo"] == 0 {
			t.Fatalf("%s: %d records for %d rows %v (off: %q)", a.Name, sh.Why.Records(), len(sh.Rows), kinds, sh.Why.Off())
		}
		n := len(sh.Rows)
		var held string
		for at, c := range sh.Counts.N {
			if c > 0 {
				held = at
				break
			}
		}
		if _, err := sh.Adopt("test", map[string]int{held: 1}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := sh.Tick(true); err != nil {
			t.Fatal(err)
		}
		if _, _, err := sh.Sample(); err != nil {
			t.Fatal(err)
		}
		if len(sh.Rows) < n+2 || sh.Why.Records() != len(sh.Rows) {
			t.Fatalf("%s: after Adopt, Tick and Sample: %d records for %d rows", a.Name, sh.Why.Records(), len(sh.Rows))
		}
		if c := sh.Why.Cone(WhyAsk{Row: n + 1, Rule: sh.Rows[n].Ev.Name, Stop: WhyFull}); c.Status != "not that rule" {
			t.Fatalf("an adopted reading is an input, not a rule: %+v", c)
		}
	}
}

// TestTheIndexChangesNoBeat: the same day with the index failing from its first row fires the same rows and leaves
// the same counts.
func TestTheIndexChangesNoBeat(t *testing.T) {
	on := kitchenDay(t)
	whyFault = func(int) { panic("off for the test") }
	defer func() { whyFault = nil }()
	off := kitchenDay(t)
	for i := range on {
		if off[i].Sh.Why.Off() == "" {
			t.Fatalf("%s: the index did not turn off", off[i].Name)
		}
		if !eq(on[i].Sh.Fired, off[i].Sh.Fired) {
			t.Fatalf("%s: the rows fired differ with the index off", on[i].Name)
		}
		a, b := on[i].Sh.Counts.Map(), off[i].Sh.Counts.Map()
		if len(a) != len(b) {
			t.Fatalf("%s: counts differ", on[i].Name)
		}
		for k, v := range a {
			if b[k] != v {
				t.Fatalf("%s: %s is %d with the index, %d without", on[i].Name, k, v, b[k])
			}
		}
	}
}
