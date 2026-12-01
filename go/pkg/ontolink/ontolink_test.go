package ontolink

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/metis-lang-dev/metis-agent/go/pkg/portlink"
)

// ONTOLINK_NARRATIVES names a nina-narratives checkout with ontology/, devices/ and plugins/kitchen; METISC the
// compiler. The home's image is built from a copy: its director is the one that includes the ontology.
type rig struct {
	*Link
	t        *testing.T
	src      string
	dir      *portlink.Member
	kitchen  *portlink.Member
	step     string
	laid     bool
	carried  []Proposal
	said     []Said
	readings []string // the world's, for every question
}

var built struct {
	sync.Once
	src, home, kitchen string
	err                string
}

func images(t *testing.T) (src, home, kitchen string) {
	n, metisc := os.Getenv("ONTOLINK_NARRATIVES"), os.Getenv("METISC")
	if n == "" || metisc == "" {
		t.Skip("ONTOLINK_NARRATIVES (a nina-narratives checkout with ontology/) and METISC are not set")
	}
	built.Do(func() {
		tmp, _ := os.MkdirTemp("", "ontolink")
		for _, d := range []string{"devices", "ontology", "plugins"} {
			if out, err := exec.Command("cp", "-rL", filepath.Join(n, d), filepath.Join(tmp, d)).CombinedOutput(); err != nil {
				built.err = string(out)
				return
			}
		}
		build := func(dir string, args ...string) string {
			c := exec.Command(metisc, args...)
			c.Dir, c.Env = dir, append(os.Environ(), "METIS_HOME="+tmp)
			out, _ := c.CombinedOutput()
			m := regexp.MustCompile(`(?m)^wrote (\S+)`).FindSubmatch(out)
			if m == nil {
				built.err = dir + ": no image:\n" + string(out)
				return ""
			}
			var members string
			filepath.Walk(dir, func(p string, fi os.FileInfo, err error) error {
				if err == nil && fi.IsDir() && fi.Name() == "members" && filepath.Base(filepath.Dir(p)) == string(m[1]) {
					members = p
				}
				return nil
			})
			return members
		}
		built.src = tmp
		built.home = build(filepath.Join(tmp, "devices"), "build", ".")
		built.kitchen = build(filepath.Join(tmp, "plugins"), "--link", "kitchen")
	})
	if built.err != "" {
		t.Fatal(built.err)
	}
	return built.src, built.home, built.kitchen
}

func open(t *testing.T, name, members string) *portlink.Member {
	t.Helper()
	m, err := portlink.Open(name, filepath.Join(members, name))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	return m
}

func newRig(t *testing.T) *rig {
	t.Helper()
	src, home, kitchen := images(t)
	r := &rig{t: t, src: src, dir: open(t, "director", home), kitchen: open(t, "kitchen", kitchen), laid: true, step: "work"}
	tb, err := ReadTables(r.dir, filepath.Join(src, "ontology"))
	if err != nil {
		t.Fatal(err)
	}
	r.Link = &Link{D: MemberDirector{r.dir}, T: tb, Plugins: map[string]*Plugin{}}
	r.World = func(Frame) []string { return r.readings }
	r.Carry = func(p Proposal) { r.carried = append(r.carried, p) }
	r.Say = func(s Said) { r.said = append(r.said, s) }
	b, why, err := ReadBridge(tb, filepath.Join(src, "plugins", "kitchen"), "nina_ontology 2")
	if err != nil || len(why) > 0 {
		t.Fatalf("the kitchen's bridge: %v %v", err, why)
	}
	r.Plugins["kitchen"] = &Plugin{Bridge: b, M: r.kitchen, Report: func(string) Frame { return Frame{"minutes": "20"} },
		Readings: func(verb string, f Frame) []string {
			out := []string{"step_is(" + r.step + ")"}
			if verb != "COOK" {
				return out
			}
			if r.laid {
				return append(out, "laid_out", "supplies")
			}
			return append(out, "lacking_some")
		}}
	skills, why, err := ReadSkills(tb, filepath.Join(src, "ontology", "skills.yaml"), filepath.Join(src, "devices"))
	if err != nil || len(why) > 0 {
		t.Fatalf("her skills: %v %v", err, why)
	}
	for name, b := range skills {
		r.Plugins[name] = &Plugin{Bridge: b}
	}
	return r
}

