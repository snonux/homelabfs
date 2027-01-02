package normalnode

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/replication/origin"
)

// Review of W1 (39bdbd8ca), my own attacks: the status of runs at the admin socket and the watch
// of A's own slot on a node without the client path. A test that shows a finding logs it with
// FINDING, and says "cured" once it no longer occurs.

// w1Plain is lookOpenSlot as a node without the client path really is: its origin does not resume.
func w1Plain(t *testing.T, seed uint64) (r *runWorld, w ownAsk) {
	t.Helper()
	for cut := 0; cut < 64; cut++ {
		r = newRunWorldWith(t, seed, func(_ int, c *RoleConfig) { withRunRights(c) })
		r.ready()
		r.cutAfter(cut)
		w = r.asks("own")
		h, open := r.closure().machine.Holder()
		if open && !r.closure().machine.RunSlot() && h.Launch == r.nodes[roleA].launch && w.status().State != origin.Replied {
			return r, w
		}
	}
	t.Fatal("no cut leaves an own slot open")
	return nil, w
}

func w1Say(a *Replication) string {
	s := a.adminTransactions()
	if s == nil {
		return "nothing"
	}
	out := ""
	if s.PartnerWait != nil {
		out += fmt.Sprintf("partner_wait %+v ", *s.PartnerWait)
	}
	if s.Restart != "" {
		out += "restart " + s.Restart
	}
	return out
}

// Without the client path the origin does not resume. Once its session with B ended with the slot
// open, it stays gated: B is well and has room, sessions come and go, and the slot stays open.
func TestW1AnOriginThatDoesNotResumeAndTheWaitThatEndsByItself(t *testing.T) {
	r, w := w1Plain(t, 243)
	a := r.nodes[roleA].r
	if a.resumes() {
		t.Fatal("the origin resumes")
	}
	at := time.Unix(1700000000, 0)
	look := func(after time.Duration) { a.lookAtOwnSlot(func() time.Time { return at.Add(after) }) }
	look(0)
	r.net.lose.set(nil) // B is well from here on
	for range 4 {
		r.reopen()
	}
	look(time.Hour)
	_, open := r.closure().machine.Holder()
	o, err := a.Origin()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("open %v, the write %v, the origin %v", open, w.status().State, o.Blocked())
	t.Logf("A says %s", w1Say(a))
	s := a.adminTransactions()
	switch {
	case !open:
		t.Log("the slot ended: no finding")
	case s.PartnerWait != nil && s.Restart == "" && !strings.Contains(s.PartnerWait.Needs, "only a new authority ends it"):
		t.Error("FINDING: nothing but a new authority ends this slot, and the status says that the wait ends by itself once B has room")
	default:
		t.Log("cured")
	}
}

// The stop of a right between the two halves of one reply. adminTransactions must not name both.
func TestW1TheReplyBesideAStop(t *testing.T) {
	both, silent := 0, 0
	for i := range 12 {
		r, _ := lookOpenSlot(t, 244)
		a := r.nodes[roleA].r
		at := time.Unix(1700000000, 0)
		_ = lookAt(t, r, at)
		if lookAt(t, r, at.Add(slotHolderWait)) == nil {
			t.Fatal("no wait")
		}
		var wg sync.WaitGroup
		done := make(chan struct{})
		wg.Go(func() { // the only one that counts, until wg.Wait
			for {
				select {
				case <-done:
					return
				default:
				}
				if s := a.adminTransactions(); s.PartnerWait != nil && s.Restart != "" {
					both++
					return
				}
			}
		})
		time.Sleep(time.Duration(i) * 50 * time.Microsecond)
		stopAll(t, a, fence.SequencerGate)
		time.Sleep(2 * time.Millisecond)
		close(done)
		wg.Wait()
		r.net.settle()
		// The sweep of the stopped A stops its origin, and runs for itself: on a loaded machine it was later than this look once.
		says := func() bool { s := a.adminTransactions(); return s.PartnerWait != nil || s.Restart != "" }
		for end := time.Now().Add(gcWait); !says(); time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				silent++
				break
			}
		}
	}
	if both != 0 || silent != 0 {
		t.Error("both waits in one reply, or none behind the stop")
	}
	t.Logf("both in one reply: %d of 12; silent after the stop: %d of 12", both, silent)
}

