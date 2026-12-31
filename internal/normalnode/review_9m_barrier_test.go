package normalnode

import (
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/transport"
)

// syncWorld9m is a run world whose C has syncs in A's one order.
func syncWorld9m(t *testing.T, seed uint64) *runWorld {
	t.Helper()
	r := newRunWorldUninstalled(t, seed, func(role int, c *RoleConfig) {
		c.barriers, c.barrierLimit, c.snapshotRequests = true, 64, true
		if role == roleA {
			c.Carrier = c.Carrier.(*watchedCarrier).SessionCarrier
		}
	})
	for _, n := range r.nodes {
		n.r.Authorizer().AdmitClientBarriers()
	}
	r.install()
	r.ready()
	return r
}

func (r *runWorld) origin9m() *origin.Origin {
	r.t.Helper()
	o, err := r.nodes[roleC].r.Origin()
	if err != nil {
		r.t.Fatal(err)
	}
	return o
}

func (r *runWorld) sync9m() record.UUID {
	r.t.Helper()
	id, err := newCorrelation()
	if err != nil {
		r.t.Fatal(err)
	}
	if _, err := r.origin9m().SubmitBarrier(r.t.Context(), id, origin.VolumeSync); err != nil {
		r.t.Fatal(err)
	}
	r.net.settle()
	return id
}

func (r *runWorld) state9m(id record.UUID) origin.BarrierState {
	st, _ := r.origin9m().BarrierStatus(id)
	return st.State
}

func (r *runWorld) looks9m(at time.Time) {
	r.t.Helper()
	if err := r.closure().checkHolder(func() time.Time { return at }, slotHolderWait); err != nil {
		r.t.Fatal(err)
	}
	r.net.settle()
}

// C has the cut of a sync, and what it sends of it is lost. All that comes behind is refused for good, and no part of the status says why.
func TestReview9mTheStatusOfAnOpenSync(t *testing.T) {
	r := syncWorld9m(t, 9131)
	c := r.nodes[roleC].launch.Node
	r.net.lose.set(func(f transport.Frame) bool { return f.Source == c && f.Kind == transport.Data })
	id := r.sync9m()
	if !r.closure().syncRoute.issued {
		t.Fatal("no cut")
	}
	run := r.rename(1, "one", "two")
	now := time.Now()
	for n := range 4 {
		r.looks9m(now.Add(time.Duration(n) * slotHolderWait))
		r.closure().runs.service.Advance()
	}
	select {
	case <-run.Done():
	default:
		t.Fatal("the transaction still waits behind the sync")
	}
	out, err := run.Wait(t.Context())
	if err != nil || out.State == fsapi.Committed {
		t.Fatalf("%+v %v", out, err)
	}
	if held := r.closure().machine; held.Quiescent() {
		t.Fatal("nothing holds the closure")
	}
	a := r.nodes[roleA].r
	t.Logf("the answer: %v %v; slot %v, partner %v", out.State, out.Code, a.SlotWait(), a.PartnerWait())
	if a.SlotWait() == nil && a.PartnerWait() == nil {
		t.Error("a sync holds A's order for good, and the status says nothing")
	}
	// EndBarrier is what C's CANCEL does. Then the order goes on.
	r.net.lose.set(nil)
	cl := r.closure()
	if err := cl.serial.quiet(func() error { cl.endSync(r.nodes[roleC].launch, id); return nil }); err != nil {
		t.Fatal(err)
	}
	if out := answered(r, r.rename(1, "one", "two")); out.State != fsapi.Committed || r.names() != "two" {
		t.Fatalf("%+v %s", out, r.names())
	}
}

