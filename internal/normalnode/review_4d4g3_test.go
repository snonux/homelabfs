package normalnode

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/replication/origin"
)

// Review of r15 4d-4g, F1 and G1 (r15-one-order-4d4g3, 709cdafc), my own attacks. Report:
// REVIEW-r15-4d4g.md, part 2d.

// lookAfterStop is what the test saw of A behind a stop.
type lookAfterStop struct {
	open, named, waits bool
	state              origin.State
}

// A stop of A in the middle of an own write, behind each number of frames between A and B:
// first only the right as the sequencer, then a new session and a second install, then
// the right to choose. The session that the stopped A keeps is asked at each step:
//   - it lives, and no carrier has an error;
//   - B holds at most the one slot, and nothing that waits grows with a new session, an
//     install or a repeat;
//   - behind both stops the one who waits at A's origin hears of the stop, and A names
//     the slot exactly if the Machine has one open that is A's own.
//
// What A says with only the sequencer's right stopped is logged: the finding K1 if a slot
// is open, a client waits and A names nothing.
func TestLook4d4g3AStopASessionAndANewStop(t *testing.T) {
	seen := map[lookAfterStop]int{}
	for cut := 0; ; cut++ {
		r := newRunWorldWith(t, 200, func(_ int, c *RoleConfig) { c.planner = resumingPlanner; withRunRights(c) })
		r.readyChecked()
		_, lost := r.cutAfter(cut)
		w := r.asks("own")
		wasLost := lost()
		r.net.lose.set(nil)
		a, cl, p := r.nodes[roleA].r, r.closure(), r.partner()
		room := func(when string) {
			t.Helper()
			if n := len(p.Writes().Retained()); n > 1 {
				t.Fatalf("cut %d, %s: B holds %d slots", cut, when, n)
			}
			p.mu.Lock()
			frames, early := len(p.writes.frames), len(p.writes.early)
			p.mu.Unlock()
			if frames > 3 || early > ownWaiting {
				t.Fatalf("cut %d, %s: at B %d frames and %d early ones wait", cut, when, frames, early)
			}
			r.carriersWell()
		}
		look := func() (lookAfterStop, error) {
			t.Helper()
			if err := cl.checkHolder(time.Now, time.Hour); err != nil {
				t.Fatalf("cut %d: the sweep: %v", cut, err)
			}
			_, open := cl.machine.Holder()
			err := a.RestartWait()
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
			defer cancel()
			_, werr := w.origin.Wait(ctx, w.operation)
			return lookAfterStop{open && !cl.machine.RunSlot(), err != nil, errors.Is(werr, context.DeadlineExceeded), w.status().State}, werr
		}
		stopAll(t, a, fence.SequencerGate)
		r.net.settle()
		session := r.net.b.sessions[[2]int{roleA, roleB}]
		if !r.sessionReady(session) {
			t.Fatalf("cut %d: the session with B ended behind the stop: %v, %v", cut, r.net.carriers[roleA].LastError(), r.net.carriers[roleB].LastError())
		}
		room("behind the stop of the sequencer")
		one, _ := look()
		one.state = 0
		seen[one]++
		// A return: a new session, and an install of the same authority, which keeps the stop.
		r.reopen()
		room("on a new session")
		r.installAgain(t)
		room("behind a second install")
		if rightOf(t, a, fence.SequencerGate).Stopped() == nil {
			t.Fatal("no right")
		}
		select {
		case <-rightOf(t, a, fence.SequencerGate).Stopped():
		default:
			t.Fatalf("cut %d: an install gave a stopped A its right back", cut)
		}
		again, _ := look()
		again.state = 0
		if again != one {
			t.Fatalf("cut %d: behind a new session and an install a stopped A says %+v, before %+v", cut, again, one)
		}
		// A new stop: the right to choose.
		stopAll(t, a, fence.OriginChoice)
		r.reopen()
		room("behind both stops")
		both, werr := look()
		switch {
		case both.waits:
			t.Fatalf("cut %d: behind both stops the one at A's origin waits on (%v)", cut, both.state)
		case both.state != origin.Replied && !errors.Is(werr, origin.ErrStopped) && w.status().Denied == nil && !w.status().Withdrawn:
			t.Fatalf("cut %d: the one at A's origin hears %v for a write that is %+v", cut, werr, w.status())
		case both.open != both.named:
			t.Fatalf("cut %d: behind both stops a slot of A's own is open: %v, and A names one: %v (%v)", cut, both.open, both.named, a.RestartWait())
		}
		if r.shows("own") != (w.status().State == origin.Replied && !w.status().NoEffect) && w.status().State == origin.Replied {
			t.Fatalf("cut %d: the write is %+v and shown %v", cut, w.status(), r.shows("own"))
		}
		if wasLost == 0 {
			break
		}
	}
	for k, n := range seen {
		t.Logf("only the sequencer stopped, %d cuts: a slot of A's own is open %v, A names it %v, the client waits on %v", n, k.open, k.named, k.waits)
		if k.open && k.waits && !k.named {
			t.Logf("K1: behind a stop of the sequencer alone a client waits behind an open slot, and nothing names it until the right to choose is stopped too")
		}
	}
}

