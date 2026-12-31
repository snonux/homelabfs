package normalnode

import (
	"fmt"
	"os"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// A kill within the write of a seal, at B's own journal, with what a daemon with transactions has for limits: an instance may have 64 MiB, and is
// left early. The next launch must open that journal or find its cut end, as with a full instance; it is no damage (Damaged), which would leave the
// trace of a loss, and the disk still permits a report.
func TestReview9aAKillWithinAnEarlySealIsNoLoss(t *testing.T) {
	for name, limits := range map[string]segment.OriginLimits{
		"full":  {Instance: segment.Limits{Segments: 4}},
		"early": {Roll: 2 << 10},
	} {
		t.Run(name, func(t *testing.T) {
			w := newCutWorldWith(t, 7970, vfs.Keep, func(c *RoleConfig) { c.Journals = NewSharedJournals(c.Journals.(*SharedJournals).backend, limits) })
			w.serve()
			if !w.work(1) {
				t.Fatal("dark")
			}
			w.known(3)
			own := w.svc[roleB].current().own
			in := own.Instances()
			t.Logf("instances %+v", in)
			w.stop()
			disk := w.disksOf(roleB)
			// The last seal was on its way: what lies behind it is not there yet, and of it only the beginning is.
			var sealed *segment.OriginInstance
			for i := range in {
				if in[i].Sealed {
					sealed = &in[i]
				}
			}
			if sealed == nil {
				t.Fatal("no seal")
			}
			dir := segment.OriginDirectory(own.Stream())
			for n := sealed.Last + 1; n <= lastOf(own.OriginSource); n++ {
				if err := disk.Unlink(t.Context(), fmt.Sprintf("%s/s%020d.hfsn", dir, n)); err != nil {
					t.Fatal(err)
				}
			}
			f, err := disk.Open(t.Context(), fmt.Sprintf("%s/x%020d.seal", dir, sealed.Index), os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			if err := f.Truncate(t.Context(), 40); err != nil {
				t.Fatal(err)
			}
			_ = f.Close()
			s := NewSharedJournals(disk, limits)
			if err := s.Damaged(t.Context(), w.authority, w.nodes[roleB].launch.Node, id(99)); err != nil {
				t.Errorf("the next start takes it for damage, and notes a loss: %v", err)
			}
		})
	}
}