// Each order of the stop of one right and the end of the session with B, with an own slot open.
func TestW1StopsAndTheSessionWithB(t *testing.T) {
	for _, kind := range []fence.Kind{fence.SequencerGate, fence.OriginChoice} {
		for _, first := range []string{"stop", "session"} {
			r, w := lookOpenSlot(t, 244)
			a := r.nodes[roleA].r
			at := time.Unix(1700000000, 0)
			_ = lookAt(t, r, at)
			end := func() {
				id := r.net.b.sessions[[2]int{roleA, roleB}]
				a.CloseSession(id)
				r.nodes[roleB].r.CloseSession(id)
				r.net.settle()
			}
			if first == "session" {
				end()
			}
			stopAll(t, a, kind)
			r.net.settle()
			if first == "stop" {
				end()
			}
			r.net.lose.set(nil)
			r.net.open(roleA, roleB)
			r.net.settle()
			_ = lookAt(t, r, at.Add(time.Hour))
			time.Sleep(20 * time.Millisecond) // watchRights
			_, open := r.closure().machine.Holder()
			o, err := a.Origin()
			if err != nil {
				t.Fatal(err)
			}
			s := a.adminTransactions()
			t.Logf("right %v stopped, %s first: open %v, write %v, origin %v: %s", kind, first, open, w.status().State, o.Blocked(), w1Say(a))
			if open && s.PartnerWait == nil && s.Restart == "" {
				t.Error("FINDING: silent for good")
			}
			if open && s.PartnerWait != nil && s.Restart == "" {
				t.Error("FINDING: names the partner, but a right is gone")
			}
			if s.PartnerWait != nil && s.Restart != "" {
				t.Errorf("both")
			}
		}
	}
}

// The floor closes the authority, and nobody calls Stop: Admit refuses and Stopped stays open
// (fence.Participant.Stopped). With the client path the next look sweeps A and stops its own origin;
// lookAtOwnSlot did not, and neither PartnerWait nor RestartWait spoke (cured: it sweeps too).
func TestW1AFloorThatClosesTheAuthority(t *testing.T) {
	for _, clientPath := range []bool{true, false} {
		var floor toggleFloor
		var r *runWorld
		var w ownAsk
		found := false
		for cut := 0; cut < 64 && !found; cut++ {
			r = newRunWorldWith(t, 244, func(_ int, c *RoleConfig) { c.planner = resumingPlanner; runRights(c, w1Floor{&floor}) })
			r.readyChecked()
			r.cutAfter(cut)
			w = r.asks("own")
			h, open := r.closure().machine.Holder()
			found = open && h.Launch == r.nodes[roleA].launch && w.status().State != origin.Replied
		}
		a := r.nodes[roleA].r
		at := time.Unix(1700000000, 0)
		look := func(after time.Duration) {
			now := func() time.Time { return at.Add(after) }
			if clientPath {
				_ = a.checkSlotHolder(now, time.Hour)
				return
			}
			a.lookAtOwnSlot(now)
		}
		look(0)
		look(slotHolderWait)
		if a.PartnerWait() == nil {
			t.Fatal("no wait before")
		}
		floor.closed.Store(true)
		for i := range 5 {
			look(time.Hour + time.Duration(i)*time.Second)
			time.Sleep(5 * time.Millisecond)
		}
		_, open := r.closure().machine.Holder()
		s := a.adminTransactions()
		t.Logf("looks of the client path %v: open %v, partner %v, restart %q", clientPath, open, s.PartnerWait, s.Restart)
		if open && s.PartnerWait == nil && s.Restart == "" {
			t.Error("FINDING: a floor that closed the authority leaves an A without the client path silent for good")
		}
	}
}

