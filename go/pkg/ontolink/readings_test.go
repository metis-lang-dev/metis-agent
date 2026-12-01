package ontolink

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const kitchenReadings = `
readings:
  tool: kitchen_readings
  verbs:
    COOK: [[laid_out, supplies], [lacking_some]]
    NEXT: [["step_is(work)"], ["step_is(wait)"], ["step_is(last)"]]
  values: [minutes, item]
`

// From its compiled rules, exactly COOK and NEXT read something; PAUSE, RESUME and STOP never wait for a server.
func TestTheKitchenNeedsReadingsForCookAndNext(t *testing.T) {
	r := newRig(t)
	k := kitchenPackage(t)
	p, err := Load(r.T, k, "nina_ontology 2")
	if err != nil {
		t.Fatal("CONTROL: ", err)
	}
	defer p.M.Close()
	b := *p.Bridge
	b.Readings = nil
	why := strings.Join(b.checkInputs(p.M), "\n")
	want := "COOK: its rules read laid_out, lacking_some, supplies, and it declares no readings\n" +
		"NEXT: its rules read step_is(last), step_is(wait), step_is(work), and it declares no readings"
	if strings.ReplaceAll(why, "lacking_some, laid_out", "laid_out, lacking_some") != want {
		t.Errorf("got:\n%s\nwant:\n%s", why, want)
	}
}

func TestReadingsThatDoNotFitAreRefused(t *testing.T) {
	r := newRig(t)
	load := func(from, to string) error {
		t.Helper()
		k := kitchenPackage(t)
		f := filepath.Join(k.Dir, "bridge.yaml")
		x, err := os.ReadFile(f)
		if err != nil || !strings.Contains(string(x), from) {
			t.Fatalf("its bridge has no %q: %v", from, err)
		}
		os.WriteFile(f, []byte(strings.Replace(string(x), from, to, 1)), 0o644)
		if k.SHA256, err = Digest(k); err != nil { // certified as it is: refused for what it says
			t.Fatal(err)
		}
		p, err := Load(r.T, k, "nina_ontology 2")
		if err == nil {
			p.M.Close()
		}
		return err
	}
	if err := load("tool: kitchen_readings", "tool: other_readings"); err != nil {
		t.Fatal("CONTROL: ", err)
	}
	if err := load("[[laid_out, supplies], [lacking_some]]", "[[laid_out, supplies], [laid_out], [lacking_some]]"); err != nil {
		t.Error("CONTROL, a set that is part of another: ", err)
	}
	cook, next := "COOK: [[laid_out, supplies], [lacking_some]]", `NEXT: [["step_is(work)"], ["step_is(wait)"], ["step_is(last)"]]`
	for what, c := range map[string][3]string{
		"no tool":                  {"tool: kitchen_readings", `tool: ""`, "no tool's name"},
		"a tool with a path":       {"tool: kitchen_readings", "tool: other/server", "no tool's name"},
		"a verb it has not":        {cook, cook + "\n    DANCE: [[laid_out]]", "DANCE is neither"},
		"COOK left out":            {cook, "", "COOK: its rules read"},
		"NEXT left out":            {next, "", "NEXT: its rules read"},
		"no set":                   {cook, "COOK: []", "COOK has no set"},
		"an empty set":             {cook, "COOK: [[laid_out, supplies], []]", "empty set"},
		"an atom twice":            {cook, "COOK: [[laid_out, laid_out]]", "same atom twice"},
		"a set twice, reordered":   {cook, "COOK: [[laid_out, supplies], [supplies, laid_out]]", "twice"},
		"an atom no rule uses":     {cook, "COOK: [[laid_out, moon]]", "do not use 'moon'"},
		"its state, that it makes": {cook, "COOK: [[laid_out, under_way]]", "own state"},
		"its state, from #init":    {cook, "COOK: [[laid_out, potential]]", "own state"},
		"a command":                {cook, `COOK: [["cmd(stop)"]]`, "link's own"},
		"its own success":          {cook, `COOK: [[lacking_some, "done(start)"]]`, "link's own"},
		"its own refusal":          {cook, `COOK: [["refused(start)"]]`, "link's own"},
		"advanced":                 {cook, "COOK: [[advanced]]", "link's own"},
		"a report":                 {cook, "COOK: [[completed]]", "link's own"},
		"a value named for":        {"values: [minutes, item]", "values: [minutes, item, for]", "'for' is no value"},
		"a value named what":       {"values: [minutes, item]", "values: [minutes, item, what]", "'what' is no value"},
		"a value named where":      {"values: [minutes, item]", "values: [minutes, item, mode]", "'mode' is no value"},
		"a value twice":            {"values: [minutes, item]", "values: [minutes, item, item]", "item twice"},
		"a report's value missing": {"values: [minutes, item]", "values: [minutes]", "takes 'item'"},
		"a value no report takes":  {"frame: [item]", "frame: []", "no report takes the value 'item'"},
	} {
		if err := load(c[0], c[1]); err == nil || !strings.Contains(err.Error(), c[2]) {
			t.Errorf("%s: %v", what, err)
		}
	}
}

