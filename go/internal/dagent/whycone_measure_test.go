package dagent

// The why-cone's measurements (step 1 report): WHY_MEASURE=1 go test -run TestMeasureWhy -v ./internal/dagent/

import (
	"os"
	"runtime"
	"sort"
	"testing"
	"time"
)

func pct(d []time.Duration, p float64) time.Duration {
	s := append([]time.Duration(nil), d...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	return s[int(float64(len(s)-1)*p)]
}

// shapes of a shell's history: a light's long on/off chain; a counter whose atom never reaches 0; a mix.
func grow(f *feeder, shape string, n int) {
	for f.n < n {
		switch shape {
		case "chain":
			if f.counts["on"] > 0 {
				f.row("clause", "turn_off", "on", "", "off")
			} else {
				f.row("clause", "turn_on", "off", "", "on")
			}
		case "never0": // seen only grows, and is read: its makers pass the limit
			f.row("exo", "tick", "", "", "t")
			f.row("clause", "count", "t", "", "seen")
			f.row("clause", "report", "", "seen", "said")
		default:
			f.row("exo", "do +req", "", "", "req")
			f.row("clause", "take", "req", "home", "cmd")
			f.row("clause", "act", "cmd", "", "done")
			f.row("clause", "settle", "done", "", "")
		}
		f.beat++
	}
}

func TestMeasureWhy(t *testing.T) {
	if os.Getenv("WHY_MEASURE") == "" {
		t.Skip("WHY_MEASURE=1 to measure")
	}
	// the added time per row, on the kitchen day's real rows: the beats' own time per row (the serving loop, the
	// index off), against the index's add replayed over the same rows (their events and counts as the shell had them)
	var beat []time.Duration
	var rows []FiredRow
	var base map[string]int
	for i := 0; i < 20; i++ {
		whyFault = func(int) { panic("off") }
		ags, d := kitchenDayTimed(t)
		whyFault = nil
		n := 0
		for _, a := range ags {
			n += len(a.Sh.Rows)
		}
		beat = append(beat, d/time.Duration(n))
		rows, base = ags[0].Sh.Rows, ags[0].Sh.BaseCounts
	}
	var adds []time.Duration
	for i := 0; i < 50; i++ {
		x := newWhyIndex(base)
		counts := map[string]int{}
		for a, n := range base {
			counts[a] = n
		}
		for k, r := range rows {
			for _, c := range r.Ev.Consume {
				counts[c.Atom] = max(0, counts[c.Atom]-c.N)
			}
			for _, c := range r.Ev.Produce {
				counts[c.Atom] += c.N
			}
			t0 := time.Now()
			x.add(k+1, 0, r, counts)
			adds = append(adds, time.Since(t0))
		}
		if x.Off() != "" {
			t.Fatalf("replay: %s", x.Off())
		}
	}
	t.Logf("the kitchen day (%d rows in its first agent): a beat's time per row median %v p99 %v; the index's add median %v p99 %v (%.1f%% of the median row)",
		len(rows), pct(beat, .5), pct(beat, .99), pct(adds, .5), pct(adds, .99), 100*float64(pct(adds, .5))/float64(pct(beat, .5)))

	// memory per 1,000 records
	var m0, m1 runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&m0)
	g := newFeeder(map[string]int{"home": 1})
	grow(g, "mix", WhyMaxRecords)
	runtime.GC()
	runtime.ReadMemStats(&m1)
	t.Logf("memory: %d records, %.0f KB per 1,000", g.x.Records(), float64(m1.HeapAlloc-m0.HeapAlloc)/1024/float64(g.x.Records())*1000)
	// Why at each age, each shape, each stop rule
	for _, shape := range []string{"mix", "chain", "never0"} {
		for _, n := range []int{500, 2000, 8000, 20000} {
			h := newFeeder(map[string]int{"off": 1, "home": 1})
			grow(h, shape, n)
			last := h.n
			for h.x.recs[last].kind == "exo" {
				last--
			}
			rule := h.x.recs[last].name
			for _, stop := range []string{WhyFull, WhyRepeat, WhyWindow} {
				var ds []time.Duration
				var c WhyCone
				for i := 0; i < 300; i++ {
					t0 := time.Now()
					c = h.x.Cone(WhyAsk{Row: last, Rule: rule, Stop: stop, FromBeat: h.beat - 2})
					ds = append(ds, time.Since(t0))
				}
				t.Logf("Why %-6s %5d rows %-6s: p50 %8v p99 %8v  entries %3d stops %3d", shape, n, stop, pct(ds, .5), pct(ds, .99), len(c.Entries), len(c.Stops))
			}
		}
	}
}
