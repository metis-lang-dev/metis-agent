package host

import (
	"os"
	"path/filepath"
	"sort"
	"testing"

	semhome "github.com/metis-lang-dev/metis-worlds/libs/semantic-world/go/home"
)

// The simulation (no semantic world: the goldens, a home opened without Sem) gives a flat weight for every port the
// semantic world's home offers, so a package that reads one (lights, air and media read home_mode as a weighted
// level since the fixed slots) loads in both. It lacked "mode": "domain lights: the host has no weight mode".
func TestTheSimulationWeighsEveryPortTheWorldOffers(t *testing.T) {
	m := loadFive(t)
	p := filepath.Join(t.TempDir(), "home.map.json")
	if err := os.WriteFile(p, []byte(fiveRooms), 0o644); err != nil {
		t.Fatal(err)
	}
	sm, err := semhome.LoadMap(p)
	if err != nil {
		t.Fatal(err)
	}
	offered := NewHomeSem(m, semhome.New(sm, semhome.DefaultParams), nil).Weights()
	flat := (&HomeView{W: &HomeWorld{M: m, Back: NewHomeSim(m)}}).Weights()
	var missing []string
	for port := range offered {
		if _, ok := flat[port]; !ok {
			missing = append(missing, port)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Fatalf("the simulation has no weight for %v, which the semantic world offers", missing)
	}
	if _, ok := offered["mode"]; !ok { // control: the port the packages need is the world's
		t.Fatal("the semantic world offers no mode")
	}
	if w := flat["mode"](nil, nil); w != 1 {
		t.Fatalf("the simulation's mode weighs %v, want the flat 1", w)
	}
}
