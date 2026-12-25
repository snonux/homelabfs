package normalnode

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Independent review of task 9d5, slice 6c3: the permanent ledger.

// More creates than the ledger takes wait at A at once, from both nodes. Exactly as many
// as fit are done, the others cost nothing, and reads go on.
func TestR9d56c3BoundWithAQueue(t *testing.T) {
	for seed := range uint64(6) {
		const limit = 7 // the root has one of the objects
		// A long holder wait: here a slow slot must not turn the queue away (UNAVAILABLE).
		c := newClientWorldLimited(t, 66000+seed, ClientOptions{ReadTimeout: time.Second, HolderWait: 10 * time.Second, Retirement: true}, ledgerLimits(limit))
		var all []*fsapi.Request
		for n := range 12 {
			r, err := c.create([]int{roleB, roleC}[n%2], fmt.Sprint(n))
			if err != nil {
				t.Fatal(err)
			}
			all = append(all, r)
		}
		done := 0
		for n, r := range all {
			switch code := c.code(r); code {
			case fsapi.OK:
				done++
			case fsapi.NoSpace:
			default:
				t.Errorf("seed %d, create %d: %v", seed, n, code)
			}
		}
		c.until("the slots end", c.quiescent)
		if u := c.use(); done != limit-1 || c.published() != limit-1 || u.Objects != limit || u.IDs != limit-1 || u.Percent() != 100 {
			t.Errorf("seed %d: %d done, %d slots, %+v", seed, done, c.published(), u)
		}
		if code := c.done(roleB, fsapi.Command{Operation: fsapi.Getattr, Object: c.rootOf(roleB)}).Code; code != fsapi.OK {
			t.Errorf("seed %d: a read: %v", seed, code)
		}
		c.enters()
	}
}

// The slot that takes the last entry loses its origin at every message in turn, while a
// create of B waits. The slot ends, B gets NoSpace or the entry, never both nodes, and
// the ledger is not over its limit.
func TestR9d56c3LastEntryAndTheOriginGone(t *testing.T) {
	total := messages(t, 66100)
	declined, taken := 0, 0
	for k := int64(1); k <= total; k++ {
		c := newLedgerWorld(t, 66100+uint64(k), 3)
		c.writes(roleB, "one")
		session := c.ac
		c.cutAt(k)
		last, err := c.create(roleC, "last")
		if err != nil {
			t.Fatal(err)
		}
		waits, err := c.create(roleB, "waits")
		if err != nil {
			t.Fatal(err)
		}
		c.net.settle()
		c.away(roleC, session)
		c.net.settle()
		c.net.open(roleA, roleC)
		lost, code := c.code(last), c.code(waits)
		c.until("the slot ends", c.quiescent)
		u := c.use()
		// UNAVAILABLE is the holder rule of slice 2a: turned away behind a slot that is open for long.
		if code != fsapi.NoSpace && code != fsapi.OK && code != fsapi.Unavailable || code == fsapi.OK && lost == fsapi.OK || u.IDs != 2 || u.Objects != 3 {
			t.Errorf("cut %d: C %v, B %v, %+v", k, lost, code, u)
		}
		if code == fsapi.OK {
			taken++
		}
		declined += u.WithoutEffect
		if code := c.done(roleB, fsapi.Command{Operation: fsapi.Create, Parent: c.rootOf(roleB), Name: "more", Mode: 0o644, Flags: clientFlags}).Code; code != fsapi.NoSpace {
			t.Errorf("cut %d: one more: %v", k, code)
		}
		c.enters()
	}
	t.Logf("%d cuts: %d times the last slot was declined, %d times B had the entry", total, declined, taken)
}

// createOf is the CREATE q for another name and object. The document has to say what the
// command says: A denies a plan with other arguments than the request.
func createOf(q record.Request, name string, object fsapi.ObjectID) record.Request {
	internal := *q.Document.Internal
	create := internal.Intent.Arguments.(record.Create)
	create.Name = name
	create.Object = record.ObjectID{Home: record.UUID(object.Home), Allocation: record.UUID(object.Allocation)}
	internal.Intent.Arguments, q.Document.Internal = create, &internal
	return q
}

