package normalnode

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"golang.org/x/sys/unix"
)

// What one failed step of the write of the base leaves for the next try in the same launch (review of T14, B2): a directory that could not be
// synced shuts this launch, as at any file of a successor. Behind the others the next try succeeds.
func TestOneFailedStepOfTheBase(t *testing.T) {
	for _, step := range []string{"file", "rename", "names"} {
		x := newInheriting(t, 975)
		name := filepath.Join(t.TempDir(), "authority")
		s, err := NewSuccessorFiles(name, id(1))
		if err != nil {
			t.Fatal(err)
		}
		a := newPartnerWorld(t).authority
		raw, err := record.EncodeNormalAuthority(a)
		if err != nil {
			t.Fatal(err)
		}
		hash := ptHash(t, a)
		if err := os.WriteFile(s.path(hash), raw, 0o600); err != nil {
			t.Fatal(err)
		}
		n := &Node{takeover: &takeoverStart{successors: s}}
		fails, rename := true, s.rename
		file, dir := s.syncFile, s.syncDir
		renamed := false
		s.rename = func(a, b string) error {
			if step == "rename" && fails {
				return unix.ENOSPC
			}
			renamed = true
			return rename(a, b)
		}
		s.syncFile = func(f *os.File) error {
			if step == "file" && fails && filepath.Base(f.Name()) != filepath.Base(s.path(hash)) {
				return unix.ENOSPC
			}
			return file(f)
		}
		s.syncDir = func(d string) error {
			if step == "names" && fails && renamed {
				return unix.EIO
			}
			return dir(d)
		}
		_, first := n.saveBase(t.Context(), hash, x.k)
		fails = false
		_, again := n.saveBase(t.Context(), hash, x.k)
		_, _, installed := s.installed() // what the next try of V1 asks first
		left, _ := filepath.Glob(name + baseTempInfix + "*")
		if shut := errors.Is(installed, ErrSuccessorUnsynced); first == nil || (again != nil) != (step == "names") || shut != (step == "names") || len(left) != 0 {
			t.Errorf("%s: first %v; again %v; V1 is shut by a sync: %t; %d temporary files", step, first, again, shut, len(left))
		}
	}
}