type w1Floor struct{ *toggleFloor }

func (f w1Floor) Promise(context.Context, record.NormalAuthority, record.TransitionPromise, promise.GrantReader) (promise.Result, error) {
	return promise.Result{}, errors.New("no promise here")
}

// B's launch is gone for good (its node was started again: another launch, no roles under this
// authority). Part 8 of the transactions, item 5: "its own slot stays open until a new authority".
// This is an A with resuming origins, as with the client path.
func TestW1ThePartnerNeverReturns(t *testing.T) {
	r, _ := lookOpenSlot(t, 243)
	a := r.nodes[roleA].r
	at := time.Unix(1700000000, 0)
	_ = lookAt(t, r, at)
	a.CloseSession(r.net.b.sessions[[2]int{roleA, roleB}])
	r.net.settle()
	_ = lookAt(t, r, at.Add(24*time.Hour))
	s := a.adminTransactions()
	if s.PartnerWait == nil {
		t.Fatalf("A says %s", w1Say(a))
	}
	if !strings.Contains(s.PartnerWait.Needs, "if that node was started again") {
		t.Errorf("FINDING: with B's launch gone A says %q, why %q, restart %q", s.PartnerWait.Needs, s.PartnerWait.Why, s.Restart)
	}
}

// The note of a slot that ended since, and an origin gated then: how long is RestartWait false?
func TestW1RestartWaitOverAnOldNote(t *testing.T) {
	r, w := lookOpenSlot(t, 243)
	a := r.nodes[roleA].r
	a.lookAtOwnSlot(time.Now)
	r.net.lose.set(nil)
	r.reopen()
	if !effect(w.status()) {
		t.Fatal("no effect")
	}
	o, err := a.Origin()
	if err != nil {
		t.Fatal(err)
	}
	o.Stop(errInjected)
	if _, open := r.closure().machine.Holder(); open {
		t.Fatal("open")
	}
	t.Logf("no slot is open, before the next look: %v", a.RestartWait())
	a.lookAtOwnSlot(time.Now)
	if err := a.RestartWait(); err != nil {
		t.Fatalf("after the look: %v", err)
	}
}

// The status takes no stream lock, and Close of the watch waits for one that holds it.
func TestW1TheStreamLockIsHeld(t *testing.T) {
	r, _ := lookOpenSlot(t, 243)
	a := r.nodes[roleA].r
	in, out := make(chan struct{}), make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() { _ = r.closure().serial.quiet(func() error { close(in); <-out; return nil }) })
	<-in
	watch := startOwnSlotWatch(a, time.Now, time.Millisecond)
	time.Sleep(20 * time.Millisecond)
	said := make(chan struct{})
	go func() { a.adminTransactions(); close(said) }()
	select {
	case <-said:
	case <-time.After(5 * time.Second):
		t.Error("FINDING: the status waits for a step of A")
	}
	closed := make(chan struct{})
	go func() { _ = watch.Close(); close(closed) }()
	select {
	case <-closed:
		t.Log("Close does not wait")
	case <-time.After(100 * time.Millisecond):
		t.Log("Close of the watch waits for the holder of the stream lock")
	}
	close(out)
	wg.Wait()
	<-closed
}

