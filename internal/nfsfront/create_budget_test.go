package nfsfront

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/nfsbudget"
)

// TestSmallCreateBudget (task vb5) measures how many small creates a volume
// with the budget nfs-serve sets accepts in its life, and which limit ends
// it. Evidence only (each shape some thousands of synced commands):
// HFS_VB5_EVIDENCE=1 go test ./internal/nfsfront -run SmallCreateBudget -v
func TestSmallCreateBudget(t *testing.T) {
	if os.Getenv("HFS_VB5_EVIDENCE") == "" {
		t.Skip("evidence run; set HFS_VB5_EVIDENCE=1")
	}
	for _, s := range []struct {
		name          string
		write, remove bool
	}{{"create", false, false}, {"create-write", true, false}, {"create-remove", false, true}, {"create-write-remove", true, true}} {
		t.Run(s.name, func(t *testing.T) {
			t.Parallel()
			r := newRigBudget(t, nfsbudget.Default())
			c := r.dial()
			root := c.mnt("/")
			step := ""
			created := 0
			for ; step == "" && created < 6000; created++ {
				name := fmt.Sprintf("n%d", created)
				st, fh := c.create(root, name, 0, 0o644)
				if st == nfs3OK && s.write {
					if st, _, _, _ = c.write(fh, 0, []byte{1}, 2); st != nfs3OK {
						step = "write"
					}
				} else if st != nfs3OK {
					step = "create"
				}
				if step == "" && s.remove {
					if st = c.dirop(procRemove, root, name); st != nfs3OK {
						step = "remove"
					}
				}
				if step != "" && st != nfs3ErrNoSpc {
					t.Fatalf("file %d: %s: %d", created, step, st)
				}
			}
			totals := r.vol.Service.Status().Catalog
			files := len(entries(t, filepath.Join(r.dir, "reservations")))
			t.Logf("%s: file %d refused at %q; %d reservation files; %+v", s.name, created, step, files, totals)
			r.restart()
			c = r.dial()
			st, _ := c.create(c.mnt("/"), "after", 0, 0o644)
			t.Logf("%s: a create after a restart: %d (28 is NOSPC)", s.name, st)
		})
	}
}
