package host

// The home's host (metis-worlds `home`, world/home_host.py, the reference this
// ports line for line): one world per process — the flat, simulated or through
// Home Assistant's REST API — and one view of it per package (lights, air,
// media, scenes, comfort). Home Assistant is a pipe: no rule lives here.
//
// A view, one beat (Tick):
//  1. the outcome tokens of the last beat retracted (the agent read them first);
//  2. the package's readings brought to what the world says, each family with
//     exactly one member per role; a device the program just switched is not
//     read back for HomeGrace beats (it is given time to obey), after that a
//     difference is corrected: the surprise the loop learns from;
//  3. the package's one-beat events (entered(r), left_home, chilled(u),
//     got_warm(r), dawn …) and its scene wishes (sweep_*).
//
// A fired rule (OnEvent) is the command: its name says what to do.
//
// The map (world/home.map.json) is data: rooms, lights, units, TVs, IR
// devices, sensors, each a role bound to words and a Home Assistant entity;
// an entity null is a device not in Home Assistant yet (read as missing). The
// hardware not yet wired (the presence radar, the Bluetooth thermometers, the
// USB IR remote) reads as its 'not wired' member (unsensed, untracked,
// ir_absent), so a rule that needs it does not fire.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/metis-lang-dev/metis-agent/go/internal/rt"
)

// HomeGrace is the beats a switched device is given before it is read back;
// HomeBeatS the manifests' clock period, for the host's timers.
const (
	HomeGrace = 3
	HomeBeatS = 1.0
)

// HomePackages are the home world's packages, in the reference's order.
var HomePackages = []string{"lights", "air", "media", "scenes", "comfort"}

var homeOutcomes = map[string][]string{
	"lights":  {"done", "refused", "switched", "kept", "missed", "auto_off", "suggest_light"},
	"air":     {"done", "refused", "switched", "kept", "missed", "advise_winter", "noted"},
	"media":   {"done", "refused", "switched", "kept", "missed", "sent"},
	"scenes":  {"done", "refused", "scene_lights", "scene_air", "scene_media", "suggest", "welcomed"},
	"comfort": {"advise_air", "advise_heater", "advise_open", "noted", "said", "refused"},
}

var homeEvents = map[string][]string{
	"lights": {"entered"}, "air": {"chilled"}, "media": {},
	"scenes": {"left_home", "came_home", "dawn"}, "comfort": {"got_cold", "got_warm", "got_humid"},
}

type sweep struct{ pred, section string }

var homeSweeps = map[string][]struct {
	pkg string
	sweep
}{
	"night": {{"lights", sweep{"sweep_off", "lights"}}, {"air", sweep{"sweep_air_night", "units"}}, {"media", sweep{"sweep_tv_off", "tvs"}}},
	"away":  {{"lights", sweep{"sweep_off", "lights"}}, {"air", sweep{"sweep_air_off", "units"}}, {"media", sweep{"sweep_tv_off", "tvs"}}},
	"home":  {},
}

// (the topology, light_in, unit_in, tv_in, has_unit and no_unit, is read as any reading: the map's, every beat)
var homeReads = map[string][]string{
	"lights": {"light_in", "light_lit", "light_dark", "light_ok", "light_missing", "room_lit", "room_unlit",
		"occupied", "empty", "vacant", "unsensed", "day", "night", "presence", "home_mode"},
	"air": {"unit_in", "running", "stopped", "normal_mode", "night_mode", "boost_mode", "heater_on", "heater_off",
		"winter_on", "winter_off", "unit_ok", "unit_missing", "cold_out", "mild_out", "out_unknown",
		"power", "outside", "home_mode"},
	"media":  {"tv_in", "tv_on", "tv_off", "tv_ok", "tv_missing", "ir_ready", "ir_absent", "home_mode"},
	"scenes": {"someone_home", "nobody_home", "home_unsensed", "day", "night"},
	"comfort": {"unit_in", "has_unit", "no_unit", "running", "stopped", "heater_on", "heater_off", "cold_room", "comfy_room", "warm_room",
		"untracked", "humid_room", "fresh_room", "humidity_unknown", "chill", "heat", "damp", "power"},
}

var homeOwned = map[string][]string{ // a unit's power is the world's: its level (power), not owned
	"lights": {"light_lit", "light_dark", "room_lit", "room_unlit"},
	"air":    {"normal_mode", "night_mode", "boost_mode", "heater_on", "heater_off", "winter_on", "winter_off"},
	"media":  {"tv_on", "tv_off"},
}

type homeAct struct {
	kind, op string
	value    any // nil, a preset name, a bool
}

var homeActs = map[string]homeAct{
	"light_on": {"light", "on", nil}, "light_off": {"light", "off", nil}, "sweep_off": {"light", "off", nil},
	"vacant_off": {"light", "off", nil},
	"air_on":     {"unit", "on", nil}, "air_off": {"unit", "off", nil}, "air_off_cold": {"unit", "off", nil},
	"sweep_air_off": {"unit", "off", nil}, "sweep_air_off_heat": {"unit", "off", nil},
	"air_night": {"unit", "preset", "night"}, "air_night_from_boost": {"unit", "preset", "night"},
	"sweep_night": {"unit", "preset", "night"}, "sweep_night_boost": {"unit", "preset", "night"},
	"air_boost": {"unit", "preset", "boost"}, "air_boost_from_night": {"unit", "preset", "boost"},
	"normal_from_night": {"unit", "preset", "normal"}, "normal_from_boost": {"unit", "preset", "normal"},
	"heater_up": {"unit", "heater", true}, "heater_down": {"unit", "heater", false},
	"winter_up": {"unit", "winter", true}, "winter_down": {"unit", "winter", false},
	"tv_up": {"tv", "on", nil}, "tv_down": {"tv", "off", nil}, "sweep_tv": {"tv", "off", nil},
	"tv_louder": {"tv", "louder", nil}, "tv_quieter": {"tv", "quieter", nil},
}

// HomeTables are the module-level PAIRS, WORDS, key() and STANDING of the
// reference, for every package (the agent's consult and ports).
func HomeTables(pkg string) *Tables {
	return &Tables{
		Outcomes: append([]string(nil), homeOutcomes[pkg]...),
		Pairs: [][2]string{{"light_ok", "light_missing"}, {"unit_ok", "unit_missing"}, {"tv_ok", "tv_missing"},
			{"running", "stopped"}, {"ir_ready", "ir_absent"}},
		Words: map[string]string{
			"light_missing": "check that {P} has power and is in Home Assistant",
			"unit_missing":  "check that {P} has power and is on the Wi-Fi",
			"tv_missing":    "check that {P} is on the network and paired with Home Assistant",
			"stopped":       "start {P} first",
			"ir_absent":     "plug the infrared remote into the NUC",
		},
		Keys: map[string]string{"light_missing": "{P}", "unit_missing": "{P}", "tv_missing": "{P}",
			"stopped": "{P}", "ir_absent": "remote"},
		// + the unnamed handles (the map's "unnamed": la, ua): a device named without its room
		Standing: []string{"lx", "ux", "tx", "irx", "rx", "la", "ua"},
	}
}

// ── the map, read in its own order (roles are listed as written) ──

type ordered struct {
	keys []string
	vals map[string]json.RawMessage
}

