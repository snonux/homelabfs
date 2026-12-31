package normalnode

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/retention"
	"git.buetow.org/homelabfs/internal/vfs"
)

// copyAt is the copy that node m has of the present journal of node of.
func (w *cutWorld) copyAt(m, of int) *segment.OriginSource {
	w.t.Helper()
	src, err := w.svc[m].current().receiver.Copy(w.svc[of].current().own.Stream())
	if err != nil {
		w.t.Fatal(err)
	}
	return src
}

// What a daemon with transactions sets: BelowStarts. Its survey names each category that a trim asks for, and holds nothing.
func TestTheTrimOfADaemonBelowItsStarts(t *testing.T) {
	w := newCutWorld(t, 7950, vfs.Lose)
	w.options = func(_ int, o *CatchUpOptions) { o.BelowStarts = time.Hour }
	w.serve()
	if !w.work(1) {
		t.Fatal("dark")
	}
	w.known(4)
	for m := range w.nodes {
		if at := w.svc[m].o.Retention.Interval; at != time.Hour {
			t.Fatalf("a pause of %v", at)
		}
		lease, err := w.svc[m].o.Retention.Leases.Acquire(t.Context(), w.authority.Volumes[0].Volume)
		if err != nil {
			t.Fatal(err)
		}
		ev := lease.Evidence()
		for _, c := range allSurveyed() {
			if n := len(slices.DeleteFunc(slices.Clone(ev.Surveyed), func(x retention.Category) bool { return x != c })); n != 1 {
				t.Errorf("%v is surveyed %d times", c, n)
			}
		}
		if holds, err := ev.Holds.RecoveryHolds(w.authority.Volumes[0].Volume); len(ev.Pins) != 0 || len(holds) != 0 || err != nil {
			t.Errorf("%v, %v, %v", ev.Pins, holds, err)
		}
	}
	stopped, gone := w.passes(6)
	for m := range w.nodes {
		if stopped[m] != nil || gone[m][roleA] == 0 || gone[m][roleC] == 0 { // B wrote nothing
			t.Errorf("node %d trimmed %v: %v", m, gone[m], stopped[m])
		}
	}
}

// A trim holds the lock of the own journal. An install and each hello hold the lock of the node while they ask the origin, which waits for that
// journal in its turn. So nothing that a trim does there may ask for the lock of the node: three daemons stood still for good (r15).
func TestATrimWaitsForNoInstall(t *testing.T) {
	w := newCutWorld(t, 7952, vfs.Lose)
	w.options = func(_ int, o *CatchUpOptions) { o.BelowStarts = time.Hour }
	w.serve()
	if !w.work(1) {
		t.Fatal("dark")
	}
	w.known(4)
	for m, n := range w.nodes {
		r := w.svc[m].current()
		r.trims.o.Exclusive = func(ctx context.Context, fn func() error) error {
			return r.own.Exclusive(ctx, func() error {
				if t.Failed() {
					return fn()
				}
				n.r.mu.Lock() // as of an install that goes on
				unlock := sync.OnceFunc(n.r.mu.Unlock)
				defer unlock()
				stuck := time.AfterFunc(10*time.Second, func() {
					t.Errorf("node %d: a trim waits for the lock of the node", m)
					unlock()
				})
				defer stuck.Stop()
				return fn()
			})
		}
	}
	stopped, gone := w.passes(6)
	for m := range w.nodes {
		if stopped[m] != nil || gone[m][roleA] == 0 || gone[m][roleC] == 0 {
			t.Errorf("node %d trimmed %v: %v", m, gone[m], stopped[m])
		}
	}
}

func TestATrimBelowStartsNeedsTransactions(t *testing.T) {
	starts := &runsConfig{starts: &startsConfig{}}
	for name, c := range map[string]struct {
		o    CatchUpOptions
		runs *runsConfig
	}{
		"no transactions":        {CatchUpOptions{BelowStarts: 1}, nil},
		"no starts":              {CatchUpOptions{BelowStarts: 1}, &runsConfig{}},
		"another trim too":       {CatchUpOptions{BelowStarts: 1, Retention: &CatchUpRetention{}}, starts},
		"a pause of less than 0": {CatchUpOptions{BelowStarts: -1}, starts},
	} {
		if err := c.o.belowStarts(c.runs); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
	for _, runs := range []*runsConfig{nil, starts} {
		if o := (CatchUpOptions{}); o.belowStarts(runs) != nil || o.Retention != nil {
			t.Error("a trim that nobody asked for")
		}
	}
}

// B's pin counts whole instances, as a trim takes them. With instances as large as the pin may be it is full each time that one is, though all nodes
// agree on a start near its end, and B takes no frame until nothing is pinned. JournalRoll is what keeps them small.
func TestThePinOfBIsNotFullWithSmallInstances(t *testing.T) {
	const pin = 192 << 10
	w := newForgetWorldOver(newBelowWorldOver(newCutWorldWith(t, 7951, vfs.Lose, func(c *RoleConfig) {
		c.runs.partnerPin = pin
		c.Journals = NewSharedJournals(c.Journals.(*SharedJournals).backend, segment.OriginLimits{Instance: segment.Limits{Bytes: pin}, Roll: pin / 4})
	}), 10), 0)
	w.writes(4)
	w.open()
	for own := w.svc[roleA].current().own; pinnedBytes(own.OriginSource, 1) < 3*pin; {
		w.writes(3)
	}
	if w.reported(roleB, "takes no further frame") {
		t.Error("B's pin was full")
	}
	for _, in := range w.svc[roleA].current().own.Instances() {
		if in.Bytes > pin/4 {
			t.Errorf("an instance of %d bytes", in.Bytes)
		}
	}
	left := int64(3 * pin)
	for range 20 {
		if w.trims(roleA, roleB, roleC); left < pin {
			break
		}
		w.step2(20)
		left = pinnedBytes(w.copyAt(roleB, roleA), 1)
	}
	if left >= pin {
		t.Errorf("%d bytes are left at B", left)
	}
}

// The room of a report has to hold what the trims leave of three journals, with what may lie behind the agreed start.
func TestWhatATrimLeavesFitsAReport(t *testing.T) {
	const nodes, frame = 3, record.MaxFrame
	if left := nodes * 2 * JournalRoll; diskAhead+left > record.MaxReportWork || JournalRoll < 2*frame {
		t.Fatalf("%d and %d MiB of %d", diskAhead>>20, left>>20, record.MaxReportWork>>20)
	}
}