func (r *rig) phase() string {
	st, _ := r.kitchen.Counts()
	for _, p := range []string{"potential", "under_way", "waiting", "paused"} {
		if st[p] > 0 {
			return p
		}
	}
	return "?"
}

func (r *rig) going(class string) int { st, _ := r.dir.Counts(); return st["going("+class+")"] }

func (r *rig) person(role, plugin, verb string) Outcome {
	r.t.Helper()
	o, err := r.Person(role, plugin, verb, Frame{})
	if err != nil {
		r.t.Fatal(err)
	}
	return o
}

func (r *rig) control(what string, ok bool) {
	r.t.Helper()
	if !ok {
		r.t.Fatalf("CONTROL failed, the test says nothing: %s", what)
	}
}

func (r *rig) proposed(deed, class string) *Proposal {
	for i := range r.carried {
		if r.carried[i].Ticket.Deed == deed && r.carried[i].Ticket.Class == class {
			return &r.carried[i]
		}
	}
	return nil
}

// ── the tables and the bridges come from the image ──

func TestTheTablesAreTheImages(t *testing.T) {
	r := newRig(t)
	for _, c := range []struct {
		dk                  [2]string
		applies, mild, last bool
	}{{[2]string{"begin", "cooking"}, true, false, true}, {[2]string{"pause", "cooking"}, true, true, false}, {[2]string{"open", "door"}, true, false, true},
		{[2]string{"open", "window"}, true, true, false}, {[2]string{"begin", "rain"}, false, false, false}, {[2]string{"begin", "bathing"}, true, false, false}} {
		if r.T.Applying[c.dk] != c.applies || r.T.Mild[c.dk] != c.mild || r.T.Lasting[c.dk] != c.last {
			t.Errorf("%v: applies %v mild %v lasting %v", c.dk, r.T.Applying[c.dk], r.T.Mild[c.dk], r.T.Lasting[c.dk])
		}
	}
	if !r.T.Allowed[[3]string{"guest", "raise", "music"}] || r.T.Allowed[[3]string{"guest", "remove", "entry"}] {
		t.Errorf("a guest's deeds: %v %v", r.T.Allowed[[3]string{"guest", "raise", "music"}], r.T.Allowed[[3]string{"guest", "remove", "entry"}])
	}
	if !r.T.Binds["broad"] || !r.T.Hints["related"] || !r.T.within("cooking", "procedure") || r.T.within("door", "opening") {
		t.Errorf("matches and the tree: %v %v", r.T.Binds, r.T.Hints)
	}
}

func TestHerSkillsAreDeedsOnClasses(t *testing.T) {
	r := newRig(t)
	n := 0
	for _, p := range r.Plugins {
		if p.M == nil {
			n += len(p.Bridge.Offers)
		}
	}
	if o := r.Plugins["lights"].Bridge.Offers; n != 41 || o["ON"].Deed != "begin" || o["OFF"].Deed != "end" {
		t.Errorf("%d verbs as deeds; the lights' ON and OFF: %+v", n, o)
	}
	if r.Plugins["habits"].Bridge.Kind != "replays" || r.Plugins["comfort"].Bridge.Kind != "reads" {
		t.Errorf("habits %q, comfort %q", r.Plugins["habits"].Bridge.Kind, r.Plugins["comfort"].Bridge.Kind)
	}
}