func readOrdered(raw json.RawMessage) (ordered, error) {
	o := ordered{vals: map[string]json.RawMessage{}}
	if len(raw) == 0 || string(raw) == "null" {
		return o, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	t, err := dec.Token()
	if err != nil {
		return o, err
	}
	if d, ok := t.(json.Delim); !ok || d != '{' {
		return o, fmt.Errorf("want an object, got %s", raw)
	}
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return o, err
		}
		k := kt.(string)
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return o, err
		}
		if !strings.HasPrefix(k, "_") {
			o.keys = append(o.keys, k)
		}
		o.vals[k] = v
	}
	return o, nil
}

// HomeMap is the flat as data (world/home.map.json).
type HomeMap struct {
	Rooms, Lights, Units, TVs, IR []string
	LightRoom                     map[string]string
	LightEntity, TVEntity         map[string]string // "" = not in Home Assistant yet
	UnitPrefix                    map[string]string
	Radar                         map[string]string
	Thermo                        map[string]struct{ Temperature, Humidity string }
	Sun                           string
	th                            map[string][]float64
	// the topology and the words (the discovery's: the user, 2026-11-29): each device's room, each role's words (a
	// device's or a room's, as the person says it), each room's name, and the words of a device named without its room
	UnitRoom, TVRoom map[string]string
	RoomName         map[string]string
	Words            map[string][]string
	Unnamed          map[string]Unnamed // by section (lights, units)
}

// Unnamed is a kind's device named without its room: its handle (la, ua), its noun, the words.
type Unnamed struct {
	Handle string   `json:"handle"`
	Noun   string   `json:"noun"`
	Words  []string `json:"words"`
}