// The same operation comes to A again: queued twice, from two sessions, while its slot is
// open, after its plan was dropped, after a refusal and after its publication.
func TestR9d56c3OneIDOneEffect(t *testing.T) {
	c := newLedgerWorld(t, 66200, 16)
	c.writes(roleC, "one")
	c.net.settle()
	var wire record.Request
	for _, f := range c.net.sent {
		if m, err := record.DecodeControl(f.Body); err == nil {
			if q, ok := m.Payload.(record.Request); ok {
				wire = q
			}
		}
	}
	cl := c.closureOfA()
	object := cl.view.Claims()[0].Stage.Operations[0].Object
	request := func(n uint64, name string, allocation fsapi.ObjectID, session uint64) sequencer.Request {
		q := sequencer.Request{Wire: createOf(wire, name, allocation), Launch: c.nodes[roleC].launch, Session: id(byte(session)), Cred: fsapi.Cred{}, Allocation: allocation,
			Command: fsapi.Command{Operation: fsapi.Create, Mount: c.authority.Volumes[0].Volume, Parent: c.rootOf(roleC), Name: name, Mode: 0o644, Flags: clientFlags}}
		if n != 0 {
			q.Wire.Operation = id(byte(n))
		}
		return q
	}
	fresh := func(n byte) fsapi.ObjectID { return fsapi.ObjectID{Home: object.Home, Allocation: id(n)} }
	err := cl.serial.Sequence(t.Context(), func(ctx context.Context) error {
		step := func(what string, q sequencer.Request, kind sequencer.EventKind, code fsapi.Errno) {
			t.Helper()
			before := cl.view.Ledger()
			if err := cl.machine.Submit(q); err != nil {
				t.Fatalf("%s: %v", what, err)
			}
			e, err := cl.machine.Step(ctx) // an answer may find no session
			if e.Kind != kind || e.Code != code {
				t.Errorf("%s: kind %d, %v, %v", what, e.Kind, e.Code, err)
			}
			if entered := cl.view.Ledger().IDs - before.IDs; entered != 0 && kind == sequencer.Denied || entered != 1 && kind == sequencer.Granted {
				t.Errorf("%s: %d entries", what, entered)
			}
		}
		step("published", request(0, "again", fresh(150), 1), sequencer.Denied, fsapi.Stale)
		step("another operation, the object of a published one", request(160, "two", object, 1), sequencer.Denied, fsapi.Stale)
		step("refused", request(161, "one", fresh(151), 1), sequencer.Denied, fsapi.Exists)

		// Withdrawn from the queue, and with its session.
		q := request(161, "two", fresh(151), 2)
		if err := cl.machine.Submit(q); err != nil {
			t.Fatal(err)
		}
		if err := cl.machine.Submit(request(161, "two", fresh(151), 3)); !errors.Is(err, fsapi.Exists) {
			t.Errorf("queued twice: %v", err)
		}
		if err := cl.machine.Withdraw(q.Session); err != nil || cl.view.Ledger().IDs != 1 {
			t.Errorf("withdrawn: %v, %+v", err, cl.view.Ledger())
		}
		// Granted once; then neither the queue nor another session takes it.
		step("after all that", q, sequencer.Granted, 0)
		if err := cl.machine.Submit(request(161, "two", fresh(151), 3)); !errors.Is(err, fsapi.Exists) {
			t.Errorf("while its slot is open: %v", err)
		}
		if u := cl.view.Ledger(); u.IDs != 2 || u.Objects != 3 {
			t.Errorf("%+v", u)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A read of A's copy that never ends stops the release alone: both nodes write and read
// until the view is full, and when the disk answers again all slots go.
func TestR9d56c3HungCopyStopsNoWrite(t *testing.T) {
	w := newReleaseWorld(t, 66300)
	w.writes(roleC, "one")
	w.net.settle()
	w.feedAll()
	cl := w.closureOfA()
	holds, reading, answer := cl.copies.holds, make(chan struct{}), make(chan struct{})
	first := true
	cl.copies.holds = func(ctx context.Context, frames []record.NormalRef) error {
		if first { // one release at a time
			first = false
			close(reading)
			<-answer
		}
		return holds(ctx, frames)
	}
	released := make(chan error, 1)
	go func() { released <- cl.releasePublished() }()
	<-reading
	start, n := time.Now(), 0
	for ; ; n++ {
		r, err := w.create([]int{roleB, roleC}[n%2], fmt.Sprint("beside ", n))
		if err != nil {
			t.Fatal(err)
		}
		if code := w.code(r); code == fsapi.NoSpace {
			break
		} else if code != fsapi.OK {
			t.Fatalf("write %d: %v", n, code)
		}
	}
	if n < 30 || len(w.held()) != n+1 {
		t.Errorf("%d writes beside the hung disk, %d slots held", n, len(w.held()))
	}
	t.Logf("%d writes in %v until the view was full", n, time.Since(start).Round(time.Millisecond))
	w.net.settle()
	w.feedAll()
	close(answer)
	if err := <-released; err != nil {
		t.Error(err)
	}
	w.releases("the rest", false)
}

// For ad5 and 6e: a grant after the checkpoint whose effect must still be applied. An ID
// that is entered as retired, or an object entered without its operation, makes the view
// refuse that very candidate; entered as reserved, with its operation, it goes through.
func TestR9d56c3EnteredGrantCanStillBeApplied(t *testing.T) {
	c := newLedgerWorld(t, 66400, 16)
	disk := newStoreDisk(t, vfs.Config{})
	p := c.producerAt(roleA, disk, 1)
	c.writes(roleC, "one")
	c.mustPass(p)
	c.writes(roleC, "two") // after the checkpoint
	later := c.claims()[1]
	object := later.Stage.Operations[0].Object
	at := c.chain(disk.Simulator)[0]
	for _, enter := range []struct {
		what  string
		state uint8
		claim fsapi.UUID
		want  error
	}{
		{"nothing", 0, fsapi.UUID{}, nil},
		{"reserved, with its operation", 1, later.Stage.Claim, nil},
		{"retired, with its operation", 3, later.Stage.Claim, fsapi.Stale},
		{"reserved, the object alone", 1, fsapi.UUID{}, fsapi.Stale},
	} {
		whole := at.whole
		if enter.state > 0 {
			whole.State.Identities = append(whole.State.Identities[:len(whole.State.Identities):len(whole.State.Identities)], logicalview.RecoveryIdentity{ID: later.Stage.Claim, State: enter.state})
			whole.State.Used = append(whole.State.Used[:len(whole.State.Used):len(whole.State.Used)], object)
			if enter.claim.Valid() {
				whole.State.Allocations = append(whole.State.Allocations[:len(whole.State.Allocations):len(whole.State.Allocations)], logicalview.RecoveryAllocation{Object: object, Claim: enter.claim})
			}
		}
		view, err := whole.Restore(t.Context(), logicalview.Config{Authority: c.authority, Baseline: []storage.Snapshot{at.files}, Budget: viewBudget(t), Verifier: allowChecks{}, Limits: ledgerLimits(16)}, nil)
		if err != nil {
			t.Fatalf("%s: %v", enter.what, err)
		}
		if _, err = view.Stage(t.Context(), later.Stage); !errors.Is(err, enter.want) {
			t.Errorf("%s: the candidate: %v, want %v", enter.what, err, enter.want)
		}
	}
}