// A sync comes while a run is open whose B is silent. Either C goes on waiting, or its session ends first. Behind it the run ends, the cut of
// the sync is the end of the run, and the order goes on.
func TestReview9mASyncBehindAnOpenRun(t *testing.T) {
	for _, leaves := range []bool{false, true} {
		r := syncWorld9m(t, 9132)
		cl := r.closure()
		b := r.nodes[roleB].launch.Node
		var held []transport.Frame
		r.net.lose.set(func(f transport.Frame) bool {
			if f.Destination == b && f.Kind == transport.Data {
				held = append(held, f)
				return true
			}
			return false
		})
		run := r.rename(1, "one", "two")
		for range 5 {
			cl.drive(t.Context())
			r.net.settle()
		}
		if h, open := cl.machine.Holder(); !open || !cl.machine.RunSlot() || len(held) == 0 {
			t.Fatal("no open run", h)
		}
		id := r.sync9m()
		if r.state9m(id) != origin.BarrierSubmitted || cl.syncRoute.issued {
			t.Fatal("the sync did not wait")
		}
		if leaves {
			s, _ := r.nodes[roleA].r.SessionWith(r.nodes[roleC].launch.Node)
			r.nodes[roleA].r.CloseSession(s)
			r.nodes[roleC].r.CloseSession(s)
			r.net.settle()
		}
		// B is back: a new session, as the carrier's data were lost on the old one
		r.net.lose.set(nil)
		s, _ := r.nodes[roleA].r.SessionWith(b)
		r.nodes[roleA].r.CloseSession(s)
		r.nodes[roleB].r.CloseSession(s)
		r.net.settle()
		r.net.open(roleA, roleB)
		if out := answered(r, run); out.State != fsapi.Committed {
			t.Fatalf("leaves %v: %+v", leaves, out)
		}
		for range 5 {
			cl.drive(t.Context())
			r.net.settle()
		}
		if leaves {
			if cl.syncRoute.request.Operation.Valid() || !cl.machine.Quiescent() {
				t.Fatal("the sync of a session that ended holds the order")
			}
			r.net.open(roleA, roleC)
		} else {
			if r.state9m(id) != origin.BarrierDone {
				t.Fatalf("the sync behind the run: %v; %v", r.state9m(id), r.net.carriers[roleA].LastError())
			}
			refs := cl.recipient.HeldBarriers()
			raw, _ := cl.recipient.Barrier(refs[len(refs)-1])
			rec, err := record.DecodeNormal(raw)
			if err != nil {
				t.Fatal(err)
			}
			if body := rec.Payload.(record.NormalBarrier); body.Cuts[0].Selected != *cl.machine.Head() {
				t.Errorf("the cut is %+v, the head %+v", body.Cuts[0].Selected.Slot, cl.machine.Head().Slot)
			}
		}
		r.create("three")
		if out := answered(r, r.rename(2, "two", "one")); out.State != fsapi.Committed || r.names() != "one three" {
			t.Fatalf("%+v %s", out, r.names())
		}
		if id := r.sync9m(); r.state9m(id) != origin.BarrierDone {
			t.Fatalf("a last sync: %v", r.state9m(id))
		}
	}
}

// A run without an effect (no such name), and runs with one: the cut of the next sync is what A's order ends with.
func TestReview9mASyncBehindARunWithoutEffect(t *testing.T) {
	r := syncWorld9m(t, 9133)
	cl := r.closure()
	before := cl.machine.Head()
	out := answered(r, r.rename(1, "nobody", "two"))
	t.Logf("%v %v, head %v to %v", out.State, out.Code, before.Slot.Serial, cl.machine.Head().Slot.Serial)
	for n := range 3 {
		id := r.sync9m()
		if r.state9m(id) != origin.BarrierDone {
			t.Fatalf("sync %d: %v, %v", n, r.state9m(id), r.net.carriers[roleA].LastError())
		}
		refs := cl.recipient.HeldBarriers()
		raw, _ := cl.recipient.Barrier(refs[len(refs)-1])
		rec, err := record.DecodeNormal(raw)
		if err != nil {
			t.Fatal(err)
		}
		body := rec.Payload.(record.NormalBarrier)
		if body.Cuts[0].Selected != *cl.machine.Head() {
			t.Errorf("sync %d has another cut than the head", n)
		}
		for _, s := range body.Sources {
			t.Logf("sync %d names %d of %v", n, s.Through, s.Stream.Origin == r.nodes[roleA].launch.Node)
		}
		if out := answered(r, r.rename(uint64(n)+2, "one", "one"+string(rune('a'+n)))); n == 0 && out.State != fsapi.Committed {
			t.Fatalf("%+v", out)
		}
	}
	r.carriersWell()
}

// The wake: into a full channel, without an authority, and with nobody who takes it.
func TestReview9mTheWakeWithoutAnA(t *testing.T) {
	r := syncWorld9m(t, 9134)
	a := r.nodes[roleA].r
	n := &Node{repl: a}
	s, err := n.Transactions()
	if err != nil {
		t.Fatal(err)
	}
	q, err := fsapi.NewSessionRequest(r.session, roleOwner)
	if err != nil {
		t.Fatal(err)
	}
	for range 50 { // nobody watches
		s.RegisterSession(q)
	}
	w := startHolderWatch(a)
	a.mu.Lock()
	was := a.authority
	a.authority = nil
	a.mu.Unlock()
	for range 50 {
		s.RegisterSession(q)
	}
	time.Sleep(10 * time.Millisecond)
	a.mu.Lock()
	a.authority = was
	a.mu.Unlock()
	cl := r.closure()
	cl.runs.service.Close()
	for range 50 {
		s.RegisterSession(q)
	}
	done := make(chan struct{})
	go func() { _ = w.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the watch does not end")
	}
}
