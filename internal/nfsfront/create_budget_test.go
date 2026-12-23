package nfsfront

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/nfsbudget"
	"git.buetow.org/homelabfs/internal/nfsfront/nfsdev"
)

// TestSmallCreateBudget (task vb5) measures how many small creates a volume
// with the budget nfs-serve sets accepts in its life, and which limit ends
// it; the trim shapes have the storage switches Reuse and Trim on, which
// nfs-serve leaves off. Evidence only (each shape some thousands of synced
// commands): HFS_VB5_EVIDENCE=1 go test ./internal/nfsfront -run
// SmallCreateBudget -v
func TestSmallCreateBudget(t *testing.T) {
	if os.Getenv("HFS_VB5_EVIDENCE") == "" {
		t.Skip("evidence run; set HFS_VB5_EVIDENCE=1")
	}
	const enough = 6000
	for _, s := range []struct {
		name                string
		write, remove, trim bool
	}{
		{"create", false, false, false}, {"create-write", true, false, false},
		{"create-remove", false, true, false}, {"create-write-remove", true, true, false},
		{"trim-create-remove", false, true, true}, {"trim-create-write-remove", true, true, true},
	} {
		t.Run(s.name, func(t *testing.T) {
			t.Parallel()
			r := newRigBudget(t, nfsbudget.Default())
			if s.trim {
				r.stop()
				r.open = func(dir string) (*nfsdev.Volume, error) {
					return nfsdev.OpenTrimming(context.Background(), dir, nfsbudget.Default(), nfsdev.TrimSizes{})
				}
				r.start()
			}
			c := r.dial()
			root := c.mnt("/")
			step := "none"
			created := 0
			for ; step == "none" && created < enough; created++ {
				name := fmt.Sprintf("n%d", created)
				st, fh := c.create(root, name, 0, 0o644)
				if st == nfs3OK && s.write {
					if st, _, _, _ = c.write(fh, 0, []byte{1}, 2); st != nfs3OK {
						step = "write"
					}
				} else if st != nfs3OK {
					step = "create"
				}
				if step == "none" && s.remove {
					if st = c.dirop(procRemove, root, name); st != nfs3OK {
						step = "remove"
					}
				}
				if step != "none" && st != nfs3ErrNoSpc {
					t.Fatalf("file %d: %s: %d", created, step, st)
				}
			}
			// The totals of the last committed record: some commands behind.
			totals := r.vol.Service.Status().Catalog.Totals
			files := len(entries(t, filepath.Join(r.dir, "reservations")))
			t.Logf("%s: %d files, refused at: %s; %d reservation files; objects %d, retired %d, receipts %d",
				s.name, created, step, files, totals.Objects, totals.Retired, totals.Receipts)
			r.restart()
			c = r.dial()
			st, _ := c.create(c.mnt("/"), "after", 0, 0o644)
			t.Logf("%s: a create after a restart: %d (28 is NOSPC)", s.name, st)
		})
	}
}
