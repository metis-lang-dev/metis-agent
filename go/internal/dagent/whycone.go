package dagent

// The why-cone of one fired row, inside one domain's shell (s-eacd047d, claudia's task; the user: explaining only
// inside one domain, crossing domains is narration's). NOT causal.go's cone: that one is metispy's `why`, a graph
// of conflicts (order and read edges too), rebuilt from every row on request. This one walks back from a row
// through the rows that MAY HAVE MADE the tokens it consumed or read, from an index kept as rows are added.
//
// Makers: for each atom, the rows that may have made the tokens now there. Before a row's effects are applied, its
// parents are the makers of everything it consumes or reads ($). Then its consumes: an atom whose count reaches 0
// has its set emptied. Then its produces: the row is added. Tokens have no identity, so with several possible
// makers all are kept and the link is "one of"; none is picked. A consumer is not a maker; order alone, a row that
// only read what a later row used, and stage changes are no causes. Leaves: an exo row (an input: a request, a
// reading, a clock tick, a route; only what its name shows) and the base state (already so when the run began).
//
// What it claims: led to, relied on. NOT necessity (without this it would not have happened).
//
// Bounded: at most MaxRecords rows are kept per shell and MaxMakers makers per atom; past either the walk shows
// where it stopped (earlier, limit). A fault turns the index off for the shell, once, and the beat goes on as
// without it: nothing here is read by the rules, the sampler, replay or a hash.

