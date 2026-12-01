package ontolink

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/metis-lang-dev/metis-agent/go/pkg/metishome"
	"github.com/metis-lang-dev/metis-agent/go/pkg/portlink"
)

// Package is a plugin's rules as they are installed: built apart from hers, as the plugin's own image, and run on a
// Metis runtime of its own in her process. She never compiles them and never links them into her composition.
type Package struct {
	Name   string // the plugin's domain: its name in the image and in its bridge
	Dir    string // its bridge.yaml and intent.yaml
	Image  string // its image: image.json, tools.json and members/<name>
	SHA256 string // Digest of it, as its owner certified it (pinned outside the plugin: in its marketplace)
}

// imageFiles are the files of a plugin's image that the runtime reads. image.lock is not one of them: it names the
// folders it was built in, so it differs between two builds of the same rules, and it is not shipped.
func imageFiles(name string) []string {
	return []string{"image.json", "tools.json", "members/" + name + "/ground.wire", "members/" + name + "/sidecar.json"}
}

// Digest is the checksum of a package: the image's files the runtime reads, and the bridge and intents, which decide
// what each request means. An image's folder is named by its hash, but nothing compares that name with the files:
// this does. It is the same wherever the image was built.
func Digest(k Package) (string, error) { return digest(k, "") }

// digest also copies what it read into the folder to, when one is given (the image in image/, the bridge and intents
// in dir/). Only that copy is loaded, so what runs is what was checked: not a file changed after the check, nor one
// the check does not read (a member's own tools.json would be taken before the image's).
func digest(k Package, to string) (string, error) {
	if k.Name == "" || k.Name != filepath.Base(k.Name) || strings.HasPrefix(k.Name, ".") {
		return "", fmt.Errorf("%q is not a domain's name", k.Name)
	}
	h := sha256.New()
	add := func(from, part, f string) error {
		b, err := os.ReadFile(filepath.Join(from, filepath.FromSlash(f)))
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%s/%s %d\n", part, f, len(b))
		h.Write(b)
		if to == "" {
			return nil
		}
		out := filepath.Join(to, part, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(out), 0o700); err != nil {
			return err
		}
		return os.WriteFile(out, b, 0o600)
	}
	for _, f := range imageFiles(k.Name) {
		if err := add(k.Image, "image", f); err != nil {
			return "", err
		}
	}
	for _, f := range []string{"bridge.yaml", "intent.yaml"} {
		if err := add(k.Dir, "dir", f); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Load checks a plugin's package and opens it on its own runtime. speaks is this Nina's ontology ("nina_ontology 2").
// It is refused, with every reason, when it is not the certified package, its bridge does not fit her ontology,
// or its bridge names a command its rules do not take.
func Load(t *Tables, k Package, speaks string) (*Plugin, error) {
	tmp, err := os.MkdirTemp("", "nina-plugin-")
	if err != nil {
		return nil, fmt.Errorf("%s: %w", k.Name, err)
	}
	defer os.RemoveAll(tmp) // the runtime has read it all once it is open
	got, err := digest(k, tmp)
	if err != nil {
		return nil, fmt.Errorf("%s: its files: %w", k.Name, err)
	}
	if k.SHA256 == "" || !strings.EqualFold(got, k.SHA256) {
		return nil, fmt.Errorf("%s: it is not the certified package (sha256 %s, want %q)", k.Name, got, k.SHA256)
	}
	b, why, err := ReadBridge(t, filepath.Join(tmp, "dir"), speaks)
	if err != nil {
		return nil, fmt.Errorf("%s: its bridge: %w", k.Name, err)
	}
	if b.Domain != k.Name {
		why = append(why, fmt.Sprintf("its bridge says it is %q", b.Domain))
	}
	m, err := portlink.Open(k.Name, filepath.Join(tmp, "image", "members", k.Name))
	if err != nil {
		return nil, fmt.Errorf("%s: its rules do not open: %w", k.Name, err)
	}
	takes := map[string]bool{}
	for _, e := range m.P.Wire.Events {
		for _, c := range e.Consume {
			takes[c.Atom] = true
		}
	}
	cmd := func(verb, c string) {
		if !takes["cmd("+c+")"] {
			why = append(why, fmt.Sprintf("%s: its rules take no command %q", verb, c))
		}
	}
	for _, v := range sorted(b.Offers) {
		cmd(v, b.Offers[v].Cmd)
	}
	for _, v := range sorted(b.Own) {
		cmd(v, b.Own[v].Cmd)
	}
	why = append(why, b.checkInputs(m)...)
	if len(why) > 0 {
		m.Close()
		return nil, fmt.Errorf("%s: %s", k.Name, strings.Join(why, "; "))
	}
	return &Plugin{Bridge: b, M: m}, nil
}

// Add puts a loaded plugin beside her own domains. A name she has already is refused: it would take that one's place.
func (l *Link) Add(name string, p *Plugin) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.Reserved[name] {
		return fmt.Errorf("%s: the home has that name already", name)
	}
	if l.Plugins[name] != nil {
		return fmt.Errorf("%s: she has a domain of that name already", name)
	}
	l.Plugins[name] = p
	return nil
}

// PluginGate joins installed plugins to the home's director when the home's own gate is off (the default: the user,
// 2026-12-01). It is a gate only because that is how a service gives out its director: every request of the home
// passes, unasked and untold, whatever the director does. Only a plugin's own are asked, through L, inside
// Service.Hold. L knows the installed plugins and none of the home's skills, so no idea of hers reaches the home
// through it; and it is not told the home's deeds (claudia's review: no answer depends on what is going on).
type PluginGate struct {
	L *Link
	g *Gate
}

var _ metishome.DirectorGate = (*PluginGate)(nil)

// PluginsOnly makes it for a running director's rules. home is every name the home has (its packages, tools and
// skills): no plugin may take one. The caller adds the plugins (Load, Link.Add); one that is refused is left out.
func PluginsOnly(rules []string, ontology string, home []string) (*PluginGate, error) {
	t, err := TablesOf(rules, ontology)
	if err != nil {
		return nil, err
	}
	l := &Link{T: t, Plugins: map[string]*Plugin{}, Reserved: map[string]bool{}}
	for _, n := range home {
		l.Reserved[n] = true
	}
	g, err := NewGate(l)
	if err != nil {
		return nil, err
	}
	return &PluginGate{L: l, g: g}, nil
}

func (p *PluginGate) Attach(ask metishome.Asker) { p.g.Attach(ask) }

// Ask passes every request of the home.
func (p *PluginGate) Ask(metishome.Request) (metishome.Verdict, error) {
	return metishome.Verdict{OK: true}, nil
}

// Done tells the director nothing of them.
func (p *PluginGate) Done(metishome.Request, metishome.Verdict, metishome.Outcome) error { return nil }

// Beat tells the director what the plugins owe it.
func (p *PluginGate) Beat() error { return p.L.Flush() }
