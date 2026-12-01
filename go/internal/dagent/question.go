package dagent

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

// A question is one beat of the composition's own director that is no arrival: rules it includes beside its routing
// (Nina's ontology) are asked something (asked(..), became(..), noted(..)), and what they conclude is read and taken
// away again. It is a transaction on the director's REAL counts; nothing is worked out from the trace, whose rows
// hold the lines put in as well.

// ErrDirectorBusy: the director is routing, or has something waiting. It is well: ask again at a later beat.
var ErrDirectorBusy = errors.New("the director is busy")

// ErrDirectorFailed: the director did not answer. Never silence, and never a "no". When what was asked could not be
// taken away again its state is unknown, and every later question fails too, until the composition is loaded again.
var ErrDirectorFailed = errors.New("the director failed")

// Asked says what in the director's program is the asker's: Owns an atom (all else is the director's own, and is
// never touched), Keep those of them that are the rules' memory.
type Asked struct {
	Owns, Keep func(atom string) bool
}

func (t *Tick) directorCounts(a *Agent) map[string]int {
	out := map[string]int{}
	for x, n := range a.Sh.Counts.Map() {
		if n != 0 {
			out[x] = n
		}
	}
	return out
}

// busy: something of the director's own is under way or waits. A host that cannot say whether lines wait for its next
// tick cannot be asked at all.
func (t *Tick) busy(a *Agent, now map[string]int) (string, error) {
	var h any = a.Sh.Plugin
	if g, ok := h.(gatedHost); ok {
		h = g.Host
	}
	q, ok := h.(interface{ Queued() bool })
	switch {
	case !ok:
		return "", fmt.Errorf("%w: its host does not say whether lines wait (%T)", ErrDirectorFailed, h)
	case len(t.Dir.Queue) > 0:
		return "an arrival waits", nil
	case q.Queued():
		return "a line waits for its tick", nil
	case a.cut:
		return "its last beat was cut short", nil
	case t.dirTraces != nil:
		return "it is in a beat", nil
	}
	for x := range now {
		switch kindOfAtom(x) {
		case "seen", "idle", "pending", "rerouted":
			return x, nil
		}
	}
	return "", nil
}

// askBeat puts the lines in and gives the director one beat: its trace rows, or the first thing that went wrong. Every
// reply of both is read.
func (t *Tick) askBeat(name string, a *Agent, lines []string) (rows []TraceRow, err error) {
	var traces [][]TraceRow
	t.dirTraces = &traces
	defer func() { t.dirTraces = nil }()
	ls := make([]any, len(lines))
	for i, l := range lines {
		ls[i] = l
	}
	for _, msg := range []map[string]any{{"world": ls}, {"clock": "beat"}} {
		for _, r := range t.serve(name, msg) {
			if r["kind"] == "error" {
				if err == nil {
					err = fmt.Errorf("%w: %v", ErrDirectorFailed, r["error"])
				}
				continue
			}
			t.sift(name, r)
		}
		if err != nil {
			return nil, err
		}
	}
	for _, tr := range traces {
		rows = append(rows, tr...)
	}
	switch {
	case a.Over:
		return rows, fmt.Errorf("%w: its run is over", ErrDirectorFailed)
	case a.cut:
		return rows, fmt.Errorf("%w: its beat did not finish", ErrDirectorFailed)
	}
	return rows, nil
}