import (
	"container/heap"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// whyFault is the tests' way to make the index fail at a row (nil in use).
var whyFault func(row int)

// Defaults (measured: see the step 1 report).
var (
	WhyMaxRecords = 5000
	WhyMaxMakers  = 32
)

// whyMakers is one atom's possible makers.
type whyMakers struct {
	rows    []int // rows, oldest first
	base    bool  // the base state holds some of the tokens
	dropped int   // how many more there were than WhyMaxMakers: the oldest were let go
}

func (m whyMakers) clone() whyMakers {
	return whyMakers{rows: append([]int(nil), m.rows...), base: m.base, dropped: m.dropped}
}

// WhyLink is what one row took or read: the atom, and who may have made it.
type WhyLink struct {
	Atom    string `json:"atom"`
	Read    bool   `json:"read,omitempty"` // read ($), not consumed
	Makers  []int  `json:"makers,omitempty"`
	Base    bool   `json:"base,omitempty"`
	Dropped int    `json:"dropped,omitempty"` // how many older possible makers were let go (WhyMaxMakers)
}

// OneOf: more than one possible maker (the base counts as one).
func (l WhyLink) OneOf() bool {
	n := len(l.Makers)
	if l.Base {
		n++
	}
	return n+l.Dropped > 1
}

type whyRec struct {
	row     int
	beat    int
	kind    string // clause | link | exo
	name    string
	parents []WhyLink
}

// WhyIndex is one shell's index.
type WhyIndex struct {
	mu      sync.Mutex
	off     string // "" on; else why it is off
	counts  map[string]int
	makers  map[string]whyMakers
	recs    map[int]whyRec
	order   []int            // the rows kept, oldest first
	evicted int              // rows at or below this are no longer kept
	OnOff   func(why string) // told once, when it turns off (the agent: its stderr)
}

func newWhyIndex(base map[string]int) *WhyIndex {
	x := &WhyIndex{counts: map[string]int{}, makers: map[string]whyMakers{}, recs: map[int]whyRec{}}
	for a, n := range base {
		if n > 0 {
			x.counts[a] = n
			x.makers[a] = whyMakers{base: true}
		}
	}
	return x
}

// Off is why the index is off ("" on).
func (x *WhyIndex) Off() string {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.off
}

func (x *WhyIndex) turnOff(why string) {
	if x.off == "" {
		x.off = why
		x.recs, x.makers, x.counts, x.order = nil, nil, nil, nil
		if x.OnOff != nil {
			x.OnOff(why)
		}
	}
}

// add records row n (its effects already applied to the shell's counts, `after`). It never fails the caller.
func (x *WhyIndex) add(n, beat int, r FiredRow, after map[string]int) {
	if x == nil {
		return
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.off != "" {
		return
	}
	defer func() {
		if p := recover(); p != nil {
			x.turnOff(fmt.Sprintf("a fault at row %d: %v", n, p))
		}
	}()
	if whyFault != nil {
		whyFault(n)
	}
	rec := whyRec{row: n, beat: beat, kind: r.Kind, name: r.Ev.Name}
	if r.Kind != "exo" { // an input is a leaf: no parents
		for _, c := range r.Ev.Consume {
			rec.parents = append(rec.parents, x.link(c.Atom, false))
		}
		for _, c := range r.Ev.Persist {
			rec.parents = append(rec.parents, x.link(c.Atom, true))
		}
	}
	touched := map[string]bool{}
	for _, c := range r.Ev.Consume {
		have := x.counts[c.Atom]
		take := c.N
		if take > have { // a retraction of more than there is
			take = have
		}
		x.counts[c.Atom] = have - take
		if x.counts[c.Atom] == 0 {
			delete(x.counts, c.Atom)
			delete(x.makers, c.Atom)
		}
		touched[c.Atom] = true
	}
	for _, c := range r.Ev.Produce {
		if c.N <= 0 {
			continue
		}
		x.counts[c.Atom] += c.N
		m := x.makers[c.Atom].clone()
		if k := len(m.rows); k == 0 || m.rows[k-1] != n { // an atom listed twice: one maker
			m.rows = append(m.rows, n)
		}
		if k := len(m.rows) - WhyMaxMakers; k > 0 {
			m.rows, m.dropped = m.rows[k:], m.dropped+k
		}
		x.makers[c.Atom] = m
		touched[c.Atom] = true
	}
	for a := range touched { // the runtime's Event against the shell's counts: if they differ, do not guess
		if x.counts[a] != after[a] {
			x.turnOff(fmt.Sprintf("row %d: %s is %d by its event, %d in the shell", n, a, x.counts[a], after[a]))
			return
		}
	}
	x.recs[n] = rec
	x.order = append(x.order, n)
	for len(x.order) > WhyMaxRecords {
		delete(x.recs, x.order[0])
		x.evicted = x.order[0]
		x.order = x.order[1:]
	}
}

// makersOf is a copy of the atoms' makers now, for putBack.
func (x *WhyIndex) makersOf(atoms []string) map[string]whyMakers {
	if x == nil {
		return nil
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	was := map[string]whyMakers{}
	for _, a := range atoms {
		if m, ok := x.makers[a]; ok { // none when it is off
			was[a] = m.clone()
		}
	}
	return was
}

// putBack: each of these atoms is again as it was when makersOf copied its makers, because what happened since was
// taken back whole (a director's question). So they are its makers again: not the rows that were taken back, nor the
// row that took them back. An atom that was not there then has no makers now, as its count is 0 again. counts is how
// many there were then. If one is not so now, the index is wrong and turns itself off: it does not guess.
func (x *WhyIndex) putBack(was map[string]whyMakers, counts map[string]int) {
	if x == nil {
		return
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.off != "" {
		return
	}
	for a, m := range was {
		if x.counts[a] != counts[a] {
			x.turnOff(fmt.Sprintf("%s was put back to %d, and is %d in the index", a, counts[a], x.counts[a]))
			return
		}
		x.makers[a] = m
	}
}

func (x *WhyIndex) link(atom string, read bool) WhyLink {
	m := x.makers[atom]
	return WhyLink{Atom: atom, Read: read, Makers: append([]int(nil), m.rows...), Base: m.base, Dropped: m.dropped}
}

// Stop rules.
const (
	WhyFull   = "full"   // every maker, up to the limit
	WhyWindow = "window" // a maker from before the window is shown as already so, not expanded
	WhyRepeat = "repeat" // newest to oldest, a ground rule already in the cone is shown again, not expanded
)

// WhyAsk is one question to the index.
type WhyAsk struct {
	Row      int
	Rule     string // the row's event name, checked
	Stop     string // full | window | repeat
	FromBeat int    // window: makers fired before this beat are "already so"
	MaxRows  int    // the walk's limit (0: 200)
}

// WhyEntry is one row in the cone.
type WhyEntry struct {
	Row  int       `json:"row"`
	Rule string    `json:"rule"` // the event's name, with its bindings
	Kind string    `json:"kind"` // clause | link
	Beat int       `json:"beat"`
	Took []WhyLink `json:"took,omitempty"`
	Gave []WhyGave `json:"gave,omitempty"` // the atoms it may have given to which row of the cone
}

// WhyGave is one link down the cone: this row may have made an atom the other row took or read.
type WhyGave struct {
	Atom  string `json:"atom"`
	To    int    `json:"to"`
	OneOf bool   `json:"one_of,omitempty"`
}

// WhyStop is a place the walk stopped, and why.
type WhyStop struct {
	Kind  string `json:"kind"` // input | start | earlier | already | limit
	Row   int    `json:"row,omitempty"`
	Rule  string `json:"rule,omitempty"`
	Atom  string `json:"atom,omitempty"`
	To    int    `json:"to"`              // the row that took it
	Count int    `json:"count,omitempty"` // repeat: how often that rule is behind it; limit with no row: the makers let go
	OneOf bool   `json:"one_of,omitempty"`
}

// WhyCone is the answer: data, no text.
type WhyCone struct {
	Status  string     `json:"status"` // ok | another run | not kept | not that rule | unavailable
	Why     string     `json:"why,omitempty"`
	Root    int        `json:"root"`
	Stop    string     `json:"stop"`
	Entries []WhyEntry `json:"entries,omitempty"`
	Stops   []WhyStop  `json:"stops,omitempty"`
}

// Cone walks back from one row. The result is the caller's own (copied under the index's lock). A fault turns the
// index off, as in add, and never reaches the caller.
func (x *WhyIndex) Cone(q WhyAsk) (out WhyCone) {
	out = WhyCone{Root: q.Row, Stop: q.Stop}
	if x == nil {
		out.Status, out.Why = "unavailable", "no index"
		return out
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.off != "" {
		out.Status, out.Why = "unavailable", x.off
		return out
	}
	defer func() {
		if p := recover(); p != nil {
			x.turnOff(fmt.Sprintf("a fault in the cone of row %d: %v", q.Row, p))
			out = WhyCone{Status: "unavailable", Why: x.off, Root: q.Row, Stop: q.Stop}
		}
	}()
	if whyFault != nil {
		whyFault(q.Row)
	}
	root, ok := x.recs[q.Row]
	switch {
	case !ok && q.Row <= x.evicted:
		out.Status, out.Why = "not kept", fmt.Sprintf("row %d is older than the %d rows kept", q.Row, WhyMaxRecords)
		return out
	case !ok:
		out.Status, out.Why = "not kept", fmt.Sprintf("no row %d in this run", q.Row)
		return out
	case root.name != q.Rule:
		out.Status, out.Why = "not that rule", fmt.Sprintf("row %d is %s", q.Row, root.name)
		return out
	case root.kind == "exo":
		out.Status, out.Why = "not that rule", fmt.Sprintf("row %d is an input (%s), not a rule", q.Row, root.name)
		return out
	}
	limit := q.MaxRows
	if limit <= 0 {
		limit = 200
	}
	// Newest row first. A maker is always older than what it made, so when a row's turn comes every link to it is
	// known, and it is decided once: in the cone, or a stop. (Decided as it is found, an older firing found first
	// would keep a newer one out of the cone under the repeat rule, and be counted once for each link.)
	in := map[int]*WhyEntry{}
	seenRule := map[string]bool{} // repeat: the ground rules in the cone
	stopAt := map[string]int{}    // repeat: the rule's stop, to count its older firings
	links := map[int][]WhyGave{root.row: nil}
	queue := &newestFirst{root.row}
	for queue.Len() > 0 {
		r := heap.Pop(queue).(int)
		rec, gave := x.recs[r], links[r]
		stop := func(kind string) {
			for _, g := range gave {
				out.Stops = append(out.Stops, WhyStop{Kind: kind, Row: r, Rule: rec.name, Atom: g.Atom, To: g.To, OneOf: g.OneOf})
			}
		}
		if r != root.row {
			switch {
			case q.Stop == WhyWindow && rec.beat < q.FromBeat:
				stop("already")
				continue
			case q.Stop == WhyRepeat && seenRule[rec.name]:
				if i, ok := stopAt[rec.name]; ok {
					out.Stops[i].Count++
				} else {
					g := gave[0]
					stopAt[rec.name] = len(out.Stops)
					out.Stops = append(out.Stops, WhyStop{Kind: "already", Row: r, Rule: rec.name, Atom: g.Atom, To: g.To, Count: 1, OneOf: g.OneOf})
				}
				continue
			case len(in) >= limit:
				stop("limit")
				continue
			}
		}
		seenRule[rec.name] = true
		in[r] = &WhyEntry{Row: r, Rule: rec.name, Kind: rec.kind, Beat: rec.beat, Took: rec.parents, Gave: gave}
		for _, l := range rec.parents {
			one := l.OneOf()
			if l.Base {
				out.Stops = append(out.Stops, WhyStop{Kind: "start", Atom: l.Atom, To: r, OneOf: one})
			}
			if l.Dropped > 0 {
				out.Stops = append(out.Stops, WhyStop{Kind: "limit", Atom: l.Atom, To: r, Count: l.Dropped, OneOf: one})
			}
			for i := len(l.Makers) - 1; i >= 0; i-- {
				m := l.Makers[i]
				mr, kept := x.recs[m]
				switch {
				case !kept:
					out.Stops = append(out.Stops, WhyStop{Kind: "earlier", Row: m, Atom: l.Atom, To: r, OneOf: one})
				case mr.kind == "exo":
					out.Stops = append(out.Stops, WhyStop{Kind: "input", Row: m, Rule: mr.name, Atom: l.Atom, To: r, OneOf: one})
				default:
					if _, found := links[m]; !found {
						heap.Push(queue, m)
					}
					links[m] = append(links[m], WhyGave{Atom: l.Atom, To: r, OneOf: one})
				}
			}
		}
	}
	for _, e := range in {
		c := *e
		c.Took = append([]WhyLink(nil), e.Took...)
		c.Gave = append([]WhyGave(nil), e.Gave...)
		out.Entries = append(out.Entries, c)
	}
	sort.Slice(out.Entries, func(i, j int) bool { return out.Entries[i].Row < out.Entries[j].Row })
	out.Status = "ok"
	return out
}

// Records is how many rows the index keeps now.
func (x *WhyIndex) Records() int {
	x.mu.Lock()
	defer x.mu.Unlock()
	return len(x.recs)
}

// newestFirst is the walk's queue of rows.
type newestFirst []int

func (q newestFirst) Len() int           { return len(q) }
func (q newestFirst) Less(i, j int) bool { return q[i] > q[j] }
func (q newestFirst) Swap(i, j int)      { q[i], q[j] = q[j], q[i] }
func (q *newestFirst) Push(x any)        { *q = append(*q, x.(int)) }
func (q *newestFirst) Pop() any {
	old := *q
	x := old[len(old)-1]
	*q = old[:len(old)-1]
	return x
}

// runSeq makes run ids unique within one process; the process's random part makes them unique across restarts, also
// where the clock goes back at a start (a Raspberry Pi has no clock of its own). An id names a shell's run in the replies' ref; nothing else reads it.
var (
	runSeq  atomic.Uint64
	runSalt = func() string {
		var b [8]byte
		_, _ = rand.Read(b[:]) // crypto/rand: never the sampler's
		return hex.EncodeToString(b[:])
	}()
)

// NewRunID makes a shell's run id. Tests replace it with a fixed one.
var NewRunID = func() string {
	return fmt.Sprintf("%x-%s-%d", time.Now().UnixNano(), runSalt, runSeq.Add(1))
}

// ServedAgent is the agent of domain d in what a server serves (one agent, or a composition's), nil if none.
func ServedAgent(s Server, d string) *Agent {
	ags, _ := agentsOf(s)
	return ags[d]
}