func TestABridgeIsRefusedWithItsReason(t *testing.T) {
	r := newRig(t)
	dir := filepath.Join(r.src, "plugins", "kitchen")
	orig, _ := os.ReadFile(filepath.Join(dir, "bridge.yaml"))
	defer os.WriteFile(filepath.Join(dir, "bridge.yaml"), orig, 0o644)
	for _, c := range [][3]string{
		{"ontology: nina_ontology 2", "ontology: nina_ontology 1", "it speaks"},
		{"class: cooking, labels: {en: {pref: recipe", "class: baking, labels: {en: {pref: recipe", "not one of her classes"},
		{"recipe:     {match: broad,", "recipe:     {match: close,", "none of its concepts is that class"},
		{"{deed: begin,  class: cooking, cmd: start,  about: recipe}", "{deed: begin,  class: rain, cmd: start}", "does not apply"},
		{"{deed: begin,  class: cooking, cmd: start,  about: recipe}", "{deed: begin,  class: bathing, cmd: start}", "not marked"},
		{"  PAUSE:  {deed: pause,  class: cooking, cmd: pause}\n", "", "neither offered nor its own"},
		{"readings: [\"coming(cooking)\"]", "readings: [\"arriving(cooking)\"]", "not an atom of her ontology"},
		{"idea: [begin, timer]", "idea: [begin, rain]", "not a deed that applies"},
	} {
		if !strings.Contains(string(orig), c[0]) {
			t.Fatalf("CONTROL: %q is not in the bridge", c[0])
		}
		os.WriteFile(filepath.Join(dir, "bridge.yaml"), []byte(strings.Replace(string(orig), c[0], c[1], 1)), 0o644)
		_, why, err := ReadBridge(r.T, dir, "nina_ontology 2")
		if err != nil || !strings.Contains(strings.Join(why, "; "), c[2]) {
			t.Errorf("%q: wanted a refusal saying %q, got %v %v", c[1], c[2], why, err)
		}
	}
}

// ── the director decides ──

func TestAMildDeedGoesAheadALastingOneIsWeighed(t *testing.T) {
	r := newRig(t)
	tk, o, err := r.Ask("owner", "kitchen", "COOK", Frame{"recipe": "pancakes"})
	if err != nil || o.Status != "admitted" || !tk.Held || tk.Proc == "" || r.Beats["kitchen"] != 0 {
		t.Fatalf("begin cooking, lasting, nothing against it: %+v %+v %v; the kitchen's beats %d", tk, o, err, r.Beats["kitchen"])
	}
	if o, err := r.Go(tk); err != nil || o.Status != "confirmed" || r.phase() != "under_way" || r.going("cooking") != 1 {
		t.Fatalf("carried out: %+v %v, %s, going %d", o, err, r.phase(), r.going("cooking"))
	}
	if tk, o, _ := r.Ask("owner", "kitchen", "PAUSE", nil); o.Status != "admitted" || tk.Held {
		t.Errorf("pause cooking, mild: %+v %+v", tk, o)
	}
}

func TestWhoMayAsk(t *testing.T) {
	r := newRig(t)
	for _, c := range []struct{ role, plugin, verb, status, reason string }{
		{"guest", "music", "LOUDER", "admitted", ""}, {"guest", "agenda", "TODO", "declined", "not_allowed"}, {"guest", "scenes", "NIGHT", "declined", "not_allowed"},
		{"owner", "scenes", "NIGHT", "admitted", ""}, {"", "music", "PLAY", "declined", "not_allowed"}, {"owner", "habits", "AGAIN", "declined", "cannot"},
		{"owner", "nobody", "X", "declined", "no_plugin"}, {"owner", "music", "DANCE", "declined", "cannot"}} {
		tk, o, err := r.Ask(c.role, c.plugin, c.verb, nil)
		if err != nil || o.Status != c.status || o.Reason != c.reason {
			t.Errorf("%+v: %+v %v", c, o, err)
		}
		r.Done(tk, Outcome{Status: "declined"})
	}
	if tk, o, _ := r.Ask("owner", "comfort", "QUERY", nil); o.Status != "admitted" || !tk.Read {
		t.Errorf("a question: %+v %+v", tk, o)
	}
	if tk, o, _ := r.Ask("owner", "kitchen", "NEXT", nil); o.Status != "admitted" || !tk.Read {
		t.Errorf("one of the kitchen's own verbs: %+v %+v", tk, o)
	}
}