// LoadHomeMap reads a map file.
func LoadHomeMap(path string) (*HomeMap, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	top, err := readOrdered(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	m := &HomeMap{LightRoom: map[string]string{}, LightEntity: map[string]string{}, TVEntity: map[string]string{},
		UnitPrefix: map[string]string{}, Radar: map[string]string{}, UnitRoom: map[string]string{}, TVRoom: map[string]string{},
		RoomName: map[string]string{}, Words: map[string][]string{}, Unnamed: map[string]Unnamed{},
		Thermo: map[string]struct{ Temperature, Humidity string }{}, th: map[string][]float64{}}
	sec := func(name string) (ordered, error) { return readOrdered(top.vals[name]) }
	type dev struct {
		Room   string   `json:"room"`
		Entity *string  `json:"entity"`
		Prefix string   `json:"prefix"`
		Name   string   `json:"name"`
		Words  []string `json:"words"`
	}
	for _, s := range []struct {
		name string
		dst  *[]string
		each func(role string, d dev)
	}{
		{"rooms", &m.Rooms, func(r string, d dev) { m.RoomName[r] = d.Name }},
		{"lights", &m.Lights, func(r string, d dev) {
			m.LightRoom[r] = d.Room
			if d.Entity != nil {
				m.LightEntity[r] = *d.Entity
			}
		}},
		{"units", &m.Units, func(r string, d dev) { m.UnitPrefix[r], m.UnitRoom[r] = d.Prefix, d.Room }},
		{"tvs", &m.TVs, func(r string, d dev) {
			m.TVRoom[r] = d.Room
			if d.Entity != nil {
				m.TVEntity[r] = *d.Entity
			}
		}},
		{"ir", &m.IR, func(string, dev) {}},
	} {
		o, err := sec(s.name)
		if err != nil {
			return nil, fmt.Errorf("%s %s: %w", path, s.name, err)
		}
		*s.dst = o.keys
		if s.each != nil {
			for _, k := range o.keys {
				var d dev
				if err := json.Unmarshal(o.vals[k], &d); err != nil {
					return nil, fmt.Errorf("%s %s.%s: %w", path, s.name, k, err)
				}
				m.Words[k] = d.Words
				s.each(k, d)
			}
		}
	}
	if o, err := sec("radar"); err == nil {
		for _, k := range o.keys {
			var e *string
			_ = json.Unmarshal(o.vals[k], &e)
			if e != nil {
				m.Radar[k] = *e
			}
		}
	}
	if o, err := sec("thermometers"); err == nil {
		for _, k := range o.keys {
			var e *struct{ Temperature, Humidity string }
			_ = json.Unmarshal(o.vals[k], &e)
			if e != nil && e.Temperature != "" {
				m.Thermo[k] = *e
			}
		}
	}
	if o, err := sec("unnamed"); err == nil {
		for _, k := range o.keys {
			var u Unnamed
			if json.Unmarshal(o.vals[k], &u) == nil && u.Handle != "" {
				m.Unnamed[k] = u
			}
		}
	}
	_ = json.Unmarshal(top.vals["sun"], &m.Sun)
	if o, err := sec("thresholds"); err == nil {
		for _, k := range o.keys {
			var v []float64
			if json.Unmarshal(o.vals[k], &v) == nil {
				m.th[k] = v
			}
		}
	}
	return m, nil
}

func (m *HomeMap) threshold(name string, def ...float64) []float64 {
	if v, ok := m.th[name]; ok && len(v) > 0 {
		return v
	}
	return def
}

// topology is where each device of the map is, as readings (home_world.llp's perception ports, as a MiniHack level's
// cells): light_in(l2,r1), unit_in, tv_in, and has_unit | no_unit for each room. The rules read them with $; a slot
// the map leaves unbound has none, so no rule about it fires.
func (m *HomeMap) topology(r map[string]bool) {
	for _, s := range []struct {
		pred  string
		roles []string
		room  map[string]string
	}{{"light_in", m.Lights, m.LightRoom}, {"unit_in", m.Units, m.UnitRoom}, {"tv_in", m.TVs, m.TVRoom}} {
		for _, d := range s.roles {
			if rm := s.room[d]; rm != "" {
				r[s.pred+"("+d+","+rm+")"] = true
			}
		}
	}
	for _, rm := range m.Rooms {
		has := false
		for _, u := range m.Units {
			has = has || m.UnitRoom[u] == rm
		}
		r["has_unit("+rm+")"], r["no_unit("+rm+")"] = has, !has
	}
}

// handleKinds: an intent's handle kind → the map's section.
var handleKinds = map[string]string{"light": "lights", "unit": "units", "tv": "tvs", "irdev": "ir", "room": "rooms"}

// HandleWords are the map's handles for the intents' cards (the slots it binds, with their words), by kind, in the
// map's order: they replace the intent.yaml's handles of those kinds, so one image serves every home (the user,
// 2026-11-29). A kind's unnamed words ("the light") are its one device's own where the home has one; where it has
// more, they are the unnamed handle's (la, ua: refused with the rooms that have one, which room?).
func (m *HomeMap) HandleWords() (order, words map[string][]string) {
	order, words = map[string][]string{}, map[string][]string{}
	for kind, sec := range handleKinds {
		rs := m.section(sec)
		u, named := m.Unnamed[sec]
		for _, role := range rs {
			w := append([]string(nil), m.Words[role]...)
			if named && len(rs) == 1 {
				w = append(w, u.Words...)
			}
			if len(w) == 0 && sec == "rooms" && m.RoomName[role] != "" {
				w = []string{m.RoomName[role]}
			}
			order[kind] = append(order[kind], role)
			words[role] = w
		}
		if named && len(rs) > 1 {
			order[kind] = append(order[kind], u.Handle)
			words[u.Handle] = append([]string(nil), u.Words...)
		}
	}
	return order, words
}

// RoomsWith is how a refusal says the rooms that have a device of section sec ("the bedroom and the living room"),
// in the map's order of the devices; "" when none has.
func (m *HomeMap) RoomsWith(sec string) string {
	where := map[string]map[string]string{"lights": m.LightRoom, "units": m.UnitRoom, "tvs": m.TVRoom}[sec]
	var said []string
	seen := map[string]bool{}
	for _, d := range m.section(sec) {
		rm := where[d]
		if rm == "" || seen[rm] {
			continue
		}
		seen[rm] = true
		n := m.RoomName[rm]
		if n == "" {
			n = rm
		}
		said = append(said, "the "+n)
	}
	switch len(said) {
	case 0:
		return ""
	case 1:
		return said[0]
	}
	return strings.Join(said[:len(said)-1], ", ") + " and " + said[len(said)-1]
}

func (m *HomeMap) section(name string) []string {
	switch name {
	case "lights":
		return m.Lights
	case "units":
		return m.Units
	case "tvs":
		return m.TVs
	case "rooms":
		return m.Rooms
	case "ir":
		return m.IR
	}
	return nil
}

// ── the backends ──

type homeLight struct{ lit, ok bool }
type homeUnit struct {
	running        bool
	preset         string
	heater, winter bool
	ok             bool
	outside        *float64
}
type homeTV struct{ on, ok bool }
type homeClimate struct {
	c   float64
	rh  *float64
	age float64 // s since its last reading (the simulation's): the spread grows
}

// HomeState is what the world is: the reference's Sim fields.
type HomeState struct {
	Lights   map[string]*homeLight
	Units    map[string]*homeUnit
	TVs      map[string]*homeTV
	IRReady  bool
	Presence map[string]string // "" none (no radar) | occupied | empty
	Climate  map[string]*homeClimate
	SunUp    bool
}

func newHomeState(m *HomeMap) *HomeState {
	s := &HomeState{Lights: map[string]*homeLight{}, Units: map[string]*homeUnit{}, TVs: map[string]*homeTV{},
		Presence: map[string]string{}, Climate: map[string]*homeClimate{}, SunUp: true}
	for _, l := range m.Lights {
		s.Lights[l] = &homeLight{ok: true}
	}
	for _, u := range m.Units {
		s.Units[u] = &homeUnit{preset: "normal", ok: true}
	}
	for _, t := range m.TVs {
		s.TVs[t] = &homeTV{ok: true}
	}
	for _, r := range m.Rooms {
		s.Presence[r] = ""
		s.Climate[r] = nil
	}
	return s
}

// HomeBackend is how the world is read and how a command reaches it.
type HomeBackend interface {
	Name() string
	Read() *HomeState
	Do(kind, role, op string, value any) bool
	IR(dev, key string) bool
}

// HomeSim is the flat as a table in memory: every device answering, nothing
// sensed that is not wired (the tests, the goldens, a run without Home Assistant).
type HomeSim struct{ S *HomeState }

func NewHomeSim(m *HomeMap) *HomeSim { return &HomeSim{S: newHomeState(m)} }

func (s *HomeSim) Name() string        { return "sim" }
func (s *HomeSim) Read() *HomeState    { return s.S }
func (s *HomeSim) IR(_, _ string) bool { return s.S.IRReady }

func (s *HomeSim) Do(kind, role, op string, value any) bool { return simDo(s.S, kind, role, op, value) }

func simDo(st *HomeState, kind, role, op string, value any) bool {
	switch kind {
	case "light":
		d := st.Lights[role]
		if d == nil || !d.ok {
			return false
		}
		d.lit = op == "on"
	case "tv":
		d := st.TVs[role]
		if d == nil || !d.ok {
			return false
		}
		if op == "on" || op == "off" {
			d.on = op == "on"
		}
	case "unit":
		d := st.Units[role]
		if d == nil || !d.ok {
			return false
		}
		switch op {
		case "on", "off":
			d.running = op == "on"
			if op == "off" {
				d.heater = false
			}
		case "preset":
			d.preset, _ = value.(string)
		case "heater":
			d.heater, _ = value.(bool)
		case "winter":
			d.winter, _ = value.(bool)
		}
	default:
		return false
	}
	return true
}

// HomeHA is Home Assistant's REST API: all states in one read per beat (cached
// for the beat), a service call per command. The map's entities.
type HomeHA struct {
	M       *HomeMap
	S       *HomeState
	URL     string
	Token   string
	Client  *http.Client
	at      time.Time
	readErr string

	BoostMax time.Duration // a boost goes back to normal after this (0: never)
	mu       sync.Mutex
	boost    map[string]*time.Timer
}

func NewHomeHA(m *HomeMap, url, token string) *HomeHA {
	return &HomeHA{M: m, S: newHomeState(m), URL: strings.TrimRight(url, "/"), Token: token,
		Client: &http.Client{Timeout: 6 * time.Second}, BoostMax: boostMaxFromEnv()}
}

// callRetry: a call once more after a second when it fails (the Prana's server drops requests
// on a weak link; Home Assistant then answers 500).
func (h *HomeHA) callRetry(method, path string, body any) (json.RawMessage, error) {
	b, err := h.call(method, path, body)
	if err != nil {
		log.Printf("[home host] %s: %v; once more", path, err)
		time.Sleep(time.Second)
		b, err = h.call(method, path, body)
	}
	return b, err
}

// boostFor: a boost ends by itself after BoostMax (the unit's own boost runs on and on, and
// boost air is cold air): back to normal.
func (h *HomeHA) boostFor(role string) {
	if h.BoostMax <= 0 {
		return
	}
	h.boostEnd(role)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.boost == nil {
		h.boost = map[string]*time.Timer{}
	}
	h.boost[role] = time.AfterFunc(h.BoostMax, func() {
		log.Printf("[home host] %s: boost for %s: back to normal", role, h.BoostMax)
		h.Do("unit", role, "preset", "normal")
	})
}

func (h *HomeHA) boostEnd(role string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if t := h.boost[role]; t != nil {
		t.Stop()
		delete(h.boost, role)
	}
}

// boostMaxFromEnv: METIS_HOME_BOOST_MAX (a Go duration; 0: no limit), default 10 minutes.
func boostMaxFromEnv() time.Duration {
	if v := os.Getenv("METIS_HOME_BOOST_MAX"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
		log.Printf("[home host] METIS_HOME_BOOST_MAX=%q: not a duration; 10m", v)
	}
	return 10 * time.Minute
}

func (h *HomeHA) Name() string { return "ha" }

func (h *HomeHA) call(method, path string, body any) (json.RawMessage, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, h.URL+path, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+h.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := h.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("HTTP %d %s: %.200s", resp.StatusCode, path, b)
	}
	return b, nil
}

type haState struct {
	EntityID   string         `json:"entity_id"`
	State      string         `json:"state"`
	Attributes map[string]any `json:"attributes"`
}

func haBad(s *haState) bool { return s == nil || s.State == "unavailable" || s.State == "unknown" }

