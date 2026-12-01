package portlink

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"testing"
)

// The kitchen prototype (nina-live design/ontology/llp/kitchen) on real runtimes: the persona's image (its director,
// timers and lists, each on its own handle) and the kitchen plugin's image, built apart by metisc, linked here.
// PORTLINK_PROTO names the prototype's folder, METISC the compiler; skipped without them.
func images(t *testing.T) (persona, kitchen string, src string) {
	src, metisc := os.Getenv("PORTLINK_PROTO"), os.Getenv("METISC")
	if src == "" || metisc == "" {
		t.Skip("PORTLINK_PROTO (nina-live design/ontology/llp/kitchen) and METISC are not set")
	}
	tmp := t.TempDir()
	if out, err := exec.Command("cp", "-r", src, filepath.Join(tmp, "k")).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	src = filepath.Join(tmp, "k")
	build := func(dir string, args ...string) string {
		c := exec.Command(metisc, args...)
		c.Dir = dir
		out, _ := c.CombinedOutput()
		m := regexp.MustCompile(`(?m)^wrote (\S+)`).FindSubmatch(out)
		if m == nil {
			t.Fatalf("%s %v: no image:\n%s", dir, args, out)
		}
		var members string // the image's members folder, wherever the build put the image
		filepath.Walk(dir, func(p string, fi os.FileInfo, err error) error {
			if err == nil && fi.IsDir() && fi.Name() == "members" && filepath.Base(filepath.Dir(p)) == string(m[1]) {
				members = p
			}
			return nil
		})
		if members == "" {
			t.Fatalf("%s: no members folder of %s", dir, m[1])
		}
		return members
	}
	persona = build(filepath.Join(src, "persona"), "build", ".")
	kitchen = build(filepath.Join(src, "plugins", "kitchen", "domains"), "--link", "kitchen")
	return persona, kitchen, src
}

type cook struct {
	recipe string
	at     int
}

var recipes = map[string][]string{"pancakes": {"work", "wait", "work", "serve"}}

func newLink(t *testing.T, install bool) (*Link, *cook) {
	persona, kitchen, src := images(t)
	open := func(name, dir string) *Member {
		m, err := Open(name, filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(m.Close)
		return m
	}
	v, err := ReadVocab(filepath.Join(src, "persona"))
	if err != nil {
		t.Fatal(err)
	}
	l := &Link{V: v, Director: open("director", persona), Timers: open("timers", persona), Lists: open("lists", persona), Plugins: map[string]*Plugin{}}
	c := &cook{at: -1}
	if install {
		b, why, err := ReadBridge(v, filepath.Join(src, "plugins", "kitchen", "domains", "kitchen"))
		if err != nil || len(why) > 0 {
			t.Fatalf("the kitchen's bridge: %v %v", err, why)
		}
		l.Plugins["kitchen"] = &Plugin{Bridge: b, M: open("kitchen", kitchen),
			Readings: func(verb string, f Frame) []string { // the kitchen's host: the recipe is its payload
				if verb == "COOK" {
					c.recipe, c.at = f["recipe"], -1
				}
				steps, ok := recipes[c.recipe]
				out := []string{"unknown"}
				if ok {
					out = []string{"known"}
				}
				if ok && c.at >= 0 && c.at < len(steps) {
					out = append(out, "step_is("+steps[c.at]+")")
				}
				return out
			},
			Advanced: func() { c.at++ },
			Report: func(when string) Frame { // the kitchen's host: how long this step rests
				if when == "wait_begun" {
					return Frame{"minutes": "20"}
				}
				return nil
			}}
	}
	return l, c
}

func phase(t *testing.T, l *Link) string {
	st, err := l.Plugins["kitchen"].M.Counts()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"idle", "gathering", "cooking", "holding"} {
		if st[p] > 0 {
			return p
		}
	}
	return "?"
}

func must(t *testing.T, o Outcome, err error, status, reason string) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	if o.Status != status || o.Reason != reason {
		t.Fatalf("got %+v, want %s %s", o, status, reason)
	}
}

// One evening, with the bridge's own asks (no model).
func TestAnEveningAcrossTwoImages(t *testing.T) { evening(t, false) }

// The same, with the reports left for the model's next slot (a scripted proposer stands in for the model).
func TestTheModelProposesTheDirectorDecides(t *testing.T) { evening(t, true) }

