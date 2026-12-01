package ontolink

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/metis-lang-dev/metis-agent/go/pkg/metishome"
	"github.com/metis-lang-dev/metis-agent/go/pkg/portlink"
)

// gateRig: the gate on the real director, asked as the service would ask it.
func gateRig(t *testing.T) (*rig, *Gate, *[]string) {
	r := newRig(t)
	real := r.D
	g, err := NewGate(r.Link)
	if err != nil {
		t.Fatal(err)
	}
	asked := &[]string{}
	g.Attach(func(owns, keep func(string) bool, atoms ...string) ([]string, error) {
		for _, a := range atoms {
			if !owns(a) {
				t.Errorf("%s was put in and is not the ontology's", a)
			}
		}
		for _, p := range routing {
			if owns(p+"(lights)") || owns(p) {
				t.Errorf("the gate owns %s, which is routing", p)
			}
		}
		if !owns("going(music)") || !keep("going(music)") || keep("asked(begin,music)") {
			t.Error("owns and keep: want going(..) kept and nothing else")
		}
		*asked = append(*asked, strings.Join(atoms, " "))
		return real.Question(atoms...)
	})
	g.As = Everybody
	return r, g, asked
}

func req(id, role, domain, verb string, args map[string]any) metishome.Request {
	return metishome.Request{ID: id, Role: role, Domain: domain, Verb: verb, Args: args}
}

func TestTheGateAsksAsTheOwnerAndKeepsWhereItCameFrom(t *testing.T) {
	r, g, asked := gateRig(t)
	q := req("t1", "visitor", "music", "PLAY", map[string]any{"what": "jazz"})
	if v, err := g.Ask(q); err != nil || !v.OK {
		t.Fatalf("%+v %v", v, err)
	}
	if len(*asked) != 1 || !strings.Contains((*asked)[0], "asker(owner)") {
		t.Errorf("asked %q", *asked)
	}
	found := false
	for _, c := range r.Journal {
		found = found || strings.Contains(c.What, `came from "visitor", asked as "owner"`)
	}
	if !found {
		t.Error("where it came from is not journaled")
	}
	g.As = nil // CONTROL: without it, somebody unknown is nobody
	n := len(*asked)
	if v, err := g.Ask(req("t2", "", "music", "PLAY", nil)); err != nil || v.OK || !v.Until.IsZero() || len(*asked) != n {
		t.Errorf("nobody: %+v %v", v, err)
	}
}

func TestWhatHasNoBridgeIsNotPassed(t *testing.T) {
	_, g, asked := gateRig(t)
	if v, err := g.Ask(req("t1", "owner", "situations", "X", nil)); err != nil || v.OK || v.Text == "" || len(*asked) != 0 {
		t.Errorf("%+v %v, asked %q", v, err, *asked)
	}
}

func TestABusyOrFailedDirectorIsNotAnAnswer(t *testing.T) {
	r, g, _ := gateRig(t)
	for _, c := range []struct{ fail, want, not error }{
		{metishome.ErrDirectorBusy, metishome.ErrDirectorBusy, ErrDirectorFailed},
		{metishome.ErrDirectorFailed, ErrDirectorFailed, metishome.ErrDirectorBusy},
	} {
		g.Attach(func(_, _ func(string) bool, _ ...string) ([]string, error) { return nil, c.fail })
		if v, err := g.Ask(req("t1", "owner", "music", "PLAY", nil)); v.OK || !errors.Is(err, c.want) || errors.Is(err, c.not) {
			t.Errorf("%v: %+v %v", c.fail, v, err)
		}
	}
	if r.going("music") != 0 {
		t.Error("something was noted")
	}
}

// The rules' done is only "sent" for a device: noted when a reading shows it, once. Where the bridge says so, done is done.
func TestDoneIsOnlySentUntilAReadingShowsIt(t *testing.T) {
	r, g, _ := gateRig(t)
	q := req("t1", "owner", "air", "ON", map[string]any{"device": "u1"})
	v, err := g.Ask(q)
	r.control("airing may begin", err == nil && v.OK)
	q.Args["device"] = "the other one" // the words say nothing of which unit it was
	q.Rule = "air_on[U=u1]"
	if err := g.Done(q, v, metishome.Outcome{Status: "done"}); err != nil || r.going("airing") != 0 {
		t.Fatalf("after done: %v, going %d", err, r.going("airing"))
	}
	at := func(dev string) func(Ticket, string, time.Time) bool {
		return func(tk Ticket, rule string, sent time.Time) bool {
			unit, ok := Bound(rule, "U")
			return tk.Class == "airing" && ok && unit == dev && !sent.IsZero()
		}
	}
	if n, err := g.Shown(at("u2")); n != 0 || err != nil || r.going("airing") != 0 {
		t.Errorf("another unit's reading: %d %v, going %d", n, err, r.going("airing"))
	}
	if n, err := g.Shown(at("u1")); n != 1 || err != nil || r.going("airing") != 1 {
		t.Errorf("its reading: %d %v, going %d", n, err, r.going("airing"))
	}
	if n, _ := g.Shown(at("u1")); n != 0 || r.going("airing") != 1 {
		t.Errorf("its reading again: %d, going %d", n, r.going("airing"))
	}
	r.Plugins["music"].Bridge.Noted = map[string][]string{"PLAY": {"begin", "music"}}
	q = req("t2", "owner", "music", "PLAY", nil)
	v, _ = g.Ask(q)
	if err := g.Done(q, v, metishome.Outcome{Status: "done"}); err != nil || r.going("music") != 1 {
		t.Errorf("a verb whose done is noted: %v, going %d", err, r.going("music"))
	}
}

