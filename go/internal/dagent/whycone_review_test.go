package dagent

import (
	"testing"

	"github.com/metis-lang-dev/metis-agent/go/internal/rt"
)

// The repeat rule keeps a ground rule's NEWEST firing in the cone, also when an older one is found first: the root
// takes what an old firing made directly, and what the newest made through a longer way.
func TestRepeatKeepsTheNewestFiringHoweverItIsFound(t *testing.T) {
	g := newFeeder(map[string]int{"s1": 1, "s2": 1})
	o := g.row("clause", "make", "s1", "", "old")
	n := g.row("clause", "make", "s2", "", "new")
	v := g.row("clause", "carry", "new", "", "r")
	rt := g.row("clause", "end", "old r", "", "done")
	c := g.x.Cone(WhyAsk{Row: rt, Rule: "end", Stop: WhyRepeat})
	already := 0
	for _, s := range c.Stops {
		if s.Kind == "already" && s.Row == o {
			already++
		}
	}
	if !eq(rowsOf(c), []int{n, v, rt}) || already != 1 {
		t.Errorf("found first and older: rows %v, want %v (row %d is older: already); stops %v", rowsOf(c), []int{n, v, rt}, o, stopsOf(c))
	}
}

// The count of an "already" stop is of firings, not of links: one firing that gave two atoms is one.
func TestRepeatCountsFiringsAndNotLinks(t *testing.T) {
	f := newFeeder(map[string]int{"s1": 1, "s2": 1})
	f.row("clause", "make", "s1", "", "a b")
	f.row("clause", "make", "s2", "", "c")
	root := f.row("clause", "end", "c a b", "", "done") // the newest firing's first, so the older one is the repeat
	c := f.x.Cone(WhyAsk{Row: root, Rule: "end", Stop: WhyRepeat})
	total := 0
	for _, s := range c.Stops {
		if s.Kind == "already" {
			total += s.Count
		}
	}
	if total != 1 {
		t.Errorf("one older firing, counted %d; stops %+v", total, c.Stops)
	}
}

// A row that lists an atom twice is one maker.
func TestARowIsOneMakerOfAnAtom(t *testing.T) {
	f := newFeeder(map[string]int{"s": 1})
	f.n++
	ev := rt.Event{Kind: "clause", Name: "make", Consume: cnt("s"), Produce: []rt.Count{{Atom: "a", N: 1}, {Atom: "a", N: 1}}}
	delete(f.counts, "s")
	f.counts["a"] = 2
	f.x.add(f.n, 0, FiredRow{Kind: "clause", Ev: ev}, f.counts)
	root := f.row("clause", "end", "a", "", "done")
	if l := parentsOf(t, f, root, "end")["a"]; l.OneOf() || len(l.Makers) != 1 {
		t.Errorf("one row made both: %+v", l)
	}
}

type linesHost struct {
	rt.Host
	lines []string
}

func (h *linesHost) Tick(map[string]int) ([]string, bool) { return h.lines, false }

// One input that puts an atom in and takes it away, in either order, in a real shell.
func TestAnInputThatPutsInAndTakesAwayTheSameAtom(t *testing.T) {
	tried := map[bool]int{} // by whether the atom was there
	for _, lines := range [][]string{{"-%s 1", "+%s 1"}, {"+%s 1", "-%s 1"}, {"+%s 1", "-%s 2"}, {"+%s 2", "-%s 1", "+%s 1"}} {
		for _, have := range []bool{true, false} {
			for _, a := range kitchenDay(t) {
				sh := a.Sh
				atom := ""
				for at := range sh.Why.counts {
					if sh.Counts.N[at] == 1 {
						atom = at
					}
				}
				if !have {
					for _, r := range sh.Rows {
						for _, c := range r.Ev.Consume {
							if sh.Counts.N[c.Atom] == 0 {
								atom = c.Atom
							}
						}
					}
				}
				if atom == "" {
					continue
				}
				var do []string
				for _, l := range lines {
					do = append(do, l[:1]+atom+l[3:])
				}
				sh.Plugin = &linesHost{Host: sh.Plugin, lines: do}
				if _, _, err := sh.Tick(true); err != nil {
					t.Fatalf("%s %v: %v", a.Name, do, err)
				}
				tried[have]++
				last := sh.Rows[len(sh.Rows)-1].Ev
				if off := sh.Why.Off(); off != "" {
					t.Errorf("%s %v: the index is off: %s (the event: consume %v produce %v)", a.Name, do, off, last.Consume, last.Produce)
				}
			}
		}
	}
	if tried[true] < 4 || tried[false] < 4 {
		t.Errorf("CONTROL: tried %v", tried)
	}
}
