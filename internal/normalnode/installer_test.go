package normalnode

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// testAuthority is the authority writeAuthority writes for cluster id(1).
func testAuthority(t *testing.T) record.NormalAuthority {
	t.Helper()
	cfg, _ := setup(t)
	a, ok, err := LoadAuthorityFile(writeAuthority(t, cfg, id(1), 0o600))
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	return a
}

// The installer writes a private (0600, singly linked) canonical file that
// the startup loader accepts unchanged, whatever the umask, and leaves no
// temporary file behind.
func TestInstallAuthorityFile(t *testing.T) {
	a := testAuthority(t)
	dir := t.TempDir()
	name := filepath.Join(dir, "authority")
	old := syscall.Umask(0o277) // would strip the owner's write bit
	err := InstallAuthorityFile(name, a)
	syscall.Umask(old)
	if err != nil {
		t.Fatal(err)
	}
	got, ok, err := LoadAuthorityFile(name)
	if err != nil || !ok {
		t.Fatalf("installed file does not load: %v %v", ok, err)
	}
	want, _ := record.EncodeNormalAuthority(a)
	if raw, _ := record.EncodeNormalAuthority(got); string(raw) != string(want) {
		t.Fatal("installed authority differs")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("installer left %d entries", len(entries))
	}
}

// First install only: an existing file, symlink or directory at the name is
// refused and left untouched (replacement is R17/R19); an invalid authority
// writes nothing.
func TestInstallAuthorityFileRefusesReplacement(t *testing.T) {
	a := testAuthority(t)
	dir := t.TempDir()
	existing := filepath.Join(dir, "file")
	if err := os.WriteFile(existing, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(filepath.Join(dir, "absent"), link); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{existing, link, dir} {
		if err := InstallAuthorityFile(name, a); !errors.Is(err, os.ErrExist) {
			t.Fatalf("%s: replaced: %v", name, err)
		}
	}
	if raw, _ := os.ReadFile(existing); string(raw) != "old" {
		t.Fatal("the existing authority file changed")
	}
	if _, err := os.Lstat(filepath.Join(dir, "absent")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the installer followed a symlink")
	}
	bad := a
	bad.Volumes = nil
	fresh := filepath.Join(dir, "fresh")
	if err := InstallAuthorityFile(fresh, bad); err == nil {
		t.Fatal("an invalid authority was installed")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 2 {
		t.Fatalf("a refused install left %d entries", len(entries))
	}
}

// nameCache models what a power cut takes: a name in dir that no sync of the
// directory has made durable.
type nameCache struct {
	t       *testing.T
	dir     string
	durable map[string]bool
	ended   bool // the process ends before the sync
}

func (c *nameCache) names() []string {
	c.t.Helper()
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		c.t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

var errEnded = errors.New("the process ended")

func (c *nameCache) sync(dir string) error {
	if c.ended {
		return errEnded
	}
	if dir != c.dir {
		c.t.Errorf("sync of %s, not of %s", dir, c.dir)
	}
	for _, n := range c.names() {
		c.durable[n] = true
	}
	return nil
}

func (c *nameCache) powerCut() {
	c.t.Helper()
	for _, n := range c.names() {
		if !c.durable[n] {
			if err := os.Remove(filepath.Join(c.dir, n)); err != nil {
				c.t.Fatal(err)
			}
		}
	}
}

// An installer that ended between the link and the sync of the directory left
// an authority that the next start may use only once it is durable; a start
// that cannot sync refuses.
func TestLoadAuthorityFileMakesItDurable(t *testing.T) {
	a := testAuthority(t)
	c := &nameCache{t: t, dir: t.TempDir(), durable: map[string]bool{}, ended: true}
	name := filepath.Join(c.dir, "authority")
	if err := installAuthorityFile(name, a, c.sync); !errors.Is(err, errEnded) {
		t.Fatalf("the installer did not end: %v", err)
	}
	if _, ok, err := loadAuthorityFile(name, c.sync); ok || !errors.Is(err, errEnded) {
		t.Fatalf("loaded without a sync: %v %v", ok, err)
	}
	c.ended = false
	if _, ok, err := loadAuthorityFile(name, c.sync); err != nil || !ok {
		t.Fatal(ok, err)
	}
	c.powerCut()
	if _, ok, err := LoadAuthorityFile(name); err != nil || !ok {
		t.Fatalf("the authority that a start used is gone after the power cut: %v %v", ok, err)
	}
	// Without a file there is nothing to make durable.
	c.ended = true
	if _, ok, err := loadAuthorityFile(filepath.Join(c.dir, "absent"), c.sync); ok || err != nil {
		t.Fatal(ok, err)
	}
}