func TestWhatIsNotDoneOrNeverShownIsNotNoted(t *testing.T) {
	r, g, _ := gateRig(t)
	now := time.Unix(1000, 0)
	r.Now = func() time.Time { return now }
	for i, status := range []string{"refused", "failed", "expired", "error", "cancelled"} {
		q := req("t", "owner", "air", "ON", map[string]any{"device": "u1"})
		v, err := g.Ask(q)
		if err != nil || !v.OK {
			t.Fatalf("CONTROL %d: %+v %v", i, v, err)
		}
		if err := g.Done(q, v, metishome.Outcome{Status: status}); err != nil || len(g.sent) != 0 {
			t.Errorf("%s: %v, %d sent", status, err, len(g.sent))
		}
	}
	q := req("t", "owner", "air", "ON", map[string]any{"device": "u1"})
	v, _ := g.Ask(q)
	g.Done(q, v, metishome.Outcome{Status: "done"})
	g.Beat()
	r.control("it is sent and open", len(g.sent) == 1 && len(r.tickets) == 1)
	now = now.Add(metishome.GateWait)
	if err := g.Beat(); err != nil || len(g.sent) != 0 || len(r.tickets) != 0 {
		t.Errorf("after GateWait: %v, %d sent, %d tickets", err, len(g.sent), len(r.tickets))
	}
	if n, _ := g.Shown(func(Ticket, string, time.Time) bool { return true }); n != 0 || r.going("airing") != 0 {
		t.Errorf("a reading too late: %d, going %d", n, r.going("airing"))
	}
}

func TestTheGatesDoubtIsReleasedByAPersonsYes(t *testing.T) {
	r, g, _ := gateRig(t)
	now := time.Unix(1000, 0)
	r.Now = func() time.Time { return now }
	r.Plugins["laundry"] = &Plugin{Bridge: &Bridge{Plugin: "laundry", Domain: "laundry",
		Offers: map[string]Offer{"WASH": {Deed: "begin", Class: "washing"}}, Noted: map[string][]string{"WASH": {"begin", "washing"}}}}
	r.readings = []string{"part(night)"}
	q := req("t1", "owner", "laundry", "WASH", nil)
	v, err := g.Ask(q)
	if err != nil || v.OK || !v.Until.Equal(now.Add(2*time.Minute)) || !strings.Contains(v.Text, "because(washing,noise,high)") {
		t.Fatalf("at night: %+v %v", v, err)
	}
	if w, err := g.Confirm(q, v, "service"); err != nil || w.OK {
		t.Errorf("not a person: %+v %v", w, err)
	}
	w, err := g.Confirm(q, v, "owner")
	if err != nil || !w.OK {
		t.Fatalf("the owner: %+v %v", w, err)
	}
	if again, _ := g.Confirm(q, v, "owner"); again.OK {
		t.Error("a second yes")
	}
	if err := g.Done(q, w, metishome.Outcome{Status: "done"}); err != nil || r.going("washing") != 1 {
		t.Errorf("done: %v, going %d", err, r.going("washing"))
	}
	late, _ := g.Ask(q)
	r.control("doubted again", !late.Until.IsZero())
	now = now.Add(3 * time.Minute)
	if x, _ := g.Confirm(q, late, "owner"); x.OK || !strings.Contains(x.Text, "too late") {
		t.Errorf("after three minutes: %+v", x)
	}
}

// Several verbs for one deed: the frame says which is meant, and nothing is guessed.
func TestWhereTellsVerbsOfOneDeedApart(t *testing.T) {
	r := newRig(t)
	b := &Bridge{Plugin: "timers", Offers: map[string]Offer{
		"ALARM":  {Deed: "begin", Class: "timer", Where: map[string]string{"at": "*"}},
		"REPEAT": {Deed: "begin", Class: "timer", Where: map[string]string{"at": "*", "every": "day"}},
		"SET":    {Deed: "begin", Class: "timer", Where: map[string]string{"minutes": "*"}},
	}}
	for _, c := range []struct {
		f         Frame
		verb, why string
	}{
		{Frame{"minutes": "20"}, "SET", ""},
		{Frame{"at": "07:00"}, "ALARM", ""},
		{Frame{"at": "07:00", "every": "day"}, "REPEAT", ""},
		{Frame{"at": "07:00", "every": "week"}, "ALARM", ""},
		{Frame{"at": "07:00", "minutes": "20"}, "", "ambiguous"},
		{Frame{}, "", "ambiguous"},
	} {
		if v, why := verbFor(b, r.T, "begin", "timer", c.f); v != c.verb || why != c.why {
			t.Errorf("%v: %q %q, want %q %q", c.f, v, why, c.verb, c.why)
		}
	}
	r.Plugins = map[string]*Plugin{"timers": {Bridge: b}}
	if _, verb, why := r.offering("begin", "timer", Frame{"minutes": "20"}); verb != "SET" || why != "" {
		t.Errorf("her own proposal: %q %q", verb, why)
	}
	if _, verb, why := r.offering("begin", "timer", Frame{}); verb != "" || why != "ambiguous" {
		t.Errorf("her own proposal that says nothing: %q %q", verb, why)
	}
	twice := func(b *Bridge) bool {
		return strings.Contains(strings.Join(b.check(r.T, "", nil, nil), ";"), "offered twice")
	}
	if twice(b) {
		t.Error("three verbs told apart are refused")
	}
	b.Offers["ALARM"] = Offer{Deed: "begin", Class: "timer", Where: map[string]string{"minutes": "*"}}
	if !twice(b) {
		t.Error("two verbs with the same where are accepted")
	}
}

func TestAnOntologyWithRoutingInItIsRefused(t *testing.T) {
	r := newRig(t)
	r.T.Preds["attention"] = true
	if _, err := NewGate(r.Link); err == nil {
		t.Error("accepted")
	}
}