// A lasting deed with something against it: a person hears why and may say yes, to that request only, and in time.
func TestADoubtedDeedWaitsForAPersonsYes(t *testing.T) {
	r := newRig(t)
	r.Plugins["laundry"] = &Plugin{Bridge: &Bridge{Plugin: "laundry", Domain: "laundry", Offers: map[string]Offer{"WASH": {Deed: "begin", Class: "washing"}}}}
	now := time.Unix(1000, 0)
	r.Now = func() time.Time { return now }
	r.readings = []string{"part(day)"}
	c, o, _ := r.Ask("owner", "laundry", "WASH", nil)
	r.control("by day nothing speaks against it", o.Status == "admitted" && c.Held)
	r.Done(c, Outcome{Status: "declined"})
	r.readings = []string{"part(night)"}
	tk, o, err := r.Ask("owner", "laundry", "WASH", nil)
	if err != nil || o.Status != "doubted" || len(o.Because) != 1 || o.Because[0] != "because(washing,noise,high)" || !tk.Doubted {
		t.Fatalf("at night: %+v %+v %v", tk, o, err)
	}
	if err := r.Done(tk, Outcome{Status: "confirmed"}); err != nil || r.going("washing") != 0 {
		t.Errorf("a doubted request cannot be done: going %d", r.going("washing"))
	}
	if _, o, _ := r.Ask("nina", "laundry", "WASH", nil); o.Status != "declined" || o.Reason != "doubted" {
		t.Errorf("a request that is not a person's and is doubted: %+v", o)
	}
	if _, o, _ := r.Confirm(Ticket{ID: tk.ID + 50}, "owner"); o.Status != "declined" {
		t.Errorf("a yes to another request: %+v", o)
	}
	if _, o, _ := r.Confirm(tk, "service"); o.Status != "declined" {
		t.Errorf("a yes that is not a person's: %+v", o)
	}
	yes, o, _ := r.Confirm(tk, "owner")
	if o.Status != "admitted" || yes.Proc == "" {
		t.Fatalf("the owner's yes: %+v %+v", yes, o)
	}
	if _, o, _ := r.Confirm(tk, "owner"); o.Status != "declined" {
		t.Errorf("a second yes: %+v", o)
	}
	if err := r.Done(yes, Outcome{Status: "confirmed"}); err != nil || r.going("washing") != 1 {
		t.Errorf("done after the yes: %v, going %d", err, r.going("washing"))
	}
	late, _, _ := r.Ask("owner", "laundry", "WASH", nil)
	now = now.Add(3 * time.Minute)
	if _, o, _ := r.Confirm(late, "owner"); o.Status != "expired" {
		t.Errorf("a yes after three minutes: %+v", o)
	}
}

// A director that FAILS fails every act, the mild too: its own outcome, and nothing is run.
func TestADirectorThatFailsFailsEveryAct(t *testing.T) {
	r := newRig(t)
	r.dir.Close()
	for _, verb := range []string{"COOK", "PAUSE"} {
		o, err := r.Person("owner", "kitchen", verb, Frame{})
		if err != nil || o.Status != "failed" || o.Reason != "director_failed" || o.Deed == "" {
			t.Errorf("%s: %+v %v", verb, o, err)
		}
		if _, _, err := r.Ask("owner", "kitchen", verb, nil); !errors.Is(err, ErrDirectorFailed) {
			t.Errorf("%s, Ask: %v", verb, err)
		}
	}
	if r.Beats["kitchen"] != 0 {
		t.Errorf("the director failed, and the kitchen ran %d beats", r.Beats["kitchen"])
	}
}

// ── done, sent, confirmed ──

func TestSentIsNotDone(t *testing.T) {
	r := newRig(t)
	tk, o, _ := r.Ask("owner", "air", "ON", nil)
	r.control("begin airing is admitted", o.Status == "admitted")
	if err := r.Done(tk, Outcome{Status: "sent"}); err != nil || r.going("airing") != 0 {
		t.Fatalf("sent to the device: %v; she takes airing to be going on (%d) with no reading", err, r.going("airing"))
	}
	if err := r.Confirmed(tk); err != nil || r.going("airing") != 1 {
		t.Errorf("a reading confirms it: %v, going %d", err, r.going("airing"))
	}
	r.Confirmed(tk)
	r.Done(tk, Outcome{Status: "confirmed"})
	if r.going("airing") != 1 {
		t.Errorf("confirmed again and done again: going %d", r.going("airing"))
	}
	never, _, _ := r.Ask("owner", "lights", "ON", nil)
	r.Done(never, Outcome{Status: "sent"})
	r.Done(never, Outcome{Status: "expired"})
	r.Confirmed(never)
	if r.going("lighting") != 0 {
		t.Errorf("a device that never answered: going %d", r.going("lighting"))
	}
	r.Confirmed(Ticket{ID: 999})
}