// Question asks, as one beat. → what the rules left that was not there before (so not what they used up), already
// taken away again but for their memory. ErrDirectorBusy: not asked, or asked in a beat that turned out to route (that
// is carried out, and nothing of the question stays). ErrDirectorFailed: no answer. Not for use within a beat.
func (t *Tick) Question(atoms []string, of Asked) (left []string, err error) {
	if t.Dir == nil {
		return nil, fmt.Errorf("%w: there is none", ErrDirectorFailed)
	}
	name := t.Dir.Name
	why := ""
	defer func() {
		f := F{"director": name, "atoms": atoms, "left": left, "beat": t.Beat}
		if err != nil {
			f["error"] = err.Error()
		}
		if why != "" {
			f["busy"] = why
		}
		t.journal("tick-question", f)
	}()
	if t.broken != "" {
		return nil, fmt.Errorf("%w: its state is unknown since: %s", ErrDirectorFailed, t.broken)
	}
	a := t.D.Agents[name]
	if a == nil {
		return nil, fmt.Errorf("%w: no member %s", ErrDirectorFailed, name)
	}
	for _, x := range atoms {
		if !of.Owns(x) {
			return nil, fmt.Errorf("%w: %s is not the asker's to put in", ErrDirectorFailed, x)
		}
	}
	before := t.directorCounts(a)
	if why, err = t.busy(a, before); err != nil {
		return nil, err
	} else if why != "" {
		return nil, ErrDirectorBusy
	}
	var owned []string
	for x := range before {
		if of.Owns(x) {
			owned = append(owned, x)
		}
	}
	made := a.Sh.Why.makersOf(owned)
	lines := make([]string, len(atoms))
	for i, x := range atoms {
		lines[i] = "+" + x
	}
	rows, err := t.askBeat(name, a, lines)
	if err != nil {
		// a question the rules cannot take (an atom they do not know) is refused whole; no more are asked only when it
		// cannot be seen that nothing of it stayed
		now := t.directorCounts(a)
		still, e := t.busy(a, now)
		if e != nil || still != "" || a.Over || len(t.putBack(before, now, of, func(x string) int { return before[x] })) > 0 || t.routes(rows, of) {
			t.broken = err.Error()
		}
		return nil, err
	}
	routed := t.routes(rows, of)
	after := t.directorCounts(a)
	for x, n := range after {
		if of.Owns(x) && n > before[x] {
			left = append(left, x)
		}
	}
	sort.Strings(left)
	// put back: only the asker's atoms, by what they are now; a beat that routed keeps none of its memory either (the
	// question is asked again)
	want := func(x string) int {
		if !routed && of.Keep(x) {
			return after[x]
		}
		return before[x]
	}
	if back := t.putBack(before, after, of, want); len(back) > 0 {
		more, e := t.askBeat(name, a, back)
		if e == nil {
			routed = t.routes(more, of) || routed
			rows = append(rows, more...)
			now := t.directorCounts(a)
			if off := t.putBack(before, now, of, want); len(off) > 0 {
				e = fmt.Errorf("%w: still to be taken away: %s", ErrDirectorFailed, strings.Join(off, " "))
			}
		}
		if e != nil {
			t.broken = e.Error()
			if routed {
				t.Dir.Absorb(rows)
			}
			return nil, e
		}
	}
	for x := range made { // the memory a question keeps has the makers it has now
		if !routed && of.Keep(x) {
			delete(made, x)
		}
	}
	a.Sh.Why.putBack(made, before)
	if routed {
		why = "its beat routed"
		t.Dir.Absorb(rows)
		return nil, ErrDirectorBusy
	}
	return left, nil
}

// routes: a rule of the director's own fired (its rows use or make an atom that is not the asker's). The lines a host
// puts in are no rule's.
func (t *Tick) routes(rows []TraceRow, of Asked) bool {
	for _, r := range rows {
		if r.Kind == "exo" {
			continue
		}
		for _, x := range append(append([]string{}, r.Consume...), r.Produce...) {
			if !of.Owns(x) {
				return true
			}
		}
	}
	return false
}

// putBack: the lines that make each of the asker's atoms what it must be.
func (t *Tick) putBack(before, now map[string]int, of Asked, want func(string) int) (lines []string) {
	all := map[string]bool{}
	for x := range before {
		all[x] = true
	}
	for x := range now {
		all[x] = true
	}
	for x := range all {
		if !of.Owns(x) {
			continue
		}
		if d := now[x] - want(x); d > 0 {
			lines = append(lines, fmt.Sprintf("-%s %d", x, d))
		} else if d < 0 {
			lines = append(lines, fmt.Sprintf("+%s %d", x, -d))
		}
	}
	sort.Strings(lines)
	return lines
}