func (h *HomeHA) Read() *HomeState {
	if time.Since(h.at) < time.Duration(0.8*HomeBeatS*float64(time.Second)) {
		return h.S
	}
	b, err := h.call("GET", "/api/states", nil)
	var list []haState
	if err == nil {
		err = json.Unmarshal(b, &list)
	}
	if err != nil {
		if msg := err.Error(); msg != h.readErr {
			log.Printf("[home host] Home Assistant: %v", err)
			h.readErr = msg
		}
		for _, d := range h.S.Lights {
			d.ok = false
		}
		for _, d := range h.S.Units {
			d.ok = false
		}
		for _, d := range h.S.TVs {
			d.ok = false
		}
		return h.S
	}
	h.readErr = ""
	h.at = time.Now()
	st := map[string]*haState{}
	for i := range list {
		st[list[i].EntityID] = &list[i]
	}
	get := func(e string) *haState {
		if e == "" {
			return nil
		}
		return st[e]
	}
	for l, d := range h.S.Lights {
		s := get(h.M.LightEntity[l])
		d.ok = !haBad(s)
		if d.ok {
			d.lit = s.State == "on"
		}
	}
	for t, d := range h.S.TVs {
		s := get(h.M.TVEntity[t])
		d.ok = !haBad(s)
		if d.ok {
			d.on = s.State != "off" && s.State != "standby"
		}
	}
	for u, d := range h.S.Units {
		p := h.M.UnitPrefix[u]
		sup, ext := st["fan."+p+"_supply_fan"], st["fan."+p+"_extract_fan"]
		d.ok = sup != nil && ext != nil && !haBad(sup)
		if !d.ok {
			continue
		}
		d.running = sup.State == "on" || ext.State == "on"
		d.preset = "normal"
		if pm, ok := sup.Attributes["preset_mode"].(string); ok && pm != "" {
			d.preset = pm
		}
		d.heater = st["switch."+p+"_heater"] != nil && st["switch."+p+"_heater"].State == "on"
		d.winter = st["switch."+p+"_winter"] != nil && st["switch."+p+"_winter"].State == "on"
		d.outside = nil
		if s := st["sensor."+p+"_outside_temperature"]; s != nil {
			if v, err := strconv.ParseFloat(s.State, 64); err == nil {
				d.outside = &v
			}
		}
	}
	for r := range h.S.Presence {
		e := h.M.Radar[r]
		switch {
		case e == "":
			h.S.Presence[r] = ""
		case get(e) != nil && get(e).State == "on":
			h.S.Presence[r] = "occupied"
		default:
			h.S.Presence[r] = "empty"
		}
	}
	for r := range h.S.Climate {
		e, ok := h.M.Thermo[r]
		h.S.Climate[r] = nil
		if !ok {
			continue
		}
		ts := get(e.Temperature)
		if ts == nil {
			continue
		}
		c, err := strconv.ParseFloat(ts.State, 64)
		if err != nil {
			continue
		}
		cl := &homeClimate{c: c}
		if e.Humidity != "" {
			hs := get(e.Humidity)
			if hs == nil {
				continue
			}
			rh, err := strconv.ParseFloat(hs.State, 64)
			if err != nil {
				continue
			}
			cl.rh = &rh
		}
		h.S.Climate[r] = cl
	}
	sun := get(h.M.Sun)
	h.S.SunUp = sun == nil || sun.State != "below_horizon"
	h.S.IRReady = false // the IR remote: not yet wired
	return h.S
}

func (h *HomeHA) Do(kind, role, op string, value any) bool {
	err := func() error {
		switch kind {
		case "light", "tv":
			e := h.M.LightEntity[role]
			if kind == "tv" {
				e = h.M.TVEntity[role]
			}
			if e == "" {
				return errNoEntity
			}
			svc := map[string]string{"on": "turn_on", "off": "turn_off", "louder": "volume_up", "quieter": "volume_down"}[op]
			_, err := h.call("POST", "/api/services/"+strings.SplitN(e, ".", 2)[0]+"/"+svc, map[string]any{"entity_id": e})
			return err
		case "unit":
			p, ok := h.M.UnitPrefix[role]
			if !ok {
				return errNoEntity
			}
			// One fan at a time, never both in one call: Home Assistant runs a call's entities at
			// once, the unit's small HTTP server drops the second request, and a bound unit (boost
			// binds its fans) gets the command twice: on 2026-11-22 no stop reached the lab unit
			// after a boost, one request alone stopped it at once.
			sup, ext := "fan."+p+"_supply_fan", "fan."+p+"_extract_fan"
			fan := func(svc, e string, extra map[string]any) error {
				body := map[string]any{"entity_id": e}
				for k, v := range extra {
					body[k] = v
				}
				_, err := h.callRetry("POST", "/api/services/fan/"+svc, body)
				return err
			}
			both := func(svc string) error {
				if err := fan(svc, sup, nil); err != nil {
					return err
				}
				return fan(svc, ext, nil)
			}
			switch op {
			case "on", "off":
				h.boostEnd(role)
				return both("turn_" + op)
			case "preset":
				if v, _ := value.(string); v == "night" || v == "boost" {
					// the preset is the unit's switch: set once, through one fan
					if err := fan("set_preset_mode", sup, map[string]any{"preset_mode": v}); err != nil {
						return err
					}
					if v == "boost" {
						h.boostFor(role)
					} else {
						h.boostEnd(role)
					}
					return nil
				}
				// normal: Home Assistant can set a preset but not clear one; a stop clears it on
				// the unit (seen on the lab unit's boost), so: off, then on again
				h.boostEnd(role)
				if err := both("turn_off"); err != nil {
					return err
				}
				return both("turn_on")
			case "heater", "winter":
				on, _ := value.(bool)
				svc := "turn_off"
				if on {
					svc = "turn_on"
				}
				_, err := h.call("POST", "/api/services/switch/"+svc, map[string]any{"entity_id": "switch." + p + "_" + op})
				return err
			}
		}
		return nil
	}()
	if err != nil {
		if err != errNoEntity {
			log.Printf("[home host] %s %s %s: %v", kind, role, op, err)
		}
		return false
	}
	h.at = time.Time{} // read again next beat
	return true
}

func (h *HomeHA) IR(_, _ string) bool { return false } // not yet wired

var errNoEntity = fmt.Errorf("no entity")

// HomeBackendFromEnv is the reference's backend(): Home Assistant when
// METIS_HOME_HA is set and the token file exists ($METIS_HOME_TOKEN, else
// ~/.config/fsttm/hass.token), else the simulation.
func HomeBackendFromEnv(m *HomeMap) HomeBackend {
	url := os.Getenv("METIS_HOME_HA")
	tok := os.Getenv("METIS_HOME_TOKEN")
	if tok == "" {
		home, _ := os.UserHomeDir()
		tok = filepath.Join(home, ".config", "fsttm", "hass.token")
	} else if strings.HasPrefix(tok, "~/") {
		home, _ := os.UserHomeDir()
		tok = filepath.Join(home, tok[2:])
	}
	if url != "" {
		if b, err := os.ReadFile(tok); err == nil {
			return NewHomeHA(m, url, strings.TrimSpace(string(b)))
		}
	}
	return NewHomeSim(m)
}

// ── the one world per process: the readings, the timers, the edges, the scene wishes ──

type tri int8 // the reference's None / False / True