func TestABeginThatIsNotDoneIsUndone(t *testing.T) {
	r := newRig(t)
	r.control("the first cooking", r.person("owner", "kitchen", "COOK").Status == "confirmed" && r.phase() == "under_way")
	if o := r.person("owner", "kitchen", "COOK"); o.Status != "declined" || o.Reason != "refused" {
		t.Fatalf("a second start: %+v", o)
	}
	stop, o, _ := r.Ask("owner", "kitchen", "STOP", nil)
	if o.Status != "admitted" || stop.Proc != "p1" {
		t.Errorf("after the refused start, the stop is for %q: %+v", stop.Proc, o)
	}
	if o, err := r.Go(stop); err != nil || o.Status != "confirmed" || r.going("cooking") != 0 || r.phase() != "potential" {
		t.Errorf("stopped: %+v %v, going %d, %s", o, err, r.going("cooking"), r.phase())
	}
}

// ── her own ideas ──

func TestAnEveningWithTheKitchen(t *testing.T) {
	r := newRig(t)
	r.laid = false
	if o := r.person("owner", "kitchen", "COOK"); o.Status != "declined" || r.proposed("add", "entry") == nil || r.going("cooking") != 0 {
		t.Fatalf("an ingredient is missing: %+v; she proposes %+v", o, r.carried)
	}
	r.laid = true
	r.control("it begins", r.person("owner", "kitchen", "COOK").Status == "confirmed" && r.going("cooking") == 1)
	r.control("a step", r.person("owner", "kitchen", "NEXT").Status == "confirmed")
	r.step = "wait"
	r.control("a step that waits", r.person("owner", "kitchen", "NEXT").Status == "confirmed" && r.phase() == "waiting")
	timer := r.proposed("begin", "timer")
	if timer == nil || timer.Ticket.Plugin != "timers" || timer.Frame["for"] != "p2" || timer.Frame["wait"] != "w1" || timer.Frame["minutes"] != "20" {
		t.Fatalf("she proposes a timer for this wait: %+v", r.carried)
	}
	r.Done(timer.Ticket, Outcome{Status: "confirmed"})
	// everybody leaves: she proposes to pause, the kitchen refuses (it waits), and a person is alerted
	r.readings = []string{"at(cooking,here)"}
	if _, err := r.Tell(Frame{}, "became(presence,here,low)"); err != nil {
		t.Fatal(err)
	}
	alerted := false
	for _, s := range r.said {
		alerted = alerted || s.Kind == "alert"
	}
	if !alerted || r.phase() != "waiting" {
		t.Errorf("unattended: alerted %v, the kitchen %s", alerted, r.phase())
	}
	// it gets humid while it rains: dehumidifying has nobody; airing is not proposed
	r.readings = []string{"at(cooking,here)", "at(rain,outside)", "level_is(humidity,outside,high)"}
	n := len(r.carried)
	out, _ := r.Tell(Frame{}, "became(humidity,here,high)")
	if !has(out, "propose(begin,dehumidifying)") || has(out, "propose(begin,airing)") || len(r.carried) != n || len(r.Notes) != 0 {
		t.Errorf("humid, and rain: %v; carried %d more; notes %d", out, len(r.carried)-n, len(r.Notes))
	}
	r.readings = nil
	if err := r.WaitOver("p2", "w1"); err != nil || r.phase() != "under_way" {
		t.Fatalf("the wait is over: %v, %s", err, r.phase())
	}
	r.step = "last"
	if o := r.person("owner", "kitchen", "NEXT"); o.Status != "confirmed" || r.phase() != "potential" || r.going("cooking") != 0 {
		t.Errorf("the last step: %+v, %s, she takes cooking to be going on %d", o, r.phase(), r.going("cooking"))
	}
	t.Logf("beats: %v; crossings journaled: %d", r.Beats, len(r.Journal))
}

