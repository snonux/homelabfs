package normalnode

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// The review of 9d5 slice 6c5e: "later" without an end, and an origin that comes back once A
// forgot the frames of its slot.

// L1 of the review. A's copy of B has every frame of B's slots, and a gap after them: B sent a
// later frame and went away for good. The memory role takes no word of a copy with a gap, so it
// keeps B's slot, and the turn keeps every claim. Each pass is a good one. A client hears
// "later" for keptLimit passes and then NoSpace, and the operator hears why from the first
// one on. (Until 6c6 it was "later" for as long as B is away, and nobody was told. The marked
// lines are turned around.)
func TestR9d56c5eLaterWithoutEnd(t *testing.T) {
	w := newRetireWorld(t, 53000, 16)
	file, code := w.full()
	if code != fsapi.Unavailable {
		t.Fatal(code)
	}
	frames := w.copies.journal(roleB)
	last := uint64(len(frames))
	missing, _ := remade(t, frames[last-1], last+1)
	beyond, _ := remade(t, frames[last-1], last+2)
	b := w.nodes[roleB].launch.Node
	if reply, err := w.copies.rcv.Ingest(t.Context(), b, beyond); err != nil || reply.Action != receiver.Hole {
		t.Fatal(reply, err)
	}
	told := 0
	w.p.report = func(err error) {
		if err != nil {
			told++
		}
	}
	claims := len(w.live())
	for n := range 10 { // ten minutes with the daemon's interval
		err, last := w.p.timed(t.Context()), n+1 >= keptLimit
		if (err != nil) != last || last && !errors.Is(err, errKept) {
			t.Fatal(n, err)
		}
		if len(w.live()) != claims {
			t.Fatalf("pass %d made room", n)
		}
		want := fsapi.Unavailable
		if last { // L1
			want = fsapi.NoSpace
		}
		w.refuses(fmt.Sprint("pass ", n), file, want)
		if s := w.nodes[roleA].r.adminRetirement(nil); s.State != "WARNING(claims-kept)" || !strings.Contains(s.Kept, "still holds slot 2") || (s.LastPass != "") != last {
			t.Fatalf("pass %d: the status says %+v", n, s) // L1
		}
	}
	state, _, refused := w.status()
	why := w.nodes[roleA].r.adminRetirement(nil).LastPass
	if state != "WARNING(claims-kept)" || len(refused) != 0 || !strings.Contains(why, "still holds slot 2") || told != 10-keptLimit+1 { // L1
		t.Fatalf("%s, refused %q, last pass %q, %d reports", state, refused, why, told)
	}
	if reply, err := w.copies.rcv.Ingest(t.Context(), b, missing); err != nil || reply.Action != receiver.Appended {
		t.Fatal(reply, err)
	}
	if err := w.p.timed(t.Context()); err != nil {
		t.Fatal(err)
	}
	if s := w.nodes[roleA].r.adminRetirement(nil); s.State != "OK" || s.Kept != "" || s.LastPass != "" {
		t.Fatalf("without the gap the status says %+v", s)
	}
	if code := w.write(file); code != fsapi.OK {
		t.Fatalf("without the gap: %v", code)
	}
}

// C loses its session at each message of its write in turn. While it is away B goes on, and
// passes retire and forget what they can. Then C comes back: its slot ends once, its session
// stays, no DURABLE waits for a frame that never comes, and C writes on.
func TestR9d56c5eOriginReturnsAfterForgetting(t *testing.T) {
	total := messages(t, 53100)
	forgotten := 0
	for k := int64(1); k <= total; k++ {
		w := newRetireWorld(t, 53100+uint64(k), 1)
		w.writes(roleB, "of B before")
		w.writes(roleC, "of C before")
		at := w.lost(w.ac, k)
		r, err := w.create(roleC, "file")
		if err != nil {
			t.Fatal(err)
		}
		<-at
		w.away(roleC, w.ac)
		code := w.code(r)
		w.net.settle()
		w.net.lose.set(nil)
		for n := range 3 { // refused while C's slot is open
			if r, err := w.create(roleB, fmt.Sprint("meanwhile ", n)); err != nil {
				t.Fatal(err)
			} else if code := w.code(r); code != fsapi.OK && code != fsapi.Unavailable {
				t.Fatalf("cut %d: B hears %v", k, code)
			}
		}
		w.net.settle()
		w.copies.feedAll()
		_ = w.p.pass(t.Context()) // no cut while a slot is open
		// C's slot is the third, if it has one.
		if cut, ok := w.closureOfA().published.PublishedAt(3); ok && w.published() > 3 && code == fsapi.IO {
			if bySlot, _ := w.stored(); len(bySlot[cut.Slot.Serial]) == 0 {
				forgotten++
			}
		}
		session := w.net.open(roleA, roleC)
		for range 2 { // and away and back again
			w.net.settle()
			w.away(roleC, session)
			w.net.settle()
			session = w.net.open(roleA, roleC)
		}
		w.until(fmt.Sprintf("cut %d: nothing is open", k), w.quiescent)
		w.net.settle()
		if !w.nodes[roleA].r.SessionReady(session) {
			t.Fatalf("cut %d: the session died: %v", k, w.net.carriers[roleA].LastError())
		}
		if n := len(w.closureOfA().early.node); n != 0 {
			t.Fatalf("cut %d: a DURABLE waits", k)
		}
		o, err := w.nodes[roleC].r.Origin()
		if err != nil {
			t.Fatal(err)
		}
		w.until(fmt.Sprintf("cut %d: C has nothing in doubt", k), func() bool { return len(o.Unresolved()) == 0 })
		w.writes(roleC, "after")
		w.writes(roleB, "after, of B")
		w.net.settle()
		names := map[string]int{}
		for _, c := range w.everyClaim() {
			if c.Evidence != nil && !c.Evidence.NoEffect {
				names[c.Stage.Operations[0].Entries[0].After.Name]++
			}
		}
		if n := names["file"]; n > 1 || n == 0 && code == fsapi.OK || names["after"] != 1 {
			t.Fatalf("cut %d: %v, slots %v", k, code, names)
		}
		w.copies.feedAll()
		w.mustPass(w.p)
		w.keeps(fmt.Sprintf("cut %d", k))
		w.crashed(w.published())
	}
	if forgotten == 0 {
		t.Fatal("no origin came back to a slot that A forgot")
	}
	t.Logf("%d cuts, %d of them with a slot in doubt whose frames were gone", total, forgotten)
}