func TestAServersAnswerIsExactOrNone(t *testing.T) {
	b := &Bridge{Readings: &Readings{Tool: "t", Values: []string{"minutes", "item"}, Verbs: map[string][][]string{
		"COOK": {{"laid_out", "supplies"}, {"lacking_some"}}, "NEXT": {{"step_is(wait)"}}}}}
	long := func(n int) string { return strings.Repeat("ă", n) }
	for _, c := range []struct {
		verb, raw string
		values    Frame
	}{
		{"COOK", `{"atoms": ["supplies", "laid_out"]}`, Frame{}},
		{"COOK", ` {"values": {}, "atoms": ["lacking_some"]} ` + "\n", Frame{}},
		{"COOK", `{"atoms": ["lacking_some"], "values": {"item": "făină, 1 kg"}}`, Frame{"item": "făină, 1 kg"}},
		{"COOK", `{"atoms": ["lacking_some"], "values": {"item": "小麦粉"}}`, Frame{"item": "小麦粉"}},
		{"COOK", `{"atoms": ["lacking_some"], "values": {"item": "a 🍅"}}`, Frame{"item": "a 🍅"}},
		{"COOK", `{"atoms": ["lacking_some"], "values": {"item": "a \ud83c\udf45"}}`, Frame{"item": "a 🍅"}},
		{"COOK", `{"atoms": ["lacking_some"], "values": {"item": "` + long(80) + `"}}`, Frame{"item": long(80)}},
		{"NEXT", `{"atoms": ["step_is(wait)"], "values": {"minutes": 1}}`, Frame{"minutes": "1"}},
		{"NEXT", `{"atoms": ["step_is(wait)"], "values": {"minutes": 1440, "item": "x"}}`, Frame{"minutes": "1440", "item": "x"}},
	} {
		a, err := b.ReadAnswer(c.verb, []byte(c.raw))
		if err != nil || len(a.Atoms) == 0 || len(a.Values) != len(c.values) {
			t.Errorf("CONTROL: %s: %+v %v", c.raw, a, err)
			continue
		}
		for k, v := range c.values {
			if a.Values[k] != v {
				t.Errorf("CONTROL: %s: %s is %q", c.raw, k, a.Values[k])
			}
		}
	}
	value := func(v string) string { return `{"atoms": ["lacking_some"], "values": {` + v + `}}` }
	bad := []string{
		``, `null`, `[]`, `"laid_out"`, `{`, `{}`, `{"atoms": null}`, `{"atoms": "lacking_some"}`, `{"atoms": {}}`, `{"atoms": [1]}`,
		`{"atoms": []}`, `{"atoms": ["laid_out"]}`, `{"atoms": ["laid_out", "supplies", "lacking_some"]}`,
		`{"atoms": ["lacking_some", "lacking_some"]}`, `{"atoms": ["laid_out", "supplies", "supplies"]}`,
		`{"atoms": ["step_is(wait)"]}`, `{"atoms": ["lacking_some", "done(start)"]}`, `{"atoms": [" lacking_some"]}`,
		`{"Atoms": ["lacking_some"]}`, `{"atoms": ["lacking_some"], "Values": {}}`, `{"atoms": ["lacking_some"], "note": 1}`,
		`{"atoms": ["laid_out", "supplies"], "atoms": ["lacking_some"]}`, "{\"atoms\": [\"lacking_some\"], \"\\u0061toms\": [\"lacking_some\"]}",
		`{"atoms": ["lacking_some"]} {}`, `{"atoms": ["lacking_some"]} x`, `{"atoms": ["lacking_some"],}`,
		`{"atoms": ["lacking_some"], "values": null}`, `{"atoms": ["lacking_some"], "values": []}`,
		value(`"for": "p9"`), value(`"what": "x"`), value(`"Item": "x"`), value(`"item": "x", "item": "y"`), value(`"item": {"a": 1, "a": 2}`),
		value(`"minutes": 0`), value(`"minutes": -1`), value(`"minutes": 1441`), value(`"minutes": 20.0`), value(`"minutes": 2e1`),
		value(`"minutes": "20"`), value(`"minutes": true`), value(`"minutes": null`), value(`"minutes": 99999999999999999999`),
		value(`"item": ""`), value(`"item": "  "`), value(`"item": 3`), value(`"item": null`), value(`"item": "` + long(81) + `"`),
		value(`"item": "a\nb"`), value(`"item": "a\u0000b"`), value(`"item": "a\u0085b"`), value(`"item": "a\u2028b"`), value(`"item": "a\u2029b"`),
		value(`"item": "a\u061cb"`), value(`"item": "a\u200eb"`), value(`"item": "a\u200fb"`), value(`"item": "a\u202ab"`), value(`"item": "a\u202eb"`),
		value(`"item": "a\u2066b"`), value(`"item": "a\u2069b"`), value(`"item": "a\ud800b"`), value(`"item": "a\ufffdb"`),
		value("\"item\": \"a\xffb\""), `{"atoms": ["lacking_some"]}` + strings.Repeat(" ", MaxAnswer),
	}
	for _, raw := range bad {
		if a, err := b.ReadAnswer("COOK", []byte(raw)); err == nil || a.Atoms != nil || a.Values != nil {
			t.Errorf("taken: %.90q: %+v", raw, a)
		}
	}
	for _, verb := range []string{"STOP", "", "cook"} {
		if _, err := b.ReadAnswer(verb, []byte(`{"atoms": ["lacking_some"]}`)); err == nil {
			t.Errorf("taken for %q, which has no readings", verb)
		}
	}
	b.Readings.Values = []string{"minutes"}
	if _, err := b.ReadAnswer("COOK", []byte(value(`"item": "flour"`))); err == nil {
		t.Error("a value that this bridge does not declare was taken")
	}
	if _, err := (&Bridge{}).ReadAnswer("COOK", []byte(`{"atoms": ["lacking_some"]}`)); err == nil {
		t.Error("taken by a bridge with no readings")
	}
}

// Which procedure a report is about is the link's to say, not a host's (claudia, run: "for: p99" made her timer p99's).
func TestAReportDoesNotSayWhichProcedureItIsAbout(t *testing.T) {
	for _, vals := range []Frame{{"minutes": "20"}, {"minutes": "20", "for": "p99"}, {"minutes": "20", "for": ""}} {
		r := newRig(t)
		r.Plugins["kitchen"].Report = func(string) Frame { return vals }
		r.Person("owner", "kitchen", "COOK", Frame{"recipe": "soup"})
		id := r.current["kitchen"]
		r.step = "wait"
		r.Person("owner", "kitchen", "NEXT", Frame{})
		if len(r.carried) != 1 || id == "" || r.carried[0].Frame["for"] != id || r.carried[0].Frame["minutes"] != "20" {
			t.Errorf("%v: her timer is %+v, want it for %q", vals, r.carried, id)
		}
	}
}

func TestEveryValueHasItsType(t *testing.T) {
	if got := sorted(valueTypes); !slices.Equal(got, []string{"item", "minutes"}) {
		t.Errorf("the values there are: %v (a new one is agreed first: its name goes into the link's frame)", got)
	}
}
