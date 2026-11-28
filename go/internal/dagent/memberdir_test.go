package dagent

import (
	"os"
	"path/filepath"
	"testing"
)

// TestAMovedImageFindsItsMembers: an image whose lock names the build machine's directories (absent here) finds each
// member beside it, in its catalog's domains/; a lock's own directory that exists, or a relative one, is kept.
func TestAMovedImageFindsItsMembers(t *testing.T) {
	root := t.TempDir()
	mk := func(d string) string {
		os.MkdirAll(d, 0o755)
		os.WriteFile(filepath.Join(d, "domain.yaml"), []byte("name: x\n"), 0o644)
		return d
	}
	image := filepath.Join(root, "catalog", "domains", "build", "home.image.v-0123456789ab")
	os.MkdirAll(image, 0o755)
	music := mk(filepath.Join(root, "catalog", "domains", "music"))
	elsewhere := mk(filepath.Join(root, "src", "devices", "lights"))
	for _, c := range []struct{ name, locked, want string }{
		{"music", "/home/someone/repo/nina-narratives/devices/music", music}, // moved: found in the catalog
		{"lights", elsewhere, elsewhere},                                     // the lock's, there: kept
		{"music", "../../music", music},                                      // relative to the image
		{"nobody", "/nowhere/nobody", ""},                                    // none: a program only
	} {
		if got := MemberDir(image, c.name, c.locked); got != c.want {
			t.Errorf("MemberDir(%s, %q) = %q, want %q", c.name, c.locked, got, c.want)
		}
	}
}
