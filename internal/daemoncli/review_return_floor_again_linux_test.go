//go:build linux

package daemoncli

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Review of 9d5. C comes back, and a checkpoint of exactly what its launch before wrote is due
// then: A's floor moves to that launch's last slot. C stops again before a further checkpoint.
// Nothing is lost, so it has to come back again. One round for each way in which that slot ended.
func TestReviewGoesOnReturnsAgainRightBehindACheckpoint(t *testing.T) {
	for name, cut := range map[string]struct {
		kind   uint16
		behind bool
	}{
		"decided":     {record.NormalChoiceKind, true},
		"never saved": {record.NormalFragmentKind, false},
	} {
		t.Run(name, func(t *testing.T) {
			x, m, o, c := goesOnLab(t)
			file := x.create(0, "file")
			slots := func() (n uint64) {
				for _, f := range x.framesOfC() {
					if _, ok := f.Payload.(record.OriginChoice); ok {
						n++
					}
				}
				return n
			}
			want := x.turns(file, 0, 40)
			x.await("a first checkpoint", func() bool { return x.checkpoints(0).ProvenCut+31 > slots() })
			for i := 0; slots() < x.checkpoints(0).ProvenCut+31; i++ { // with the next slot the room is low, so a checkpoint comes at once
				want = fmt.Sprintf("more, turn %06d", i)
				x.untilRoom("WRITE", func() uint32 { return x.write(0, file, want) })
			}
			first := x.checkpoints(0).ProvenCut
			during := fmt.Sprintf("during, no %06d", 0)
			c.again(cut.kind, cut.behind)
			x.endAt(c, 0, 7, x.writeArgs(file, during))
			if cut.behind {
				want = during
			}
			x.back(m, c.of(o), 8)
			x.backServes(1, file, want)
			x.await("a checkpoint of all that", func() bool { return x.checkpoints(0).ProvenCut > first })
			time.Sleep(time.Second)
			t.Logf("C has %d slots, the checkpoint before was at %d and this one is at %d", slots(), first, x.checkpoints(0).ProvenCut)
			x.reviewGone()
			x.back(m, c.of(o), 9)
			x.await("return 2", func() bool {
				if log := x.logs[2].String(); strings.Contains(log, "restart driver failed") || strings.Contains(log, `"phase":"RECONCILING"`) {
					i := strings.LastIndex(log, "restart driver")
					t.Fatalf("a healthy C stays out: %s", log[max(i-40, 0):])
				}
				return x.allReady()
			})
			x.backServes(2, file, want)
		})
	}
}