// Under -race: the watch at every node, the status, own writes, writes of C, sessions that end,
// an install again and a stop, at once. What the writes do is as without a watch.
func TestW1TheWatchBesideEverything(t *testing.T) {
	r := newRunWorldWith(t, 181, func(_ int, c *RoleConfig) { c.planner = resumingPlanner; withRunRights(c) })
	r.readyChecked()
	ctx, stop := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	for _, n := range r.nodes {
		w := startOwnSlotWatch(n.r, time.Now, 50*time.Microsecond)
		wg.Go(func() {
			for ctx.Err() == nil {
				if s := n.r.adminTransactions(); s == nil {
					t.Error("a node with runs says nothing")
					return
				}
				_ = n.r.PartnerWait()
				time.Sleep(20 * time.Microsecond)
			}
			_ = w.Close()
		})
	}
	for i := range 12 {
		name := fmt.Sprintf("own %d", i)
		if err := r.published(r.asks(name), name); err != nil {
			t.Fatal(err)
		}
		r.create(fmt.Sprintf("c %d", i))
		switch i % 4 {
		case 1:
			r.reopen()
		case 3:
			r.installAgain(t)
		}
	}
	stopAll(t, r.nodes[roleA].r, ofA...)
	r.net.settle()
	stop()
	wg.Wait()
	for i := range 12 {
		if !r.shows(fmt.Sprintf("own %d", i)) || !r.shows(fmt.Sprintf("c %d", i)) {
			t.Errorf("write %d is not shown", i)
		}
	}
	r.carriersWell()
}

// The longest texts that the reply can hold without a list, with the longest that RestartWait
// says: sweepWait has the foreign error at its end, which the author's largestTransactions lacks.
func TestW1TheLargestReplyWithoutAList(t *testing.T) {
	at := time.Now().UTC().Format(time.RFC3339)
	for name, text := range map[string]string{"control": "\x01", "no UTF-8": "\xff", "plain": "x"} {
		long := strings.Repeat(text, 4096)
		x := cutText(long)
		sweep := fmt.Errorf("WAITING(sequencer-gate): the sweep of the stopped A failed, so what waited there without a grant may wait on: %w: %w", errors.New(long), fsapi.Unavailable)
		three := long[:300] + "..."
		id := strings.Repeat("x", 36)
		lag := admin.ReplicationLag{Stopped: x, Ledger: &admin.Ledger{State: id, IDs: math.MaxInt, Objects: math.MaxInt, Limit: math.MaxInt},
			Retention:  &admin.Retention{Refused: []string{}, Streams: []admin.RetentionStream{}, Archive: &admin.ArchiveRoom{State: "TOO_SMALL", Free: math.MaxUint64, Total: math.MaxUint64, Limit: math.MaxUint64, Floor: math.MaxUint64, Asked: at, Error: x, Refused: x}},
			Retirement: &admin.Retirement{State: id, CopiesRead: at, LastPass: x, Kept: x},
			Etcd:       &admin.EtcdWatch{State: "UNREADABLE", Since: at, Checked: at, Authority: "NOT_INSTALLED", AuthoritySince: at, AuthorityRead: at, Named: strings.Repeat("x", 64), Epoch: math.MaxUint64},
			Takeover:   &admin.Takeover{Restart: (&restartWait{id: record.TxnID{}}).Error(), Stopped: &admin.HeldAlso{Reason: HeldUnanswered, Error: x, Needs: needsOf(HeldUnanswered, "", "A", nil)}, Attempts: []admin.TakeoverAttempt{}},
		}
		size := func() (n int) {
			for lo, hi := 0, 64<<10; lo < hi; { // how much more fits
				mid := (lo + hi + 1) / 2
				l := lag
				l.MarkedUnread = strings.Repeat("y", mid)
				if l.Fits() {
					lo, n = mid, mid
				} else {
					hi = mid - 1
				}
			}
			return n
		}
		before := size()
		lag.Takeover.Controller = &admin.TakeoverController{State: "NEEDS_OPERATOR(controller-restarted)", Attempt: id, Step: "D3", Since: at, Detail: x, Stopped: []string{id, id}, LastError: three, LastErrorAt: at, Directory: id, Command: "takeover-start", CommandSince: at, Needs: strings.Repeat("n", 500)}
		controller := size()
		lag.Transactions = &admin.Transactions{Restart: restartText(sweep)}
		t.Logf("%s: left without transactions %d, with a controller %d, and with the longest restart %d, fits %v", name, before, controller, size(), lag.Fits())
		lag.Takeover.Restart = restartText(sweep) // as AdminTakeover does
		if FitLag(&lag); !lag.Fits() {
			t.Errorf("%s: the longest texts do not fit", name)
		}
	}
}
