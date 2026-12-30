package normalnode

import (
	"encoding/json"
	"errors"
	"math/rand/v2"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/transport"
)

// Second look at W1 (2bab40b87): the sweep that lookAtOwnSlot starts at an A whose right is gone.

func w1FloorWorld(t *testing.T, seed uint64, floor *toggleFloor) *runWorld {
	t.Helper()
	r := newRunWorldWith(t, seed, func(_ int, c *RoleConfig) { c.planner = resumingPlanner; runRights(c, w1Floor{floor}) })
	r.readyChecked()
	return r
}

// While the right stands no look sweeps, however late the clock is: the origin goes on, and what
// waits behind the open slot is not denied. Once the floor closes, what waits without a grant is
// denied and the open slot stays; more looks then change nothing and send nothing.
func TestW1bTheSweepOnlyWhereTheRightIsGone(t *testing.T) {
	var floor toggleFloor
	var r *runWorld
	var w ownAsk
	for cut, found := 0, false; !found; cut++ {
		if cut == 64 {
			t.Fatal("no cut leaves an own slot open")
		}
		r = w1FloorWorld(t, 244, &floor)
		r.cutAfter(cut)
		w = r.asks("own")
		h, open := r.closure().machine.Holder()
		found = open && h.Launch == r.nodes[roleA].launch && w.status().State != origin.Replied
	}
	a := r.nodes[roleA].r
	behind := r.asks("behind")
	at := time.Unix(1700000000, 0)
	for i := range 50 {
		a.lookAtOwnSlot(func() time.Time { return at.Add(time.Duration(i) * time.Hour) })
	}
	r.net.settle()
	if s := behind.status(); s.Denied != nil || s.Withdrawn || w.origin.Blocked() != nil {
		t.Fatalf("at an A with its right: behind %+v, origin %v", s, w.origin.Blocked())
	}
	before, _ := r.closure().machine.Holder()
	floor.closed.Store(true)
	a.lookAtOwnSlot(time.Now)
	r.net.settle()
	if after, open := r.closure().machine.Holder(); !open || after != before {
		t.Fatalf("the sweep moved the slot: %v, %v", after, open)
	}
	if !errors.Is(w.origin.Blocked(), origin.ErrStopped) || a.RestartWait() == nil || a.PartnerWait() != nil {
		t.Fatalf("origin %v, restart %v, partner %v", w.origin.Blocked(), a.RestartWait(), a.PartnerWait())
	}
	s := behind.status()
	t.Logf("behind: %+v", s)
	var sent atomic.Int64
	r.net.lose.set(func(transport.Frame) bool { sent.Add(1); return false })
	said := a.RestartWait().Error()
	for range 50 {
		a.lookAtOwnSlot(time.Now)
	}
	r.net.settle()
	if n := sent.Load(); n != 0 || a.RestartWait().Error() != said {
		t.Errorf("50 more sweeps sent %d frames; A says %v", n, a.RestartWait())
	}
	r.carriersWell()
}

// Under -race: the floor closes or a right stops while the watch, other sweeps, own writes and
// writes of C are at work, and the authority is installed again or the roles go. All ends.
func TestW1bTheSweepBesideWritesAndTheEnd(t *testing.T) {
	for i := range 12 {
		var floor toggleFloor
		r := w1FloorWorld(t, 300+uint64(i), &floor)
		a := r.nodes[roleA].r
		watch := startOwnSlotWatch(a, time.Now, 20*time.Microsecond)
		o, err := a.Origin()
		if err != nil {
			t.Fatal(err)
		}
		if err := r.published(r.asks("before"), "before"); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		wg.Go(func() {
			time.Sleep(time.Duration(i) * 100 * time.Microsecond)
			if i%2 == 0 {
				floor.closed.Store(true)
				return
			}
			rightOf(t, a, fence.SequencerGate).Stop()
		})
		for range 2 {
			wg.Go(func() {
				for range 50 {
					_ = a.checkSlotHolder(time.Now, time.Hour)
					a.adminTransactions()
				}
			})
		}
		w := r.asks("during")
		wg.Wait()
		await(t, "stop of A's origin", func() bool { return errors.Is(o.Blocked(), origin.ErrStopped) })
		r.net.settle()
		_, open := r.closure().machine.Holder()
		await(t, "word of A", func() bool { return (a.RestartWait() != nil) == open })
		if s := w.status(); s.State == origin.Replied && !s.NoEffect && !r.shows("during") {
			t.Errorf("round %d: answered and not shown: %+v", i, s)
		}
		if i%3 == 0 {
			_ = a.Install(r.authority) // refused or not, it must end
		}
		if i%4 == 1 {
			if err := a.Close(); err != nil {
				t.Logf("close: %v", err)
			}
		}
		closed := make(chan struct{})
		go func() { _ = watch.Close(); close(closed) }()
		select {
		case <-closed:
		case <-time.After(gcWait):
			t.Fatal("the watch does not end")
		}
	}
}

// restartText ends for any text, takes at most its bound in the reply, and leaves short plain ones.
func TestW1bRestartTextIsBounded(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	parts := []string{"\x01", "\xff", "<", "\u2028", "x", "é", "\"", "\\", "😀"}
	for range 3000 {
		var b strings.Builder
		b.WriteString("WAITING(")
		for n := rng.IntN(3000); b.Len() < n; {
			b.WriteString(strings.Repeat(parts[rng.IntN(len(parts))], 1+rng.IntN(200)))
		}
		got := restartText(errors.New(b.String()))
		raw, err := json.Marshal(got)
		if err != nil || len(raw) > adminRestartBytes*4/3 || !strings.HasPrefix(got, "WAITING(") {
			t.Fatalf("%d bytes, %v: %q", len(raw), err, got)
		}
	}
	for _, s := range []string{"", "x", strings.Repeat("x", adminRestartBytes)} {
		if restartText(errors.New(s)) != s {
			t.Errorf("%d plain bytes are cut", len(s))
		}
	}
}