// Many releases at once over three slots, with a seal, D4 and repeats of A's results between
// them. Whatever the order: D4 says lost each time; each slot is in the role or in the
// receipts and not in both or neither; the seal gives each choice once, and a second seal
// gives the same frames; behind the seal nothing changes any more.
func TestLook4d4g3ReleasesASealAndD4AtOnce(t *testing.T) {
	var inside func()
	r := lookReleaseWorld(t, 201, &inside)
	b, p := r.nodes[roleB].r, r.partner()
	var grants []record.NormalRef
	var results [][]byte
	for i := range 3 {
		sent := r.data()
		w := r.asks(fmt.Sprintf("own%d", i))
		if err := r.published(w, fmt.Sprintf("own%d", i)); err != nil {
			t.Fatal(err)
		}
		toB, _ := sent()
		results = append(results, framesToB(t, toB)[2])
		grants = append(grants, *w.status().Grant)
	}
	ledger := partnerLedger{streamLedger{b.roles.cfg.Journals.(*SharedJournals), r.authority, b.local.Node, b.roles.cfg.Journal}, &b.roles.partners}
	header := r.net.b.header(roleA, roleB)
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	var first [][]byte
	for i := range 12 {
		wg.Go(func() {
			for range i % 3 {
				runtime.Gosched()
			}
			switch {
			case i == 5:
				sealed, err := b.roles.partners.Seal(b.hash)
				first = sealed
				errs <- err
			case i%4 == 2:
				_, ram, err := ledger.Preserve(context.Background())
				if err == nil && ram != participant.RAMLost {
					err = fmt.Errorf("D4 says RAM %v", ram)
				}
				errs <- err
			case i%4 == 3:
				// before the seal B answers as before; behind it B refuses by name
				if err := b.Data(context.Background(), header, results[i%3]); err != nil && !errors.Is(err, errSealed) {
					errs <- err
					return
				}
				errs <- nil
			default:
				_, err := b.releaseOwn()
				errs <- err
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	type place struct{ held, receipt bool }
	places := func() (out []place) {
		for _, g := range grants {
			_, held := p.Writes().Holding(g)
			p.lock.Lock()
			_, receipt := p.receipts.choices[g]
			p.lock.Unlock()
			out = append(out, place{held, receipt})
		}
		return out
	}
	behind := places()
	for i, at := range behind {
		if at.held == at.receipt {
			t.Fatalf("slot %d: in the role %v, in the receipts %v", i, at.held, at.receipt)
		}
	}
	if _, err := b.releaseOwn(); err != nil { // behind the seal: nothing goes
		t.Fatal(err)
	}
	if now := places(); fmt.Sprint(now) != fmt.Sprint(behind) {
		t.Fatalf("behind the seal a release moved a slot: %v, before %v", now, behind)
	}
	second, err := b.roles.partners.Seal(b.hash)
	if err != nil {
		t.Fatal(err)
	}
	if len(second) != len(first) {
		t.Fatalf("a second seal gives %d frames, the first %d", len(second), len(first))
	}
	choices := map[record.NormalRef]int{} // of A's own writes, by their grant
	for _, f := range first {
		n, m := 0, 0
		for _, g := range first {
			if bytes.Equal(f, g) {
				n++
			}
		}
		for _, g := range second {
			if bytes.Equal(f, g) {
				m++
			}
		}
		if n != 1 || m != 1 {
			t.Fatalf("a frame is %d times in the seal and %d times in the second", n, m)
		}
		if rec, err := record.DecodeNormal(f); err == nil {
			if c, ok := rec.Payload.(record.OriginChoice); ok {
				choices[c.Grant]++
			}
		}
	}
	for i, g := range grants {
		if choices[g] != 1 {
			t.Fatalf("the seal gives the choice of slot %d %d times; places %v", i, choices[g], behind)
		}
	}
}

// The sweep of a stopped A and RestartWait at once, with B's acceptance coming in: the note
// of the open slot is read and written from three sides (-race).
func TestLook4d4g3TheSweepOfAStoppedAAtOnce(t *testing.T) {
	r := newRunWorldWith(t, 202, func(_ int, c *RoleConfig) { withRunRights(c) })
	r.ready()
	w, frame := r.heldAcceptance(t, acceptedChoice)
	a, cl := r.nodes[roleA].r, r.closure()
	header := r.net.b.header(roleB, roleA)
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for i := range 12 {
		wg.Go(func() {
			switch i % 4 {
			case 0:
				errs <- cl.checkHolder(time.Now, time.Hour)
			case 1:
				var wait *ownWait
				if err := a.RestartWait(); err != nil && !errors.As(err, &wait) {
					errs <- err
					return
				}
				errs <- nil
			case 2:
				errs <- a.Data(context.Background(), header, frame)
			default:
				if i == 3 {
					rightOf(t, a, fence.SequencerGate).Stop()
					rightOf(t, a, fence.OriginChoice).Stop()
				}
				errs <- nil
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	stopAll(t, a, ofA...)
	r.net.settle()
	if err := cl.checkHolder(time.Now, time.Hour); err != nil {
		t.Fatal(err)
	}
	_, open := cl.machine.Holder()
	if err := a.RestartWait(); open != (err != nil) {
		t.Fatalf("a slot is open: %v; A says %v; the write is %+v", open, err, w.status())
	}
	r.carriersWell()
}
