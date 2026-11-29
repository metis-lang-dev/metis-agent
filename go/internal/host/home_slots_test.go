package host

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// a five-room apartment's map on the fixed slots (the user, 2026-11-29: one image for every home; the map binds the
// slots it uses): two lights in one room, one unit, a room with nothing, a slot (l9) left unbound
const fiveRooms = `{
  "rooms": {"r1": {"name": "bedroom", "words": ["bedroom"]}, "r2": {"name": "living room", "words": ["living room", "lounge"]},
            "r3": {"name": "study", "words": ["study"]}, "r4": {"name": "kitchen", "words": ["kitchen"]},
            "r5": {"name": "nursery", "words": ["nursery", "kids' room"]}},
  "lights": {"l1": {"room": "r2", "words": ["living room light"], "entity": "light.a"},
             "l2": {"room": "r1", "words": ["bedroom light"], "entity": "light.b"},
             "l3": {"room": "r2", "words": ["reading lamp"], "entity": "light.c"}},
  "units": {"u1": {"room": "r1", "words": ["bedroom ventilation"], "prefix": "bed"}},
  "tvs": {"t1": {"room": "r2", "words": ["tv"], "entity": "media_player.tv"}},
  "ir": {},
  "unnamed": {"_doc": "x",
              "lights": {"handle": "la", "noun": "light", "words": ["light", "the light"]},
              "units": {"handle": "ua", "noun": "ventilation unit", "words": ["ventilation"]}}
}`

func loadFive(t *testing.T) *HomeMap {
	t.Helper()
	p := filepath.Join(t.TempDir(), "home.map.json")
	if err := os.WriteFile(p, []byte(fiveRooms), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := LoadHomeMap(p)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// The topology is readings: where each device of the map is, has_unit | no_unit per room; an unbound slot has none.
func TestTheTopologyIsReadFromTheMap(t *testing.T) {
	m := loadFive(t)
	r := map[string]bool{}
	m.topology(r)
	for _, a := range []string{"light_in(l1,r2)", "light_in(l2,r1)", "light_in(l3,r2)", "unit_in(u1,r1)", "tv_in(t1,r2)",
		"has_unit(r1)", "no_unit(r2)", "no_unit(r5)"} {
		if !r[a] {
			t.Errorf("%s not read: %v", a, r)
		}
	}
	if r["has_unit(r2)"] || r["no_unit(r1)"] {
		t.Errorf("has_unit | no_unit not exclusive: %v", r)
	}
	for a := range r {
		if a == "light_in(l9,r2)" || a == "has_unit(r6)" {
			t.Errorf("an unbound slot read: %s", a)
		}
	}
}

// The handles come from the map: each slot's words; a kind's unnamed words go to its one device, or to the unnamed
// handle where the home has more than one.
func TestTheHandlesAreTheMapsWords(t *testing.T) {
	order, words := loadFive(t).HandleWords()
	if !reflect.DeepEqual(order["light"], []string{"l1", "l2", "l3", "la"}) {
		t.Errorf("lights: %v", order["light"])
	}
	if !reflect.DeepEqual(words["la"], []string{"light", "the light"}) {
		t.Errorf("la: %v", words["la"])
	}
	if !reflect.DeepEqual(order["unit"], []string{"u1"}) || !reflect.DeepEqual(words["u1"], []string{"bedroom ventilation", "ventilation"}) {
		t.Errorf("the one unit takes the unnamed words: %v %v", order["unit"], words["u1"])
	}
	if !reflect.DeepEqual(words["r5"], []string{"nursery", "kids' room"}) || len(order["room"]) != 5 {
		t.Errorf("rooms: %v %v", order["room"], words["r5"])
	}
	if _, ok := order["irdev"]; ok && len(order["irdev"]) > 0 {
		t.Errorf("no IR device in this home: %v", order["irdev"])
	}
}

// A refusal names the rooms that have one (each room once, in the map's order).
func TestTheRoomsWithADeviceAreSaid(t *testing.T) {
	m := loadFive(t)
	if got := m.RoomsWith("lights"); got != "the living room and the bedroom" {
		t.Errorf("lights: %q", got)
	}
	if got := m.RoomsWith("units"); got != "the bedroom" {
		t.Errorf("units: %q", got)
	}
	v := &HomeView{W: &HomeWorld{M: m}}
	if n, ok := v.Name("lights_rooms"); !ok || n != "the living room and the bedroom" {
		t.Errorf("Name: %q %v", n, ok)
	}
	if _, ok := v.Name("l1"); ok {
		t.Error("a device's name is the card's, not the host's")
	}
}
