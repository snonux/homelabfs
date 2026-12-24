package registry

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

// Finding 2 of the review of ad5-promise-sync, cb1d14ce (REVIEW-ad5-promise-sync.md). The writer ends between a rename and
// its sync. The next process opens the registry, completes a pending publish if there is one, and acts on what it reads. Then the power goes.
func TestReviewPSyncShowsTheRegistryForgets(t *testing.T) {
	lost, blocked := 0, 0
	for _, onAudit := range []bool{true, false} {
		for at := 0; ; at++ {
			sims := newSimPair(t, vfs.Config{Seed: 1, DataLoss: vfs.Lose, NamespaceLoss: vfs.Lose})
			host, audit := &vfstest.Cut{Simulator: sims.host, Left: -1}, &vfstest.Cut{Simulator: sims.audit, Left: -1}
			w := newWorld(t, NewVFSStore(host), NewVFSStore(audit))
			r := w.enroll()
			c, ref := current(t, r)
			p := w.intent(c, ref, 0x03, 0x23).proposal
			cut := host
			if onAudit {
				cut = audit
			}
			cut.Left = at
			_, err := r.CAS(t.Context(), p)
			if !cut.Hit {
				if err != nil {
					t.Fatal(err)
				}
				break
			}
			cut.Left = -1

			next, err := w.open()
			if err != nil {
				t.Fatalf("audit %v, call %d: the next process: %v", onAudit, at, err)
			}
			acted := reconcileTo(t, next, at, 1, 2).Revision
			sims.crash()
			after, err := w.open()
			if errors.Is(err, ErrContinuity) {
				blocked++
				t.Logf("audit %v, call %d: acted on revision %d, then: %v", onAudit, at, acted, err)
				continue
			}
			if err != nil {
				t.Fatal(err)
			}
			if left := reconcileTo(t, after, at, 1, 2).Revision; left < acted {
				lost++
				t.Logf("audit %v, call %d: acted on revision %d, then revision %d", onAudit, at, acted, left)
			}
		}
	}
	if lost+blocked == 0 {
		t.Fatal("cured; turn this test round")
	}
}