const (
	triNone tri = iota
	triFalse
	triTrue
)

func triOf(b bool) tri {
	if b {
		return triTrue
	}
	return triFalse
}

// hysteresis: enter at enter, leave at leave; above: the class is value >= enter.
func hysteresis(prev tri, value *float64, enter, leave float64, above bool) tri {
	if value == nil {
		return triNone
	}
	lim := enter
	if prev == triTrue {
		lim = leave
	}
	if above {
		return triOf(*value >= lim)
	}
	return triOf(*value <= lim)
}

// HomeWorld is the one world of a process, shared by its five views.
type HomeWorld struct {
	// Composed: the packages run as one composition under the director, which routes a scene's
	// wishes (the home's interface): the host fans nothing out
	Composed   bool
	mu         sync.Mutex
	M          *HomeMap
	Back       HomeBackend
	Queues     map[string][]string
	sinceEmpty map[string]int
	cls        map[string]string // room -> the last presence class
	prevTri    map[string]tri    // cold_r, warm_r, humid_r, out_u, home, sun
	lastBeat   int
	hasBeat    bool
	lastR      map[string]bool
	// the simulated world's levels (homeLevels): a unit's commanded power until its grace ends, the power
	// last believed, the beats it has run (the outside sensor's warm-up)
	commanded map[string]homeCmd
	pOn       map[string]float64
	runBeats  map[string]int
}

type homeCmd struct {
	on    bool
	until int
}

// NewHomeWorld is a world on m (nil: world/home.map.json under root) and back (nil: from the env).
func NewHomeWorld(m *HomeMap, back HomeBackend) *HomeWorld {
	if back == nil {
		back = HomeBackendFromEnv(m)
	}
	w := &HomeWorld{M: m, Back: back, Queues: map[string][]string{}, sinceEmpty: map[string]int{},
		cls: map[string]string{}, prevTri: map[string]tri{}, commanded: map[string]homeCmd{},
		pOn: map[string]float64{}, runBeats: map[string]int{}}
	for _, p := range HomePackages {
		w.Queues[p] = []string{}
	}
	return w
}

// HomeMapPath is the map's path: $METIS_HOME_MAP, else world/home.map.json under the catalog root.
func HomeMapPath(root string) string {
	if p := os.Getenv("METIS_HOME_MAP"); p != "" {
		return p
	}
	return filepath.Join(root, "world", "home.map.json")
}

// Readings are the readings every package draws from, computed once per beat number.
func (w *HomeWorld) Readings(beat int) map[string]bool {
	key := beat
	if sem, ok := w.Back.(*HomeSem); ok && sem.OwnClock { // the world's own settle, not each view's beat count
		key = sem.Gen()
	}
	if w.hasBeat && w.lastBeat == key {
		return w.lastR
	}
	s := w.Back.Read()
	r := map[string]bool{}
	_, sem := w.Back.(*HomeSem)
	lv := !sem // the semantic world serves the levels itself (HomeSem.LevelAtoms); else the simulated ones
	var ev []string
	for _, l := range w.M.Lights {
		d := s.Lights[l]
		r["light_lit("+l+")"], r["light_dark("+l+")"] = d.lit, !d.lit
		r["light_ok("+l+")"], r["light_missing("+l+")"] = d.ok, !d.ok
	}
	w.M.topology(r)
	vac := w.M.threshold("vacant_after_s", 600)
	vacantBeats := vac[0] / HomeBeatS
	cold := w.M.threshold("room_cold_c", 19, 20)
	warm := w.M.threshold("room_warm_c", 26, 25)
	humidT := w.M.threshold("humid_pct", 65, 60)
	for _, room := range w.M.Rooms {
		lit := false
		for _, l := range w.M.Lights {
			if w.M.LightRoom[l] == room && s.Lights[l].lit {
				lit = true
			}
		}
		r["room_lit("+room+")"], r["room_unlit("+room+")"] = lit, !lit
		pres := s.Presence[room]
		if pres == "empty" {
			w.sinceEmpty[room]++
		} else {
			delete(w.sinceEmpty, room)
		}
		cls := "empty"
		switch {
		case pres == "":
			cls = "unsensed"
		case pres == "occupied":
			cls = "occupied"
		case float64(w.sinceEmpty[room]) >= vacantBeats:
			cls = "vacant"
		}
		for _, c := range []string{"occupied", "empty", "vacant", "unsensed"} {
			r[c+"("+room+")"] = c == cls
		}
		if prev, ok := w.cls[room]; cls == "occupied" && ok && prev != "occupied" && prev != "unsensed" {
			ev = append(ev, "entered("+room+")")
		}
		w.cls[room] = cls
		clim := s.Climate[room]
		if lv {
			var odds *float64
			switch pres {
			case "occupied":
				o := levLMax
				odds = &o
			case "empty":
				o := math.Max(-levLMax, levLMax-(levLMax-math.Log(0.3/0.7))/vac[0]*float64(w.sinceEmpty[room])*HomeBeatS)
				odds = &o
			}
			var p *float64
			if odds != nil {
				x := 1 / (1 + math.Exp(-*odds))
				p = &x
			}
			homeLevel(r, "presence", room, p)
		}
		var t, sd *float64
		if clim != nil {
			c := clim.c
			t = &c
			if lv {
				clim.age += HomeBeatS
				d := math.Sqrt(levTempR + levTempQ*clim.age)
				sd = &d
				if d > levUntrack { // too old to know: untracked, no level
					t = nil
				}
			}
		}
		if lv {
			var pc, pw *float64
			if t != nil {
				a := phi((cold[0] - *t) / *sd)
				b := 1 - phi((warm[0]-*t) / *sd)
				pc, pw = &a, &b
			}
			homeLevel(r, "chill", room, pc)
			homeLevel(r, "heat", room, pw)
		}
		cc := hysteresis(w.prevTri["cold_"+room], t, cold[0], cold[1], false)
		wc := hysteresis(w.prevTri["warm_"+room], t, warm[0], warm[1], true)
		tcls := "comfy_room"
		switch {
		case t == nil:
			tcls = "untracked"
		case cc == triTrue:
			tcls = "cold_room"
		case wc == triTrue:
			tcls = "warm_room"
		}
		for _, c := range []string{"cold_room", "comfy_room", "warm_room", "untracked"} {
			r[c+"("+room+")"] = c == tcls
		}
		for _, x := range []struct {
			c         tri
			name, key string
		}{{cc, "got_cold", "cold_" + room}, {wc, "got_warm", "warm_" + room}} {
			if x.c == triTrue && w.prevTri[x.key] == triFalse {
				ev = append(ev, x.name+"("+room+")")
			}
			w.prevTri[x.key] = x.c
		}
		var rh *float64
		if clim != nil {
			rh = clim.rh
		}
		if lv {
			var pd *float64
			if rh != nil {
				sdRH := math.Sqrt(levRHR + levRHQ*clim.age)
				if sdRH > levRHUnknown {
					rh = nil
				} else {
					x := 1 - phi((humidT[0]-*rh)/sdRH)
					pd = &x
				}
			}
			homeLevel(r, "damp", room, pd)
		}
		hc := hysteresis(w.prevTri["humid_"+room], rh, humidT[0], humidT[1], true)
		hcls := "fresh_room"
		switch {
		case rh == nil:
			hcls = "humidity_unknown"
		case hc == triTrue:
			hcls = "humid_room"
		}
		for _, c := range []string{"humid_room", "fresh_room", "humidity_unknown"} {
			r[c+"("+room+")"] = c == hcls
		}
		if hc == triTrue && w.prevTri["humid_"+room] == triFalse {
			ev = append(ev, "got_humid("+room+")")
		}
		w.prevTri["humid_"+room] = hc
	}
	home := triNone
	for _, room := range w.M.Rooms {
		switch s.Presence[room] {
		case "occupied":
			home = triTrue
		case "empty":
			if home == triNone {
				home = triFalse
			}
		}
	}
	r["someone_home"], r["nobody_home"], r["home_unsensed"] = home == triTrue, home == triFalse, home == triNone
	if w.prevTri["home"] == triTrue && home == triFalse {
		ev = append(ev, "left_home")
	}
	if w.prevTri["home"] == triFalse && home == triTrue {
		ev = append(ev, "came_home")
	}
	w.prevTri["home"] = home
	r["day"], r["night"] = s.SunUp, !s.SunUp
	if s.SunUp && w.prevTri["sun"] == triFalse {
		ev = append(ev, "dawn")
	}
	w.prevTri["sun"] = triOf(s.SunUp)
	outT := w.M.threshold("outside_cold_c", 8, 10)
	for _, u := range w.M.Units {
		d := s.Units[u]
		for _, kv := range []struct {
			k string
			v bool
		}{{"running", d.running}, {"stopped", !d.running}, {"heater_on", d.heater}, {"heater_off", !d.heater},
			{"winter_on", d.winter}, {"winter_off", !d.winter}, {"unit_ok", d.ok}, {"unit_missing", !d.ok}} {
			r[kv.k+"("+u+")"] = kv.v
		}
		for _, p := range []string{"normal", "night", "boost"} {
			r[p+"_mode("+u+")"] = d.preset == p
		}
		// the outside sensor sits in the unit: with the fans stopped it reads the unit, not the weather (and,
		// simulated, before the fans have run levWarmup beats: the world drops those readings)
		var out *float64
		if d.running {
			out = d.outside
		}
		if lv {
			// the world's power: a reading believed (R), a command predicted until its grace ends, a unit
			// that does not answer kept at what was last believed
			p := 0.5
			if c, ok := w.commanded[u]; ok && beat <= c.until {
				p = 1 - levPCmd
				if c.on {
					p = levPCmd
				}
			} else if d.ok {
				p = 1 - levPRead
				if d.running {
					p = levPRead
				}
			} else if q, ok := w.pOn[u]; ok {
				p = q
			}
			w.pOn[u] = p
			homeLevel(r, "power", u, &p)
			if d.running {
				w.runBeats[u]++
			} else {
				w.runBeats[u] = 0
			}
			if w.runBeats[u] <= levWarmup {
				out = nil
			}
			var po *float64
			if out != nil {
				x := phi((outT[0] - *out) / levOutSD)
				po = &x
			}
			homeLevel(r, "outside", u, po)
		}
		oc := hysteresis(w.prevTri["out_"+u], out, outT[0], outT[1], false)
		ocls := "mild_out"
		switch oc {
		case triNone:
			ocls = "out_unknown"
		case triTrue:
			ocls = "cold_out"
		}
		for _, c := range []string{"cold_out", "mild_out", "out_unknown"} {
			r[c+"("+u+")"] = c == ocls
		}
		if oc == triTrue && w.prevTri["out_"+u] == triFalse {
			ev = append(ev, "chilled("+u+")")
		}
		w.prevTri["out_"+u] = oc
	}
	for _, t := range w.M.TVs {
		d := s.TVs[t]
		r["tv_on("+t+")"], r["tv_off("+t+")"] = d.on, !d.on
		r["tv_ok("+t+")"], r["tv_missing("+t+")"] = d.ok, !d.ok
	}
	r["ir_ready"], r["ir_absent"] = s.IRReady, !s.IRReady
	for _, p := range HomePackages {
		for _, e := range ev {
			if contains(homeEvents[p], predOf(e)) {
				w.Queues[p] = append(w.Queues[p], "+"+e)
			}
		}
	}
	w.lastBeat, w.hasBeat, w.lastR = key, true, r
	return r
}

