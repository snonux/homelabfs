package nfsfront

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/nfsbudget"
	"git.buetow.org/homelabfs/internal/nfsfront/nfsdev"
)

// Reviewer probe for vb5; not committed: the default NFS budget with Trim on
// and an interval small enough to trim, 2.1 times past the 4096 limit over
// restarts.
func TestZZNFSLifetimes(t *testing.T) {
	r := newRigBudget(t, nfsbudget.Default())
	r.stop()
	r.open = func(dir string) (*nfsdev.Volume, error) {
		return nfsdev.OpenTrimming(context.Background(), dir, nfsbudget.Default(), nfsdev.TrimSizes{IntervalBytes: 1 << 20})
	}
	r.start()
	c := r.dial()
	root := c.mnt("/")
	for i := range 8600 {
		if i%1700 == 1699 {
			r.restart()
			c = r.dial()
			root = c.mnt("/")
		}
		name := fmt.Sprintf("n%d", i)
		if st, _ := c.create(root, name, 0, 0o644); st != nfs3OK {
			t.Fatalf("create %d: %d", i, st)
		}
		if st := c.dirop(procRemove, root, name); st != nfs3OK {
			t.Fatalf("remove %d: %d", i, st)
		}
	}
	tot := r.vol.Service.Status().Catalog.Totals
	t.Logf("files %d retired %d receipts %d trims %+v", len(entries(t, filepath.Join(r.dir, "reservations"))), tot.Retired, tot.Receipts, r.vol.Service.Trim())
}