func evening(t *testing.T, model bool) {
	l, _ := newLink(t, true)
	if model {
		l.Propose = func(n Note) (string, string, bool) {
			switch n.When {
			case "lacking":
				return "add", "consumable", true
			case "wait_begun":
				return "start", "timer", true
			}
			return "", "", false
		}
	}
	slot := func() {
		if model {
			if _, err := l.NextSlot(); err != nil {
				t.Fatal(err)
			}
		}
	}
	owner := func(act, class string, f Frame) (Outcome, error) { return l.Person(act, class, "owner", f) }

	o, err := owner("start", "procedure", Frame{"recipe": "pancakes"})
	must(t, o, err, "confirmed", "")
	if phase(t, l) != "gathering" {
		t.Fatalf("after start: %s", phase(t, l))
	}
	o, err = l.Call("kitchen", "LACK", Frame{"item": "eggs"}, "its card")
	must(t, o, err, "confirmed", "")
	slot()
	if len(l.List) != 1 || l.List[0] != "eggs" {
		t.Fatalf("her list: %v", l.List)
	}
	o, err = l.Call("kitchen", "LACK", Frame{"item": "eggs"}, "its card")
	must(t, o, err, "confirmed", "")
	slot()
	if len(l.List) != 1 {
		t.Fatalf("eggs twice on her list: %v", l.List)
	}
	o, err = l.Call("kitchen", "READY", Frame{}, "its card")
	must(t, o, err, "confirmed", "")
	o, err = owner("next", "procedure", Frame{})
	must(t, o, err, "confirmed", "")
	o, err = owner("next", "procedure", Frame{}) // the step that must rest
	must(t, o, err, "confirmed", "")
	slot()
	st, _ := l.Timers.Counts()
	if phase(t, l) != "holding" || st["counting"] != 1 {
		t.Fatalf("resting: %s, timers %v", phase(t, l), st)
	}
	o, err = owner("next", "procedure", Frame{})
	must(t, o, err, "declined", "unconfirmed")
	o, err = l.Person("stop", "procedure", "visitor", Frame{})
	must(t, o, err, "declined", "not_allowed")
	if phase(t, l) != "holding" {
		t.Fatalf("a visitor stopped it: %s", phase(t, l))
	}
	if err := l.TimerDue(); err != nil {
		t.Fatal(err)
	}
	st, _ = l.Timers.Counts()
	if phase(t, l) != "cooking" || st["counting"] != 0 {
		t.Fatalf("after the ring: %s, timers %v", phase(t, l), st)
	}
	o, err = owner("next", "procedure", Frame{})
	must(t, o, err, "confirmed", "")
	o, err = owner("next", "procedure", Frame{})
	must(t, o, err, "confirmed", "")
	if phase(t, l) != "idle" {
		t.Fatalf("at the end: %s", phase(t, l))
	}
	o, err = owner("start", "procedure", Frame{"recipe": "souffle"})
	must(t, o, err, "declined", "cannot")
	t.Logf("beats: %v; crossings journaled: %d", l.Beats, len(l.Journal))
}