// FanOut is a scene's wishes: one per device, to the package that owns it.
func (w *HomeWorld) FanOut(scene string) {
	for _, s := range homeSweeps[scene] {
		for _, role := range w.M.section(s.section) {
			w.Queues[s.pkg] = append(w.Queues[s.pkg], "+"+s.pred+"("+role+")")
		}
	}
}

func predOf(atom string) string { p, _, _ := strings.Cut(atom, "("); return p }

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

func handleOf(args string) string { return strings.TrimSuffix(args, ")") }

// ── the per-package view ──

// HomeView is one package's view of the world: an rt.Host with a hosted day
// (no script, no end: the person and the world are live).
type HomeView struct {
	Pkg   string
	W     *HomeWorld
	beat  int
	hold  map[string]int // role -> the beat its grace ends
	acted []act
	due   []Due
	// the semantic world's face: the rules fired this beat, the advice in the world and since when
	fired   []firedRule
	advised map[string]float64
}

type firedRule struct {
	name string
	args []string
}

// NewHomeView is pkg's view of w.
func NewHomeView(pkg string, w *HomeWorld) *HomeView {
	return &HomeView{Pkg: pkg, W: w, hold: map[string]int{}}
}

func (v *HomeView) corrections(counts map[string]int) []string {
	r := v.W.Readings(v.beat)
	if sem, ok := v.W.Back.(*HomeSem); ok { // the package's levels, from the semantic world
		lv := sem.LevelAtoms(v.Pkg)
		if len(lv) > 0 {
			rr := make(map[string]bool, len(r)+len(lv))
			for k, x := range r {
				rr[k] = x
			}
			for k, x := range lv {
				rr[k] = x
			}
			r = rr
		}
	}
	atoms := make([]string, 0, len(r))
	for a := range r {
		atoms = append(atoms, a)
	}
	sort.Strings(atoms)
	dos := []string{}
	for _, atom := range atoms {
		pred, args, _ := strings.Cut(atom, "(")
		if !contains(homeReads[v.Pkg], pred) {
			continue
		}
		role := ""
		if args != "" {
			role = strings.Split(handleOf(args), ",")[0]
		}
		if contains(homeOwned[v.Pkg], pred) && v.hold[role] >= v.beat { // (beat 0, the load's sync: the #init holds them)
			continue
		}
		want, have := r[atom], counts[atom]
		if want && have == 0 {
			dos = append(dos, "+"+atom)
		} else if !want && have != 0 {
			dos = append(dos, fmt.Sprintf("-%s %d", atom, have))
		}
	}
	return dos
}