// A wait's identity is the host's: a ring for a wait that is over, or for another cooking, tells her nothing.
func TestARingForAWaitThatIsOverTellsNothing(t *testing.T) {
	r := newRig(t)
	r.person("owner", "kitchen", "COOK")
	r.step = "wait"
	r.person("owner", "kitchen", "NEXT")
	r.control("it waits", r.phase() == "waiting")
	r.control("a person goes on before the timer", r.person("owner", "kitchen", "RESUME").Status == "confirmed" && r.phase() == "under_way")
	beats := r.Beats["director"]
	if err := r.WaitOver("p1", "w1"); err != nil || r.Beats["director"] != beats {
		t.Errorf("the first wait's ring reached the director: %v", err)
	}
	r.person("owner", "kitchen", "NEXT")
	r.control("the second wait", r.phase() == "waiting")
	r.WaitOver("p1", "w1")
	if r.phase() != "waiting" {
		t.Errorf("the first wait's ring ended the second wait: %s", r.phase())
	}
	r.control("stopped", r.person("owner", "kitchen", "STOP").Status == "confirmed")
	r.step = "work"
	r.person("owner", "kitchen", "COOK")
	r.WaitOver("p1", "w2")
	r.WaitOver("p2", "w2")
	if r.phase() != "under_way" || r.Beats["director"] == 0 {
		t.Errorf("an old ring touched the next cooking: %s", r.phase())
	}
}

func TestHerProposalForASkillGoesToItsHost(t *testing.T) {
	r := newRig(t)
	r.readings = []string{"at(cooking,here)", "level_is(humidity,outside,low)"}
	if _, err := r.Tell(Frame{"room": "kitchen"}, "became(humidity,here,high)"); err != nil {
		t.Fatal(err)
	}
	p := r.proposed("begin", "airing")
	if p == nil || p.Ticket.Plugin != "air" || p.Ticket.Role != "nina" || p.Frame["room"] != "kitchen" {
		t.Fatalf("she proposes airing to the air skill: %+v", r.carried)
	}
	r.Done(p.Ticket, Outcome{Status: "sent"})
	if r.going("airing") != 0 {
		t.Errorf("sent is not going on")
	}
	r.Confirmed(p.Ticket)
	if r.going("airing") != 1 {
		t.Errorf("confirmed: going %d", r.going("airing"))
	}
	// a lasting idea, and one that is not hers to do, are said, not done
	r.readings = nil
	n := len(r.carried)
	r.Tell(nil, "idea(open,door)")
	if len(r.carried) != n || len(r.said) == 0 || r.said[len(r.said)-1].Deed != "open" {
		t.Errorf("her idea to open a door: carried %d more, said %+v", len(r.carried)-n, r.said)
	}
}

// What nothing explains is the model's; its proposal is her idea, and the director decides what becomes of it. A
// person is not made to wait for the model.
func TestTheModelsTurn(t *testing.T) {
	r := newRig(t)
	r.Tell(Frame{"room": "bedroom"}, "became(humidity,here,high)")
	r.control("nothing explains it: a note", len(r.Notes) == 1 && r.Notes[0].Atom == "why(humidity,high)" && len(r.carried) == 0)
	release, in := make(chan bool), make(chan bool, 1)
	r.Propose = func(n Note) (string, string, bool) { in <- true; <-release; return "begin", "airing", true }
	done := make(chan error)
	go func() { done <- r.NextSlot() }()
	<-in
	asked := make(chan Outcome, 1)
	go func() { _, o, _ := r.Ask("owner", "music", "PLAY", nil); asked <- o }()
	select {
	case o := <-asked:
		if o.Status != "admitted" {
			t.Errorf("meanwhile: %+v", o)
		}
	case <-time.After(700 * time.Millisecond):
		t.Errorf("a person's request waited for the model")
	}
	close(release)
	if err := <-done; err != nil || r.proposed("begin", "airing") == nil || r.proposed("begin", "airing").Frame["room"] != "bedroom" {
		t.Errorf("the model's proposal, as hers: %v %+v", err, r.carried)
	}
	r.Tell(nil, "became(humidity,here,high)")
	r.Propose = func(Note) (string, string, bool) { return "begin", "rain", true }
	n := len(r.carried)
	if err := r.NextSlot(); err != nil || len(r.carried) != n {
		t.Errorf("a proposal that makes no sense: %v, carried %d more", err, len(r.carried)-n)
	}
}

func TestConcurrentRequests(t *testing.T) {
	r := newRig(t)
	var wg sync.WaitGroup
	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			switch i % 3 {
			case 0:
				if tk, o, err := r.Ask("owner", "music", "PLAY", nil); err == nil && o.Status == "admitted" {
					r.Done(tk, Outcome{Status: "confirmed"})
				}
			case 1:
				r.Tell(nil, "became(humidity,here,high)")
			default:
				r.Person("owner", "kitchen", "NEXT", Frame{})
			}
		}(i)
	}
	wg.Wait()
	if r.going("music") != 8 {
		t.Errorf("8 musics begun at once: she counts %d", r.going("music"))
	}
}

