package dagent

import "testing"

// The home's map replaces the card's handles of the kinds the card has (one image for every home); the other kinds
// stay as the card has them, and a slot with no words stays out.
func TestTheMapsHandlesReplaceTheCards(t *testing.T) {
	s := &Spec{Card: Card{Handles: map[string][]Handle{
		"light": {{Name: "l1", Match: map[string]any{"description": []any{"old light"}}}},
		"timer": {{Name: "t1", Match: map[string]any{"description": []any{"egg timer"}}}}}}}
	got := s.WithHandles(map[string][]string{"light": {"l1", "l4", "l5", "la"}, "room": {"r1"}},
		map[string][]string{"l1": {"hall light"}, "l4": {"reading lamp"}, "l5": nil, "la": {"light"}, "r1": {"hall"}})
	var names []string
	for _, h := range got.Card.Handles["light"] {
		names = append(names, h.Name)
	}
	if len(names) != 3 || names[0] != "l1" || names[1] != "l4" || names[2] != "la" {
		t.Errorf("lights: %v", names)
	}
	if _, ok := got.Card.Handles["room"]; ok {
		t.Error("a kind the card has no handles of was added")
	}
	if got.Card.Handles["timer"][0].Name != "t1" || s.Card.Handles["light"][0].Match["description"].([]any)[0] != "old light" {
		t.Error("the other kinds, or the card itself, changed")
	}
	m := NewMapper(got.Card)
	var used []string
	if h, why := m.resolve("light", "device", map[string]any{"device": "reading lamp"}, &used, false); h != "l4" {
		t.Errorf("reading lamp: %q %s", h, why)
	}
}