// Tick is the TIME face: the last beat's tokens retracted, the readings
// corrected, the package's events and wishes.
func (v *HomeView) Tick(counts map[string]int) ([]string, bool) {
	v.W.mu.Lock()
	defer v.W.mu.Unlock()
	v.beat++
	atoms := make([]string, 0, len(counts))
	for a := range counts {
		atoms = append(atoms, a)
	}
	sort.Strings(atoms)
	dos := []string{}
	for _, a := range atoms {
		n := counts[a]
		p := predOf(a)
		if n != 0 && (contains(homeOutcomes[v.Pkg], p) || contains(homeEvents[v.Pkg], p) || strings.HasPrefix(p, "sweep_")) {
			dos = append(dos, fmt.Sprintf("-%s %d", a, n))
		}
	}
	dos = append(dos, v.corrections(counts)...)
	dos = append(dos, v.W.Queues[v.Pkg]...)
	v.W.Queues[v.Pkg] = []string{}
	if sem, ok := v.W.Back.(*HomeSem); ok {
		v.conclude(sem, atoms, counts)
	}
	v.fired = nil
	return dos, false
}

// ConclusionTTL: how long an advice stays in the world after the rule gave it (s).
const ConclusionTTL = 600

// conclude writes the advice the last beat gave into the semantic world (its fired rule named when one
// rule of that beat bound the atom's argument), and withdraws an advice after ConclusionTTL.
func (v *HomeView) conclude(sem *HomeSem, atoms []string, counts map[string]int) {
	now := sem.Now()
	if v.advised == nil {
		v.advised = map[string]float64{}
	}
	for _, a := range atoms {
		if counts[a] == 0 || !concluded(predOf(a)) {
			continue
		}
		_, args, _ := strings.Cut(a, "(")
		arg := strings.Split(handleOf(args), ",")[0]
		rule := ""
		for _, f := range v.fired {
			if contains(f.args, arg) {
				if rule != "" && rule != f.name {
					rule = ""
					break
				}
				rule = f.name
			}
		}
		sem.Conclude(v.Pkg, a, true, rule)
		v.advised[a] = now
	}
	for a, t := range v.advised {
		if now-t > ConclusionTTL {
			sem.Conclude(v.Pkg, a, false, "")
			delete(v.advised, a)
		}
	}
}

// Sync is the do-lines that bring the program to the world now, no step
// (the agent applies them as one exo row at load and after world lines).
func (v *HomeView) Sync(counts map[string]int) []string {
	v.W.mu.Lock()
	defer v.W.mu.Unlock()
	return v.corrections(counts)
}

// OnEvent is the OUTPUT face: the fired rule's name is the command.
func (v *HomeView) OnEvent(name string, args []string) {
	v.W.mu.Lock()
	defer v.W.mu.Unlock()
	base, _, _ := strings.Cut(name, "[")
	base, _, _ = strings.Cut(base, "-")
	v.acted = append(v.acted, act{v.beat, base, append([]string{}, args...)})
	v.fired = append(v.fired, firedRule{base, append([]string{}, args...)})
	switch base {
	case "scene_set", "arrive":
		scene := "home"
		if base == "scene_set" && len(args) > 0 {
			scene = args[0]
		}
		// the home's mode into the world (a Metis conclusion, the mode port every package reads: nina-live's
		// redesign, step 3), whatever routes the wishes
		v.W.conclude("mode", scene, base)
		if v.W.Composed {
			return
		}
		v.W.FanOut(scene)
		return
	case "mood_set", "mood_change":
		if len(args) > 0 {
			v.W.conclude("mood", args[0], base)
		}
		return
	case "ir_send":
		if len(args) >= 2 {
			v.W.Back.IR(args[0], args[1])
		}
		return
	}
	a, ok := homeActs[base]
	if !ok {
		return
	}
	section := map[string]string{"light": "lights", "unit": "units", "tv": "tvs"}[a.kind]
	roles := v.W.M.section(section)
	for _, x := range args { // a rule's args are its variables, in its order
		if contains(roles, x) {
			v.W.Back.Do(a.kind, x, a.op, a.value)
			v.hold[x] = v.beat + HomeGrace
			if a.kind == "unit" && (a.op == "on" || a.op == "off") { // the world's prediction, unconfirmed for the grace
				v.W.commanded[x] = homeCmd{a.op == "on", v.beat + HomeGrace}
			}
			return
		}
	}
}

// Observe: the home has no sensor face of its own (the readings are corrected each beat).
func (v *HomeView) Observe(map[string]int) map[string]int { return nil }

// World is the driver's lines on the simulated home (the tests, the goldens):
// a reading set in the world itself, or an event for the next beat. The real
// home takes none: its devices are the world.
func (v *HomeView) World(lines []string) error {
	v.W.mu.Lock()
	defer v.W.mu.Unlock()
	sim, ok := v.W.Back.(*HomeSim)
	if !ok {
		return fmt.Errorf("the real home takes no world lines: change the device itself")
	}
	for _, line := range lines {
		if len(line) < 2 {
			return fmt.Errorf("world line %q: +atom or -atom", line)
		}
		sign := line[0]
		atom := strings.Fields(line[1:])[0]
		pred := predOf(atom)
		event := false
		for _, p := range HomePackages {
			if contains(homeEvents[p], pred) {
				v.W.Queues[p] = append(v.W.Queues[p], "+"+atom)
				event = true
			}
		}
		if event {
			continue
		}
		if err := simWorldLine(v.W, sim.S, sign, atom); err != nil {
			return err
		}
	}
	return nil
}

func simWorldLine(w *HomeWorld, s *HomeState, sign byte, atom string) error {
	pred, args, _ := strings.Cut(atom, "(")
	var a []string
	if args != "" {
		for _, x := range strings.Split(handleOf(args), ",") {
			a = append(a, strings.TrimSpace(x))
		}
	}
	on := sign == '+'
	arg := func(i int) string {
		if i < len(a) {
			return a[i]
		}
		return ""
	}
	num := func(i int) (*float64, error) {
		if i >= len(a) {
			return nil, nil
		}
		f, err := strconv.ParseFloat(a[i], 64)
		if err != nil {
			return nil, fmt.Errorf("world line %q: %v", atom, err)
		}
		return &f, nil
	}
	bad := fmt.Errorf("world line %q: not a reading the simulated home keeps", atom)
	switch pred {
	case "light_lit", "light_dark", "light_ok", "light_missing":
		d := s.Lights[arg(0)]
		if d == nil {
			return bad
		}
		if pred == "light_lit" || pred == "light_dark" {
			d.lit = (pred == "light_lit") == on
		} else {
			d.ok = (pred == "light_ok") == on
		}
	case "running", "stopped", "unit_ok", "unit_missing", "outside":
		d := s.Units[arg(0)]
		if d == nil {
			return bad
		}
		switch pred {
		case "running", "stopped":
			d.running = (pred == "running") == on
		case "unit_ok", "unit_missing":
			d.ok = (pred == "unit_ok") == on
		case "outside": // +outside(u1, 5): the unit's outside reading, °C
			d.outside = nil
			if on {
				f, err := num(1)
				if err != nil {
					return err
				}
				d.outside = f
			}
		}
	case "tv_on", "tv_off", "tv_ok", "tv_missing":
		d := s.TVs[arg(0)]
		if d == nil {
			return bad
		}
		if pred == "tv_on" || pred == "tv_off" {
			d.on = (pred == "tv_on") == on
		} else {
			d.ok = (pred == "tv_ok") == on
		}
	case "occupied", "empty": // +empty(r1, 400): empty for 400 s (the world's presence decaying)
		s.Presence[arg(0)] = ""
		if on {
			s.Presence[arg(0)] = pred
			if pred == "empty" && len(a) > 1 {
				f, err := num(1)
				if err != nil {
					return err
				}
				w.sinceEmpty[arg(0)] = int(*f/HomeBeatS) - 1
			}
		}
	case "vacant": // +vacant(r1): empty for longer than the timer (the tests' shortcut)
		s.Presence[arg(0)] = ""
		w.sinceEmpty[arg(0)] = 0
		if on {
			s.Presence[arg(0)] = "empty"
			w.sinceEmpty[arg(0)] = 1 << 30
		}
	case "climate": // +climate(r1, 27, 50): °C and %RH
		s.Climate[arg(0)] = nil
		if on {
			c, err := num(1)
			if err != nil || c == nil {
				return bad
			}
			rh, err := num(2)
			if err != nil {
				return err
			}
			s.Climate[arg(0)] = &homeClimate{c: *c, rh: rh}
		}
	case "stale": // +stale(r1, 3000): the thermometer unheard for 3000 s
		c := s.Climate[arg(0)]
		f, err := num(1)
		if c == nil || err != nil || f == nil {
			return bad
		}
		c.age = *f
	case "day", "night":
		s.SunUp = (pred == "day") == on
	case "ir_ready", "ir_absent":
		s.IRReady = (pred == "ir_ready") == on
	default:
		return bad
	}
	return nil
}