// ── a busy director ──

// busyDirector is busy for its first n questions, and keeps what reached the real one.
type busyDirector struct {
	Director
	n     int
	asked []string
	fail  string // a question with this atom fails
}

func (d *busyDirector) Question(atoms ...string) ([]string, error) {
	if d.n > 0 {
		d.n--
		return nil, ErrDirectorBusy
	}
	for _, a := range atoms {
		if d.fail != "" && a == d.fail {
			return nil, errors.New("no answer")
		}
	}
	d.asked = append(d.asked, atoms[0])
	return d.Director.Question(atoms...)
}

func TestABusyDirectorIsAskedAgainAndIsNotAFailure(t *testing.T) {
	r := newRig(t)
	d := &busyDirector{Director: r.D, n: 1}
	r.D = d
	tk, o, err := r.Ask("owner", "music", "PLAY", nil)
	if !errors.Is(err, ErrDirectorBusy) || errors.Is(err, ErrDirectorFailed) || o.Status != "busy" || tk.ID != 0 {
		t.Fatalf("busy: %+v %+v %v", tk, o, err)
	}
	if len(d.asked) != 0 {
		t.Fatalf("a busy director was asked: %v", d.asked)
	}
	if _, o, err = r.Ask("owner", "music", "PLAY", nil); err != nil || o.Status != "admitted" {
		t.Fatalf("asked again: %+v %v", o, err)
	}
}

// What happened while she was busy is not lost: it is told, before anything else is asked.
func TestWhatHappenedWhileSheWasBusyIsToldFirst(t *testing.T) {
	r := newRig(t)
	tk, o, err := r.Ask("owner", "music", "PLAY", nil)
	r.control("music may begin", err == nil && o.Status == "admitted")
	d := &busyDirector{Director: r.D, n: 2}
	r.D = d
	if err := r.Done(tk, Outcome{Status: "confirmed"}); err != nil {
		t.Fatal(err)
	}
	if r.Owed() != 1 || r.going("music") != 0 {
		t.Fatalf("owed %d, going %d: want it owed and not told", r.Owed(), r.going("music"))
	}
	if _, o, err := r.Ask("owner", "music", "STOP", nil); !errors.Is(err, ErrDirectorBusy) || o.Status != "busy" {
		t.Fatalf("asked before she was told what happened: %+v %v", o, err)
	}
	if _, o, err := r.Ask("owner", "music", "STOP", nil); err != nil || o.Status != "admitted" {
		t.Fatalf("after: %+v %v", o, err)
	}
	if len(d.asked) != 2 || d.asked[0] != "noted(begin,music)" || !strings.HasPrefix(d.asked[1], "asked(end,music") {
		t.Fatalf("the order: %v", d.asked)
	}
	if r.Owed() != 0 || r.going("music") != 1 {
		t.Fatalf("owed %d, going %d: want it told once", r.Owed(), r.going("music"))
	}
}

// One that fails is an error, and does not keep the ones behind it from being told.
func TestAFailedOneDoesNotHoldUpWhatIsOwed(t *testing.T) {
	r := newRig(t)
	a, _, _ := r.Ask("owner", "music", "PLAY", nil)
	b, o, err := r.Ask("owner", "air", "ON", nil)
	if err != nil || o.Status != "admitted" {
		t.Fatalf("CONTROL: airing may begin: %+v %v", o, err)
	}
	d := &busyDirector{Director: r.D, n: 1, fail: "noted(begin,music)"}
	r.D = d
	if e1, e2 := r.Done(a, Outcome{Status: "confirmed"}), r.Done(b, Outcome{Status: "confirmed"}); e1 != nil || e2 != nil || r.Owed() != 2 {
		t.Fatalf("owed %d, %v %v: want both", r.Owed(), e1, e2)
	}
	if err := r.Flush(); !errors.Is(err, ErrDirectorFailed) {
		t.Errorf("the failed one: %v", err)
	}
	if r.Owed() != 0 || r.going(b.Class) != 1 || r.going("music") != 0 {
		t.Errorf("owed %d, %s %d, music %d", r.Owed(), b.Class, r.going(b.Class), r.going("music"))
	}
}