// The model may propose anything; what does not pass the director does nothing.
func TestABadProposalDoesNothing(t *testing.T) {
	for _, bad := range [][2]string{{"remove", "consumable"}, {"add", "procedure"}} {
		l, _ := newLink(t, true)
		l.Propose = func(Note) (string, string, bool) { return bad[0], bad[1], true }
		must2 := func(o Outcome, err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		must2(l.Person("start", "procedure", "owner", Frame{"recipe": "pancakes"}))
		must2(l.Call("kitchen", "LACK", Frame{"item": "eggs"}, "its card"))
		out, err := l.NextSlot()
		if err != nil || len(out) != 1 || out[0].Status != "declined" {
			t.Fatalf("%v: %v %v", bad, out, err)
		}
		if len(l.List) != 0 {
			t.Fatalf("%v reached her list: %v", bad, l.List)
		}
	}
}

// Without the plugin, her image runs alone and says so.
func TestThePersonaAlone(t *testing.T) {
	l, _ := newLink(t, false)
	o, err := l.Person("start", "procedure", "owner", Frame{"recipe": "pancakes"})
	must(t, o, err, "declined", "no_plugin")
}

// A bridge is refused at install, with its reasons.
func TestABridgeIsRefusedWithItsReason(t *testing.T) {
	_, _, src := images(t)
	v, err := ReadVocab(filepath.Join(src, "persona"))
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(src, "plugins", "kitchen", "domains", "kitchen")
	good, _ := os.ReadFile(filepath.Join(dir, "ontology.yaml"))
	for _, c := range []struct{ old, new, want string }{
		{"act: next,   class: procedure, intent: NEXT", "act: bake,   class: procedure, intent: NEXT", "act 'bake' is not in Nina's vocabulary"},
		{"act: next,   class: procedure, intent: NEXT", "act: add,   class: procedure, intent: NEXT", "does not apply to a procedure"},
		{"act: add,   class: consumable", "act: remove,   class: consumable", "a plugin may not ask for 'remove'"},
		{"intent: RESUME", "intent: SKIP", "which the domain does not have"},
		{"when: lacking", "when: burnt", "is not something the domain produces"},
		{"cook_unknown: cannot", "cook: cannot", "is not a refusing rule"},
		{"vocab: onto_vocab 3", "vocab: onto_vocab 2", "this Nina has 'onto_vocab 3'"},
	} {
		bad := regexp.MustCompile(regexp.QuoteMeta(c.old)).ReplaceAllLiteral(good, []byte(c.new))
		if string(bad) == string(good) {
			t.Fatalf("the case %q changes nothing", c.old)
		}
		os.WriteFile(filepath.Join(dir, "ontology.yaml"), bad, 0o644)
		_, why, err := ReadBridge(v, dir)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, w := range why {
			found = found || regexp.MustCompile(regexp.QuoteMeta(c.want)).MatchString(w)
		}
		if !found {
			t.Fatalf("%q: refused with %v, want %q", c.new, why, c.want)
		}
	}
}

// Today's domains, lifted: each package's bridge (nina-live design/ontology/llp/lift) is accepted against the lifted
// vocabulary and the package's own intents and rules. PORTLINK_LIFT names the lift folder, PORTLINK_DEVICES a
// checkout of nina-narratives devices/ (with the plugins' packages linked in); skipped without them.
func TestTodaysDomainsLifted(t *testing.T) {
	lift, dev := os.Getenv("PORTLINK_LIFT"), os.Getenv("PORTLINK_DEVICES")
	if lift == "" || dev == "" {
		t.Skip("PORTLINK_LIFT and PORTLINK_DEVICES are not set")
	}
	v, err := ReadVocab(filepath.Join(lift, "persona"))
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	if out, err := exec.Command("cp", "-rL", dev, filepath.Join(tmp, "devices")).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	offers := 0
	owner := map[string]string{"lights": "home-assistant", "air": "home-assistant", "media": "home-assistant", "comfort": "home-assistant",
		"scenes": "home-assistant", "agenda": "google-services", "timers": "persona", "music": "persona", "habits": "persona", "glow": "home-assistant",
		"temperament": "persona", "escalate": "persona"}
	for _, p := range []string{"lights", "air", "media", "comfort", "scenes", "timers", "agenda", "music", "habits", "glow", "temperament", "escalate"} {
		dir := filepath.Join(tmp, "devices", p)
		raw, err := os.ReadFile(filepath.Join(lift, "bridges", owner[p], p, "ontology.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(dir, "ontology.yaml"), raw, 0o644)
		b, why, err := ReadBridge(v, dir)
		if err != nil || len(why) > 0 {
			t.Errorf("%s: %v %v", p, err, why)
			continue
		}
		if b.Plugin != owner[p] {
			t.Errorf("%s: its bridge names plugin %q, its owner is %q", p, b.Plugin, owner[p])
		}
		offers += len(b.Offers)
	}
	if offers != 41 {
		t.Errorf("offers: %d, want 41", offers)
	}
}

// A timer keeps what it is for and how long it runs; only its own ring resumes the recipe.
func TestATimerKeepsItsPurposeAndLength(t *testing.T) {
	l, _ := newLink(t, true)
	run := func(o Outcome, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	run(l.Person("start", "procedure", "owner", Frame{"recipe": "pancakes"}))
	run(l.Call("kitchen", "READY", Frame{}, "its card"))
	run(l.Person("next", "procedure", "owner", Frame{}))
	run(l.Person("next", "procedure", "owner", Frame{}))
	run(l.Person("start", "timer", "owner", Frame{"what": "tea", "minutes": "4"}))
	if len(l.Running) != 2 || l.Running[0].Minutes != "20" || l.Running[0].For == "" || l.Running[1].For != "" || l.Running[1].Minutes != "4" {
		t.Fatalf("her timers: %+v", l.Running)
	}
	if err := l.TimerDueID(l.Running[1].ID); err != nil { // the tea
		t.Fatal(err)
	}
	if phase(t, l) != "holding" {
		t.Fatalf("the tea's ring resumed the recipe: %s", phase(t, l))
	}
	if err := l.TimerDueID(l.Running[0].ID); err != nil { // the batter
		t.Fatal(err)
	}
	if phase(t, l) != "cooking" {
		t.Fatalf("its own ring did not resume it: %s", phase(t, l))
	}
}

// An act that cannot be taken back is held until the director agrees; one that can goes ahead at once. In both, the
// director gets its copy at the input, before the plugin is called.
func TestAnIrreversibleActWaitsForTheDirector(t *testing.T) {
	for _, effects := range []string{"state", "world"} {
		l, _ := newLink(t, true)
		l.Plugins["kitchen"].Bridge.Effects = effects
		if _, err := l.Person("start", "procedure", "owner", Frame{"recipe": "pancakes"}); err != nil {
			t.Fatal(err)
		}
		copyAt, callAt := -1, -1
		for i, c := range l.Journal {
			if c.To == "director" && c.What == "asked(start,procedure)" && copyAt < 0 {
				copyAt = i
			}
			if c.To == "kitchen" && c.What == "COOK" && callAt < 0 {
				callAt = i
			}
		}
		if copyAt < 0 || callAt < 0 || copyAt > callAt {
			t.Errorf("effects %s: the director's copy at %d, the plugin's call at %d", effects, copyAt, callAt)
		}
		// the director made to disagree: a held act does not happen, a free one already has
		l2, _ := newLink(t, true)
		l2.Plugins["kitchen"].Bridge.Effects = effects
		l2.Director.Close() // its runtime gone: it cannot agree
		_, err := l2.Person("start", "procedure", "owner", Frame{"recipe": "pancakes"})
		if err == nil {
			t.Errorf("effects %s: a director that cannot answer, and no error", effects)
		}
		if phase(t, l2) != "idle" {
			t.Errorf("effects %s: the director could not answer, and the recipe is %s", effects, phase(t, l2))
		}
	}
}
