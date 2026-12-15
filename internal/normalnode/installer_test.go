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