// the hosted day's faces (host.Day): no script, no end, nothing owed
func (v *HomeView) Beat() int      { return v.beat }
func (v *HomeView) Due() []Due     { return append([]Due(nil), v.due...) }
func (v *HomeView) SetDue(x []Due) { v.due = append([]Due(nil), x...) }
func (v *HomeView) Replay()        {}

// Snapshot is [beat, [[role, beat]…], [[beat, name, args]…]] (the reference's tuple).
func (v *HomeView) Snapshot() (json.RawMessage, error) {
	roles := make([]string, 0, len(v.hold))
	for r := range v.hold {
		roles = append(roles, r)
	}
	sort.Strings(roles)
	hold := [][]any{}
	for _, r := range roles {
		hold = append(hold, []any{r, v.hold[r]})
	}
	return json.Marshal([]any{v.beat, hold, nonNil(v.acted)})
}

func (v *HomeView) Restore(b json.RawMessage) error {
	var x []json.RawMessage
	if err := json.Unmarshal(b, &x); err != nil || len(x) != 3 {
		return fmt.Errorf("home snapshot: want 3 fields, got %s", b)
	}
	if err := json.Unmarshal(x[0], &v.beat); err != nil {
		return err
	}
	var hold [][]json.RawMessage
	if err := json.Unmarshal(x[1], &hold); err != nil {
		return err
	}
	v.hold = map[string]int{}
	for _, h := range hold {
		var r string
		var n int
		if len(h) != 2 || json.Unmarshal(h[0], &r) != nil || json.Unmarshal(h[1], &n) != nil {
			return fmt.Errorf("home snapshot hold: %s", x[1])
		}
		v.hold[r] = n
	}
	return json.Unmarshal(x[2], &v.acted)
}

// Weights are the semantic world's ports, priced for the wire's weight ports (none without the world:
// a package that declares beliefs needs it).
func (v *HomeView) Weights() map[string]rt.WeightFunc {
	if sem, ok := v.W.Back.(*HomeSem); ok {
		return sem.Weights()
	}
	flat := map[string]rt.WeightFunc{} // the simulation (the goldens): every belief port the flat reading
	for _, p := range homeBeliefPorts {
		flat[p] = func([]string, rt.Counts) float64 { return 1 }
	}
	return flat
}

// homeBeliefPorts are the ports the semantic world's home adapter offers (DESIGN.md §2).
// mode, mood, mood_new and strain are the world's levels the packages read with a weight (lights, air and media read
// home_mode since the fixed slots); without them a package refused to load on the simulation (weights_test.go).
var homeBeliefPorts = []string{"present", "someone_home", "on", "unit_on", "light_on", "tv_on", "reachable", "preset",
	"cold", "warm", "humid", "out_cold", "day", "mode", "mood", "mood_new", "strain"}

// ── the simulated world's levels (metis-worlds home/world/home_host.py LEVELS, the world's numbers in
// small): the same atoms the semantic world serves, so the goldens exercise the rules that read them ──

const (
	levLMax           = 4.0       // presence log-odds: sure (the radar's "someone"), and its floor
	levPRead, levPCmd = 0.98, 0.9 // a device's power read back / predicted by a command
	levTempR          = 0.09      // a thermometer reading's variance (°C²)
	levTempQ          = 0.0005    // its growth while unheard (°C²/s)
	levRHR, levRHQ    = 4.0, 0.01 // the same for humidity (%²)
	levUntrack        = 1.5       // sd beyond which a temperature is not known
	levRHUnknown      = 5.0       // sd beyond which a humidity is not known
	levOutSD          = 0.5       // an outside reading's sd (°C)
	levWarmup         = 3         // beats a unit runs before its outside sensor reads the weather
)

// homeLevelSpecs: level pred -> thresholds and names (every package's domain.yaml levels:, held equal
// by the home world's tests).
var homeLevelSpecs = map[string]struct {
	at    []float64
	names []string
}{
	"presence": {[]float64{0.3, 0.7}, []string{"nobody", "maybe_someone", "someone"}},
	"power":    {[]float64{0.05, 0.95}, []string{"off", "unconfirmed", "on"}},
	"chill":    {[]float64{0.5, 0.9}, []string{"not_cold", "maybe_cold", "cold"}},
	"heat":     {[]float64{0.5, 0.9}, []string{"not_warm", "maybe_warm", "warm"}},
	"damp":     {[]float64{0.5, 0.9}, []string{"dry", "maybe_humid", "humid"}},
	"outside":  {[]float64{0.5}, []string{"mild_out", "cold_out"}},
}

// homeLevel sets PRED's level atoms at KEY: exactly one true when the belief p is known, none when nil.
func homeLevel(r map[string]bool, pred, key string, p *float64) {
	spec := homeLevelSpecs[pred]
	lv := ""
	if p != nil {
		i := 0
		for _, t := range spec.at {
			if t <= *p {
				i++
			}
		}
		lv = spec.names[i]
	}
	for _, n := range spec.names {
		r[pred+"("+n+","+key+")"] = n == lv
	}
}

func phi(x float64) float64 { return 0.5 * (1 + math.Erf(x/math.Sqrt2)) }

// Ports is what the view reads and drives (a console's ports line).
// HandleWords is the map's handles, for the package's card (dagent.HandleWords).
func (v *HomeView) HandleWords() (map[string][]string, map[string][]string) {
	return v.W.M.HandleWords()
}

// Name says the rooms a refusal names ({W} of the which rules: of_lights(lights_rooms), of_units(units_rooms)).
func (v *HomeView) Name(h string) (string, bool) {
	switch h {
	case "lights_rooms":
		return v.W.M.RoomsWith("lights"), true
	case "units_rooms":
		return v.W.M.RoomsWith("units"), true
	}
	return "", false
}

func (v *HomeView) Ports() map[string]any {
	return map[string]any{"backend": v.W.Back.Name(), "package": v.Pkg, "reads": homeReads[v.Pkg]}
}