// A domain's own bridge takes the place of its entry in skills.yaml, with the same deeds; both at once is an error.
func TestADomainsOwnBridgeIsReadInPlaceOfItsEntry(t *testing.T) {
	r := newRig(t)
	devices, skills := filepath.Join(r.src, "devices"), filepath.Join(t.TempDir(), "skills.yaml")
	_, err := os.Stat(filepath.Join(devices, "lights", "bridge.yaml"))
	if err != nil {
		t.Skip("the checkout's lights have no bridge.yaml yet")
	}
	got, why, err := ReadSkills(r.T, filepath.Join(r.src, "ontology", "skills.yaml"), devices)
	if err != nil || len(why) > 0 {
		t.Fatalf("%v %v", why, err)
	}
	b := got["lights"]
	if b == nil || b.Offers["ON"].Deed != "begin" || b.Offers["OFF"].Deed != "end" || b.Offers["ON"].Class != "lighting" || len(b.Concepts) != 1 {
		t.Errorf("the lights: %+v", b)
	}
	if err := os.WriteFile(skills, []byte("lights:\n  ON: [begin, lighting]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ReadSkills(r.T, skills, devices); err == nil || !strings.Contains(err.Error(), "lights has a bridge.yaml") {
		t.Errorf("told twice: %v", err)
	}
}

func TestWhatARuleBoundIsReadByItsVariable(t *testing.T) {
	for _, c := range []struct {
		rule, v, want string
		ok            bool
	}{
		{"light_on[L=l1]", "L", "l1", true},
		{"vacant_off[R=r2,L=l1]", "L", "l1", true},
		{"vacant_off[R=r2,L=l1]", "R", "r2", true},
		{"x[LL=l9,L=l1]", "L", "l1", true},
		{"light_on[L=l1]", "U", "", false},
		{"on_unknown", "L", "", false},
		{"light_on[L=l1", "L", "", false},
		{"", "L", "", false},
	} {
		if got, ok := Bound(c.rule, c.v); got != c.want || ok != c.ok {
			t.Errorf("%s %s: %q %v", c.rule, c.v, got, ok)
		}
	}
}

// The kitchen's wait says its minutes, so her own timer is a SET and not the first verb by name (ALARM).
func TestTheKitchensWaitIsACountdown(t *testing.T) {
	r := newRig(t)
	b := r.Plugins["timers"].Bridge
	if len(b.Offers["SET"].Where) == 0 {
		t.Skip("the checkout's timers have no where yet")
	}
	if p, verb, why := r.offering("begin", "timer", Frame{"minutes": "20", "for": "p1", "wait": "w1"}); p != "timers" || verb != "SET" || why != "" {
		t.Errorf("the wait's frame: %q %q %q", p, verb, why)
	}
	if _, o, err := r.Ask("owner", "kitchen", "COOK", nil); err != nil || o.Status != "admitted" {
		t.Fatalf("CONTROL: %+v %v", o, err)
	}
	r.person("owner", "kitchen", "COOK")
	r.step = "wait"
	r.person("owner", "kitchen", "NEXT")
	p := r.proposed("begin", "timer")
	if p == nil {
		t.Fatalf("no timer is proposed: %+v", r.carried)
	}
	if p.Ticket.Verb != "SET" || p.Frame["minutes"] == "" {
		t.Errorf("proposed %s with %v", p.Ticket.Verb, p.Frame)
	}
	for v, o := range b.Offers { // the control: with no where, nothing tells them apart, and none is guessed
		o.Where = nil
		b.Offers[v] = o
	}
	if _, verb, why := r.offering("begin", "timer", Frame{"minutes": "20"}); verb != "" || why != "ambiguous" {
		t.Errorf("CONTROL: with no where: %q %q", verb, why)
	}
}

// Her own proposal: the default when it says nothing more; never a verb that is not hers; never a guess.
func TestHerDefaultAndWhatIsNeverHers(t *testing.T) {
	r := newRig(t)
	no := false
	music := func(d bool) *Bridge {
		return &Bridge{Ontology: "nina_ontology 2", Offers: map[string]Offer{
			"AGAIN":     {Deed: "begin", Class: "music", Where: map[string]string{"repeat": "last"}},
			"PLAY":      {Deed: "begin", Class: "music", Where: map[string]string{"genre": "*"}},
			"SOMETHING": {Deed: "begin", Class: "music", Default: d},
		}}
	}
	ir := &Bridge{Ontology: "nina_ontology 2", Offers: map[string]Offer{"IR": {Deed: "begin", Class: "cooling", Hers: &no}}}
	one := &Bridge{Ontology: "nina_ontology 2", Offers: map[string]Offer{"ON": {Deed: "begin", Class: "lighting"}}}
	for _, c := range []struct {
		b           *Bridge
		deed, class string
		f           Frame
		verb, why   string
	}{
		{music(true), "begin", "music", Frame{}, "SOMETHING", ""},
		{music(true), "begin", "music", Frame{"genre": "jazz"}, "PLAY", ""},
		{music(false), "begin", "music", Frame{}, "", "ambiguous"}, // the control: with no default, nobody
		{one, "begin", "lighting", Frame{}, "ON", ""},
		{ir, "begin", "cooling", Frame{"device": "ir1", "key": "power"}, "", "no_plugin"},
	} {
		if v, why := verbFor(c.b, r.T, c.deed, c.class, c.f); v != c.verb || why != c.why {
			t.Errorf("%s %s %v: %q %q, want %q %q", c.deed, c.class, c.f, v, why, c.verb, c.why)
		}
	}
	bad := func(o Offer) string {
		return strings.Join((&Bridge{Offers: map[string]Offer{"X": o}}).check(r.T, "", nil, nil), ";")
	}
	if w := bad(Offer{Deed: "begin", Class: "music", Default: true, Where: map[string]string{"genre": "*"}}); !strings.Contains(w, "no where") {
		t.Errorf("a default with a where: %q", w)
	}
	if w := bad(Offer{Deed: "begin", Class: "music", Default: true, Hers: &no}); !strings.Contains(w, "not hers") {
		t.Errorf("a default that is not hers: %q", w)
	}
}

// It gets hot while something cooks: she would cool the room, and nothing here does. It is said, with its reason, and not kept silent.
func TestAProposalNobodyCanCarryOutIsSaid(t *testing.T) {
	r := newRig(t)
	edge := []string{"became(temperature,here,high)", "at(cooking,here)"}
	if _, err := r.Tell(Frame{}, edge...); err != nil {
		t.Fatal(err)
	}
	var cannot []Said
	for _, s := range r.said {
		if s.Kind == "cannot" {
			cannot = append(cannot, s)
		}
	}
	if len(cannot) != 1 || cannot[0].Deed != "begin" || cannot[0].Class != "cooling" || cannot[0].Why != "no_plugin" {
		t.Fatalf("said %+v", r.said)
	}
	if b := strings.Join(cannot[0].Because, " "); !strings.Contains(b, "because(cooking,temperature,high)") {
		t.Errorf("its reason: %q", b)
	}
	// the control: with a cooler in the home it is carried, and nothing is said
	r.said, r.carried = nil, nil
	r.Plugins["cooler"] = &Plugin{Bridge: &Bridge{Plugin: "cooler", Domain: "cooler", Offers: map[string]Offer{"COOL": {Deed: "begin", Class: "cooling"}}}}
	if _, err := r.Tell(Frame{}, edge...); err != nil {
		t.Fatal(err)
	}
	if r.proposed("begin", "cooling") == nil {
		t.Errorf("CONTROL: not carried: %+v", r.carried)
	}
	for _, s := range r.said {
		if s.Kind == "cannot" {
			t.Errorf("CONTROL: said %+v", s)
		}
	}
}

func TestAHomesGateIsMadeFromTheRunningDirectorsRules(t *testing.T) {
	r := newRig(t)
	var rules []string
	for _, e := range r.dir.P.Events {
		rules = append(rules, e.Name)
	}
	onto, devices := filepath.Join(r.src, "ontology"), filepath.Join(r.src, "devices")
	all := []string{"lights", "air", "media", "comfort", "scenes", "timers", "agenda", "music", "habits", "glow", "temperament", "escalate"}
	g, err := HomeGate(rules, onto, devices, all)
	if err != nil {
		t.Fatal(err)
	}
	if len(g.L.T.Mild) != len(r.T.Mild) || len(g.L.T.Lasting) != len(r.T.Lasting) || len(g.L.T.Mild) == 0 {
		t.Errorf("its tables: %d mild and %d lasting, the image's %d and %d", len(g.L.T.Mild), len(g.L.T.Lasting), len(r.T.Mild), len(r.T.Lasting))
	}
	for what, f := range map[string]func() (*Gate, error){
		"a domain with no bridge": func() (*Gate, error) { return HomeGate(rules, onto, devices, append(all, "doors")) },
		"no ontology's rules":     func() (*Gate, error) { return HomeGate([]string{"route[K=ask_lights]"}, onto, devices, all) },
		"no ontology's source":    func() (*Gate, error) { return HomeGate(rules, t.TempDir(), devices, all) },
	} {
		if g, err := f(); err == nil || g != nil {
			t.Errorf("%s: %v %v", what, g, err)
		}
	}
}

// With a host's log nothing is kept that grows.
func TestALinkWithALogKeepsNothingThatGrows(t *testing.T) {
	r := newRig(t)
	n := 0
	r.Link.Log = func(Crossing) { n++ }
	for i := 0; i < 200; i++ {
		if _, err := r.Tell(Frame{}, "short(food)"); err != nil {
			t.Fatal(err)
		}
		r.Context = append(r.Context, "x")
	}
	if n < 200 || len(r.Journal) != 0 || len(r.Notes) > 65 || len(r.Context) > 70 {
		t.Errorf("%d logged; kept: journal %d, notes %d, context %d", n, len(r.Journal), len(r.Notes), len(r.Context))
	}
}

// "Again" passes the gate as no deed, so that its rules can find the earlier request; that one is asked about as itself.
func TestAgainPassesAndWhatItFindsIsAskedAbout(t *testing.T) {
	r, g, asked := gateRig(t)
	for _, verb := range []string{"AGAIN", "USUAL"} {
		q := req("a-"+verb, "voice", "habits", verb, nil)
		v, err := g.Ask(q)
		if err != nil || !v.OK || len(*asked) != 0 {
			t.Fatalf("%s: %+v %v, asked %q", verb, v, err, *asked)
		}
		if err := g.Done(q, v, metishome.Outcome{Status: "done"}); err != nil {
			t.Errorf("%s done: %v", verb, err)
		}
	}
	if len(r.Notes) != 0 || len(g.sent) != 0 {
		t.Errorf("it was noted as a deed: %v, %d sent", r.Notes, len(g.sent))
	}
	if v, err := g.Ask(req("b", "replay", "music", "PLAY", nil)); err != nil || !v.OK || len(*asked) != 1 || !strings.Contains((*asked)[0], "asked(begin,music)") {
		t.Errorf("what it found: %+v %v, asked %q", v, err, *asked)
	}
	// nothing else passes this way
	if v, _ := g.Ask(req("c", "voice", "habits", "DANCE", nil)); v.OK {
		t.Error("an unknown verb of a replaying domain passed")
	}
	if _, o, _ := r.Ask("owner", "habits", "AGAIN", nil); o.Status != "declined" {
		t.Errorf("the link itself, asked: %+v", o)
	}
	g.As = nil
	if v, _ := g.Ask(req("d", "", "habits", "AGAIN", nil)); v.OK {
		t.Error("nobody's passed")
	}
}

// Her own lasting deed on one particular thing is carried out only when it is known which: never with an empty value,
// and never with the domain's default. It is tested by the link's own step (hers), so it holds whichever way the
// director's rules let such an idea through.
func TestHerLastingDeedNeedsToKnowWhichThing(t *testing.T) {
	r := newRig(t)
	entry := func(takes map[string]string) {
		for name, p := range r.Plugins {
			for v, o := range p.Bridge.Offers {
				if o.Deed == "remove" && o.Class == "entry" {
					o.Takes = takes
					p.Bridge.Offers[v] = o
					t.Logf("%s %s takes %v", name, v, takes)
				}
			}
		}
	}
	try := func(deed, class string, f Frame) (carried []Proposal, said []Said) {
		r.said, r.carried = nil, nil
		if err := r.hers(deed, class, f, "a test", nil); err != nil {
			t.Fatal(err)
		}
		return r.carried, r.said
	}
	no := func(what string, carried []Proposal, said []Said) {
		t.Helper()
		if len(carried) != 0 || len(said) != 1 || said[0].Kind != "cannot" || said[0].Why != "no what" {
			t.Errorf("%s: carried %+v, said %+v", what, carried, said)
		}
	}
	if !r.T.which("remove", "entry") || !r.T.which("open", "lock") || r.T.which("begin", "cooking") || r.T.which("add", "entry") {
		t.Fatal("which deeds need a thing")
	}
	entry(nil) // the verb has no place to be told which
	c, s := try("remove", "entry", Frame{"what": "milk"})
	no("no takes", c, s)
	entry(map[string]string{"summary": "what"})
	for _, f := range []Frame{nil, {}, {"what": ""}, {"what": "  "}, {"summary": "milk"}} { // a slot of that name is no answer
		c, s = try("remove", "entry", f)
		no("not said which", c, s)
	}
	c, s = try("remove", "entry", Frame{"what": "milk"})
	if len(c) != 1 || len(s) != 0 || c[0].Frame["summary"] != "milk" {
		t.Errorf("CONTROL: said which: carried %+v, said %+v", c, s)
	}
	r.Plugins["doors"] = &Plugin{Bridge: &Bridge{Plugin: "doors", Domain: "doors", Offers: map[string]Offer{"UNLOCK": {Deed: "open", Class: "lock"}}}}
	c, s = try("open", "lock", Frame{"what": "front"})
	no("a lock, and no place to say which", c, s)
	// CONTROL: what is easily taken back needs none of it
	if c, _ = try("begin", "music", nil); len(c) != 1 {
		t.Errorf("music: carried %+v", c)
	}
}

func TestWhatTakesMayName(t *testing.T) {
	r := newRig(t)
	why := func(takes map[string]string) string {
		b := &Bridge{Offers: map[string]Offer{"REMOVE": {Deed: "remove", Class: "entry", Takes: takes}}}
		return strings.Join(b.check(r.T, "", nil, map[string]bool{"summary": true}), "; ")
	}
	if w := why(map[string]string{"summary": "what"}); strings.Contains(w, "takes") {
		t.Errorf("CONTROL: %q", w)
	}
	if w := why(map[string]string{"summary": "item"}); !strings.Contains(w, "no shared name") {
		t.Errorf("a name of its own: %q", w)
	}
	if w := why(map[string]string{"title": "what"}); !strings.Contains(w, "not one of the domain's slots") {
		t.Errorf("a slot it has not: %q", w)
	}
}

// Her own lasting idea needs no yes (the user, 2026-12-01). Where something speaks against it now, she only suggests it.
func TestHerLastingIdeaIsDoneUnlessSomethingSpeaksAgainstIt(t *testing.T) {
	r := newRig(t)
	r.Plugins["washer"] = &Plugin{Bridge: &Bridge{Plugin: "washer", Domain: "washer", Offers: map[string]Offer{"WASH": {Deed: "begin", Class: "washing"}}}}
	for _, c := range []struct {
		part    string
		carried int
		said    string
	}{{"part(day)", 1, ""}, {"part(night)", 0, "suggest"}} {
		r.readings, r.carried, r.said = []string{c.part}, nil, nil
		if _, err := r.Tell(nil, "idea(begin,washing)"); err != nil {
			t.Fatal(err)
		}
		kinds := []string{}
		for _, s := range r.said {
			kinds = append(kinds, s.Kind)
		}
		if len(r.carried) != c.carried || strings.Join(kinds, " ") != c.said {
			t.Errorf("%s: carried %+v, said %+v", c.part, r.carried, r.said)
		}
		if c.said != "" && len(r.said) == 1 && !strings.Contains(strings.Join(r.said[0].Because, " "), "washing") {
			t.Errorf("%s: no reason said: %+v", c.part, r.said[0])
		}
	}
}

// brokenAfter answers, and then says that its beat failed.
type brokenAfter struct{ Director }

func (d brokenAfter) Question(atoms ...string) ([]string, error) {
	out, err := d.Director.Question(atoms...)
	if err == nil {
		err = errors.New("the beat did not finish")
	}
	return out, err
}

// A propose is acted on only after a beat that ended well: not one that came with an error.
func TestAProposalOfAFailedBeatIsNotCarriedOut(t *testing.T) {
	for _, fails := range []bool{false, true} {
		r := newRig(t)
		r.Plugins["washer"] = &Plugin{Bridge: &Bridge{Plugin: "washer", Domain: "washer", Offers: map[string]Offer{"WASH": {Deed: "begin", Class: "washing"}}}}
		r.readings = []string{"part(day)"}
		if fails {
			r.D = brokenAfter{r.D}
		}
		_, err := r.Tell(nil, "idea(begin,washing)")
		if (err != nil) != fails || (len(r.carried) == 1) == fails || len(r.said) != 0 {
			t.Errorf("the beat fails %v: %v, carried %+v, said %+v", fails, err, r.carried, r.said)
		}
	}
}

// Her idea to remove something, from the director to the domain's own bridge: only when it is known what.
func TestHerRemovalIsOfWhatIsNamed(t *testing.T) {
	r := newRig(t)
	if _, err := r.Tell(nil, "idea(remove,entry)"); err != nil || len(r.carried) != 0 || len(r.said) != 1 || r.said[0].Why != "no what" {
		t.Errorf("nothing named: %v, carried %+v, said %+v", err, r.carried, r.said)
	}
	r.said = nil
	if _, err := r.Tell(Frame{"what": "milk"}, "idea(remove,entry)"); err != nil || len(r.said) != 0 || len(r.carried) != 1 || r.carried[0].Frame["summary"] != "milk" {
		t.Errorf("milk: %v, carried %+v, said %+v", err, r.carried, r.said)
	}
}

// Humidity is the home's domain's: whatever goes on, she concludes nothing, says nothing, and does not ask the model.
func TestHumidityIsLeftToTheHomesDomain(t *testing.T) {
	r := newRig(t)
	r.readings = []string{"at(cooking,here)", "at(rain,outside)", "level_is(humidity,outside,high)"}
	for _, level := range []string{"high", "low"} {
		if _, err := r.Tell(Frame{"room": "kitchen"}, "became(humidity,here,"+level+")"); err != nil {
			t.Fatal(err)
		}
	}
	if len(r.carried)+len(r.said)+len(r.Notes) != 0 {
		t.Errorf("humidity: carried %+v, said %+v, notes %+v", r.carried, r.said, r.Notes)
	}
	r.readings = []string{"at(cooking,here)"}
	if r.Tell(nil, "became(freshness,here,low)"); r.proposed("begin", "airing") == nil {
		t.Errorf("CONTROL: stale air: carried %+v", r.carried)
	}
}

// A guest may change the mood, and not the home's mode.
func TestAGuestTunesTheMoodAndDoesNotSetTheMode(t *testing.T) {
	r := newRig(t)
	for _, c := range []struct{ role, verb, status, reason string }{
		{"guest", "MOOD", "admitted", ""}, {"guest", "NIGHT", "declined", "not_allowed"}, {"service", "MOOD", "declined", "not_allowed"}, {"owner", "NIGHT", "admitted", ""}} {
		if _, o, err := r.Ask(c.role, "scenes", c.verb, Frame{"mood": "calm"}); err != nil || o.Status != c.status || o.Reason != c.reason {
			t.Errorf("%+v: %+v %v", c, o, err)
		}
	}
}

// kitchenPackage: the kitchen's own image, as an install would have it, in a folder the test may change.
func kitchenPackage(t *testing.T) Package {
	t.Helper()
	src, _, members := images(t)
	d := t.TempDir()
	for from, to := range map[string]string{filepath.Dir(members): "image", filepath.Join(src, "plugins", "kitchen"): "dir"} {
		if err := os.CopyFS(filepath.Join(d, to), os.DirFS(from)); err != nil {
			t.Fatal(err)
		}
	}
	k := Package{Name: "kitchen", Dir: filepath.Join(d, "dir"), Image: filepath.Join(d, "image")}
	os.Remove(filepath.Join(k.Image, "image.lock")) // not shipped
	bridge := filepath.Join(k.Dir, "bridge.yaml")
	if b, err := os.ReadFile(bridge); err != nil {
		t.Fatal(err)
	} else if !strings.Contains(string(b), "\nreadings:") { // a checkout from before the kitchen declared them
		if err := os.WriteFile(bridge, append(b, kitchenReadings...), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var err error
	if k.SHA256, err = Digest(k); err != nil {
		t.Fatal(err)
	}
	return k
}

func TestAPluginsOwnImageIsLoadedBesideHers(t *testing.T) {
	r, _, asked := gateRig(t)
	delete(r.Plugins, "kitchen") // not here yet
	p, err := Load(r.T, kitchenPackage(t), "nina_ontology 2")
	if err != nil {
		t.Fatal(err)
	}
	defer p.M.Close()
	p.Readings = func(verb string, _ Frame) []string { return []string{"step_is(work)", "laid_out", "supplies"} }
	if err := r.Add("kitchen", p); err != nil {
		t.Fatal(err)
	}
	if err := r.Add("music", p); err == nil || r.Plugins["music"] == p {
		t.Errorf("it took her music's place: %v", err)
	}
	if o, err := r.Person("guest", "kitchen", "COOK", Frame{"recipe": "soup"}); err != nil || o.Status != "confirmed" || r.going("cooking") != 1 {
		t.Errorf("cook: %+v %v, going %d", o, err, r.going("cooking"))
	}
	if len(*asked) == 0 || !strings.Contains(strings.Join(*asked, " "), "asked(begin,cooking) asker(guest)") {
		t.Errorf("her director was not asked: %q", *asked)
	}
	if o, err := r.Person("service", "kitchen", "STOP", nil); err != nil || o.Status != "declined" || r.going("cooking") != 1 {
		t.Errorf("CONTROL: a service may not end it: %+v %v, going %d", o, err, r.going("cooking"))
	}
}

func TestAPluginsPackageIsRefusedWithItsReason(t *testing.T) {
	r := newRig(t)
	edit := func(f, a, b string) {
		t.Helper()
		x, err := os.ReadFile(f)
		if err != nil || !strings.Contains(string(x), a) {
			t.Fatalf("%s has no %q: %v", f, a, err)
		}
		os.WriteFile(f, []byte(strings.Replace(string(x), a, b, 1)), 0o644)
	}
	if p, err := Load(r.T, kitchenPackage(t), "nina_ontology 2"); err != nil {
		t.Fatal("CONTROL: ", err)
	} else {
		p.M.Close()
	}
	for what, c := range map[string]struct {
		edit func(k *Package)
		says string
	}{
		"no checksum":                   {func(k *Package) { k.SHA256 = "" }, "not the certified"},
		"changed rules":                 {func(k *Package) { edit(filepath.Join(k.Image, "members", "kitchen", "ground.wire"), "E ", "E  ") }, "not the certified"},
		"a changed sidecar":             {func(k *Package) { edit(filepath.Join(k.Image, "members", "kitchen", "sidecar.json"), "{", "{ ") }, "not the certified"},
		"a changed bridge, still valid": {func(k *Package) { edit(filepath.Join(k.Dir, "bridge.yaml"), "cmd: pause", "cmd: stop") }, "not the certified"},
		"changed intents":               {func(k *Package) { edit(filepath.Join(k.Dir, "intent.yaml"), "start cooking", "stop cooking") }, "not the certified"},
		"changed tools":                 {func(k *Package) { edit(filepath.Join(k.Image, "tools.json"), "{", "{ ") }, "not the certified"},
		"a changed manifest":            {func(k *Package) { edit(filepath.Join(k.Image, "image.json"), "{", "{ ") }, "not the certified"},
		"no tools":                      {func(k *Package) { os.Remove(filepath.Join(k.Image, "tools.json")) }, "its files"},
		"a path for a name":             {func(k *Package) { k.Name = "../kitchen" }, "not a domain's name"},
		"no rules":                      {func(k *Package) { os.Remove(filepath.Join(k.Image, "members", "kitchen", "ground.wire")) }, "its files"},
		"another ontology":              {func(k *Package) { edit(filepath.Join(k.Dir, "bridge.yaml"), "nina_ontology 2", "nina_ontology 1") }, "it speaks"},
		"a class of its own":            {func(k *Package) { edit(filepath.Join(k.Dir, "bridge.yaml"), "class: cooking", "class: baking") }, "not one of her classes"},
		"a command it has not":          {func(k *Package) { edit(filepath.Join(k.Dir, "bridge.yaml"), "cmd: start", "cmd: ignite") }, "no command"},
		"an own command it lacks":       {func(k *Package) { edit(filepath.Join(k.Dir, "bridge.yaml"), "cmd: next", "cmd: skip") }, "no command"},
		"another domain's bridge":       {func(k *Package) { edit(filepath.Join(k.Dir, "bridge.yaml"), "domain: kitchen", "domain: music") }, "it is"},
	} {
		k := kitchenPackage(t)
		c.edit(&k)
		if c.says != "not the certified" && k.SHA256 != "" { // refused though certified as it is: for what it says
			if d, err := Digest(k); err == nil {
				k.SHA256 = d
			}
		}
		if p, err := Load(r.T, k, "nina_ontology 2"); err == nil || p != nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v", what, err)
		}
	}
}

// A skill of a domain the composition has not is passed over, and one it has still needs its bridge.
func TestSkillsOfDomainsSheHasNotArePassedOver(t *testing.T) {
	r := newRig(t)
	devices := filepath.Join(t.TempDir(), "devices")
	if err := os.CopyFS(filepath.Join(devices, "timers"), os.DirFS(filepath.Join(r.src, "devices", "timers"))); err != nil {
		t.Fatal(err)
	}
	b, why, err := ReadSkills(r.T, filepath.Join(r.src, "ontology", "skills.yaml"), devices)
	if err != nil || len(why) > 0 || len(b) != 1 || b["timers"] == nil {
		t.Errorf("%v %v %v", b, why, err)
	}
	var rules []string
	for _, e := range r.dir.P.Events {
		rules = append(rules, e.Name)
	}
	if _, err := HomeGate(rules, filepath.Join(r.src, "ontology"), devices, []string{"timers"}); err != nil {
		t.Errorf("CONTROL: %v", err)
	}
	if _, err := HomeGate(rules, filepath.Join(r.src, "ontology"), devices, []string{"timers", "habits"}); err == nil || !strings.Contains(err.Error(), "habits") {
		t.Errorf("a domain she has, with no bridge: %v", err)
	}
}

// A file the checksum does not read is not read by the runtime either, and nothing of the copy is left behind.
func TestOnlyWhatWasCheckedIsLoaded(t *testing.T) {
	r := newRig(t)
	t.Setenv("TMPDIR", t.TempDir())
	k := kitchenPackage(t)
	bad := filepath.Join(k.Image, "members", "kitchen", "tools.json") // the runtime takes this one first
	if err := os.WriteFile(bad, []byte("not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if m, err := portlink.Open("kitchen", filepath.Dir(bad)); err == nil {
		m.Close()
		t.Fatal("CONTROL: the runtime did not read the member's own tools.json")
	}
	p, err := Load(r.T, k, "nina_ontology 2")
	if err != nil {
		t.Fatal("an unchecked file was loaded: ", err)
	}
	defer p.M.Close()
	if _, _, err := p.M.Beat(); err != nil {
		t.Errorf("its rules do not run once the copy is gone: %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(os.Getenv("TMPDIR"), "nina-plugin-*")); len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
}

// NEXT asks the director nothing: as the link's first request it found no map to count its beat in, and panicked
// (claudia's review, 2026-12-01).
func TestAPluginsOwnVerbCanComeFirst(t *testing.T) {
	r := newRig(t)
	r.Beats = nil
	o, err := r.Person("owner", "kitchen", "NEXT", nil)
	if err != nil {
		t.Fatal(err)
	}
	if o.Status == "" || r.Beats["kitchen"] != 1 || r.Beats["director"] != 0 {
		t.Errorf("%+v, beats %v", o, r.Beats)
	}
}

// Begins that fail in any order leave the last procedure still open as the plugin's, and bring back none that did not
// begin (claudia's review: the second one open, the first failed, and none was).
func TestBeginsThatFailInAnyOrder(t *testing.T) {
	for _, c := range []struct {
		what  string
		first bool  // one is open and confirmed before them
		fails []int // which of the two begins fail, in this order
		want  int   // whose procedure is the plugin's then: -1 none, 0 the first one, 1 and 2 the begins
	}{
		{"the first", false, []int{1}, 2},
		{"the second", false, []int{2}, 1},
		{"the first, then the second", false, []int{1, 2}, -1},
		{"the second, then the first", false, []int{2, 1}, -1},
		{"over one open: the first", true, []int{1}, 2},
		{"over one open: the second", true, []int{2}, 1},
		{"over one open: the first, then the second", true, []int{1, 2}, 0},
		{"over one open: the second, then the first", true, []int{2, 1}, 0},
	} {
		t.Run(c.what, func(t *testing.T) {
			r := newRig(t)
			ask := func() (Ticket, string) {
				t.Helper()
				k, o, err := r.Ask("owner", "kitchen", "COOK", Frame{"recipe": "soup"})
				if err != nil || o.Status != "admitted" || r.tickets[k.ID] == nil || r.tickets[k.ID].began == "" {
					t.Fatalf("begin: %+v %v", o, err)
				}
				return k, r.tickets[k.ID].began
			}
			var k [3]Ticket
			var p [3]string
			if c.first {
				k[0], p[0] = ask()
				if err := r.Done(k[0], Outcome{Status: "confirmed"}); err != nil {
					t.Fatal(err)
				}
			}
			k[1], p[1] = ask()
			k[2], p[2] = ask()
			failed := map[string]bool{}
			for _, i := range c.fails {
				if err := r.Done(k[i], Outcome{Status: "failed"}); err != nil {
					t.Fatal(err)
				}
				failed[p[i]] = true
			}
			want := ""
			if c.want >= 0 {
				want = p[c.want]
			}
			if got := r.current["kitchen"]; got != want {
				t.Errorf("the plugin's procedure is %q, want %q (they were %q)", got, want, p)
			}
			for id := range r.procs {
				if failed[id] {
					t.Errorf("%s is open, and it did not begin", id)
				}
			}
		})
	}
}

// The home's gate off, a plugin installed: the plugin's requests are asked of the director, the home's never are.
func TestOnlyPluginsAreAsked(t *testing.T) {
	r := newRig(t)
	var rules []string
	for _, e := range r.dir.P.Events {
		rules = append(rules, e.Name)
	}
	g, err := PluginsOnly(rules, filepath.Join(r.src, "ontology"), []string{"music", "home_music", "kitchen_lights"})
	if err != nil {
		t.Fatal(err)
	}
	asked, fails := 0, error(nil)
	g.Attach(func(owns, keep func(string) bool, atoms ...string) ([]string, error) {
		asked++
		if fails != nil {
			return nil, fails
		}
		return r.D.Question(atoms...)
	})
	p, err := Load(g.L.T, kitchenPackage(t), "nina_ontology 2")
	if err != nil {
		t.Fatal(err)
	}
	defer p.M.Close()
	p.Readings = func(string, Frame) []string { return []string{"step_is(work)", "laid_out", "supplies"} }
	for _, name := range []string{"music", "home_music", "kitchen_lights"} {
		if err := g.L.Add(name, p); err == nil {
			t.Errorf("a plugin took the home's name %q", name)
		}
	}
	if err := g.L.Add("kitchen", p); err != nil || len(g.L.Plugins) != 1 {
		t.Fatalf("%v, and the link has %d (the home's skills are not its own)", err, len(g.L.Plugins))
	}
	home := func(what string) {
		t.Helper()
		before, owed := asked, g.L.Owed()
		for _, q := range []metishome.Request{{ID: "1", Domain: "music", Verb: "PLAY", Role: "voice"}, {ID: "2", Domain: "kitchen", Verb: "COOK"}, {}} {
			v, err := g.Ask(q)
			if err != nil || !v.OK {
				t.Errorf("%s: the home's %s %s did not pass: %+v %v", what, q.Domain, q.Verb, v, err)
			}
			for _, st := range []string{"done", "failed"} {
				if err := g.Done(q, v, metishome.Outcome{Status: st}); err != nil {
					t.Errorf("%s: %v", what, err)
				}
			}
		}
		if asked != before || g.L.Owed() != owed {
			t.Errorf("%s: the home's requests were asked or told (%d questions, %d owed)", what, asked-before, g.L.Owed()-owed)
		}
	}
	home("the director well")
	if o, err := g.L.Person("guest", "kitchen", "COOK", Frame{"recipe": "soup"}); err != nil || o.Status != "confirmed" || asked == 0 {
		t.Errorf("CONTROL: the plugin's own request was not asked and done: %+v %v, %d questions", o, err, asked)
	}
	if o, err := g.L.Person("service", "kitchen", "STOP", nil); err != nil || o.Status != "declined" {
		t.Errorf("CONTROL: the director declines none of the plugin's: %+v %v", o, err)
	}
	if err := g.Beat(); err != nil {
		t.Errorf("the beat: %v", err)
	}
	fails = metishome.ErrDirectorFailed
	home("the director failed")
	if o, _ := g.L.Person("owner", "kitchen", "PAUSE", nil); o.Status != "failed" {
		t.Errorf("CONTROL: with the director failed, the plugin's request went on: %+v", o)
	}
	fails = metishome.ErrDirectorBusy
	home("the director busy")
}

// What an ontology without its tables gives is an error for the caller to go on without plugins, never a panic.
func TestPluginsOnlyNeedsItsOntology(t *testing.T) {
	if g, err := PluginsOnly(nil, t.TempDir(), nil); err == nil || g != nil {
		t.Errorf("%v %v", g, err)
	}
}