// A CREATE that was done hears Stale at a full view, and one with a new ID, for the same name
// or another one, hears what is true of it. With a full ledger too: the ledger is asked first.
func TestR9d56c5eRepeatedCreate(t *testing.T) {
	w := newRetireWorld(t, 53200, 16)
	file, code := w.full()
	if code != fsapi.Unavailable {
		t.Fatal(code)
	}
	var wire record.Request
	for _, f := range w.r9Sent(roleC, roleA) {
		if m, err := record.DecodeControl(f.Body); err == nil {
			if q, ok := m.Payload.(record.Request); ok && wire.Operation == (record.UUID{}) {
				wire = q // the CREATE of "file"
			}
		}
	}
	cl := w.closureOfA()
	again := func(what string, operation fsapi.UUID, name string, code fsapi.Errno) {
		err := cl.serial.Sequence(t.Context(), func(ctx context.Context) error {
			volume := w.authority.Volumes[0].Volume
			object := fsapi.ObjectID{Home: volume, Allocation: operation}
			q := sequencer.Request{Wire: createOf(wire, name, object), Launch: w.nodes[roleC].launch, Session: id(1), Allocation: object,
				Command: fsapi.Command{Operation: fsapi.Create, Mount: volume, Parent: w.rootOf(roleC), Name: name, Mode: 0o644, Flags: clientFlags}}
			q.Wire.Operation = operation
			if err := cl.machine.Submit(q); err != nil {
				return err
			}
			if e, err := cl.machine.Step(ctx); e.Kind != sequencer.Denied || e.Code != code {
				t.Errorf("%s: kind %d, %v, %v; want %v", what, e.Kind, e.Code, err, code)
			}
			return nil
		})
		if err != nil {
			t.Fatal(what, err)
		}
	}
	claims, ledger := len(w.live()), cl.view.Ledger()
	again("the same again", wire.Operation, "file", fsapi.Stale)
	again("the same ID with another name", wire.Operation, "another", fsapi.Stale)
	again("a new ID, the same name", id(162), "file", fsapi.Exists)
	again("a new ID and name", id(163), "another", fsapi.Unavailable)
	w.p.mu.Lock()
	w.p.obs.Err = errInjected
	w.p.mu.Unlock()
	again("the same after a failed pass", wire.Operation, "file", fsapi.Stale)
	again("a new one after a failed pass", id(164), "another", fsapi.NoSpace)
	if len(w.live()) != claims || cl.view.Ledger() != ledger {
		t.Fatal("a refused request left something")
	}
	w.p.mu.Lock()
	w.p.obs.Err = nil
	w.p.mu.Unlock()
	w.mustPass(w.p)
	again("the same after its claim retired", wire.Operation, "file", fsapi.Stale)
	if code := w.write(file); code != fsapi.OK {
		t.Fatal(code)
	}
}

// The reason to answer where the view refuses is that a repeated operation must hear Stale.
// So it does behind a slot that is open for too long as well. (Until 6c6 it heard "later"
// there, from slice 2a on.)
func TestR9d56c5eRepeatBehindALateHolder(t *testing.T) {
	w := newRetireWorld(t, 53300, 16)
	w.writes(roleC, "file")
	var wire record.Request
	for _, f := range w.r9Sent(roleC, roleA) {
		if m, err := record.DecodeControl(f.Body); err == nil {
			if q, ok := m.Payload.(record.Request); ok {
				wire = q
			}
		}
	}
	at := w.lost(w.ac, 4) // C's grant is out, and C goes away
	r, err := w.create(roleC, "holds")
	if err != nil {
		t.Fatal(err)
	}
	<-at
	w.away(roleC, w.ac)
	_ = w.code(r)
	w.net.settle()
	w.net.lose.set(nil)
	cl := w.closureOfA()
	if _, open := cl.machine.Holder(); !open {
		t.Fatal("no slot is open")
	}
	now := time.Now()
	for _, at := range []time.Time{now, now.Add(time.Minute)} {
		if err := cl.checkHolder(clockAt(at), time.Second); err != nil {
			t.Fatal(err)
		}
	}
	err = cl.serial.Sequence(t.Context(), func(ctx context.Context) error {
		e, refused, err := cl.refuseBehind(ctx, sequencer.Request{Wire: wire, Launch: w.nodes[roleC].launch, Session: id(1)})
		if !refused || e.Code != fsapi.Stale {
			t.Errorf("refused %v: %v", refused, e.Code)
		}
		return err
	})
	t.Logf("the finished operation again: refused; C has no session for the answer: %v", err)
}
