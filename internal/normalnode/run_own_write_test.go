package normalnode

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/memory"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// These are the tests of B's ordinary role for A's own writes, part 1
// (docs/spec/Transactions/08-one-order-own-writes.md). No daemon makes a write of A's own
// yet, so the tests carry A's end by hand: the request goes into A's Machine, and the grant
// that the Machine gives is handed to A's own origin. From there on all goes over the
// carrier: the origin sends to B, and B's answers come back to the origin.

// ownWrite is one write of A's own as far as part 1 brings it.
type ownWrite struct {
	operation record.UUID
	grant     record.NormalRef
	origin    *origin.Origin
	err       error // of the origin when it took the grant
	request   sequencer.Request
}

// own begins a write of A's own, the create of name. submitted is false if the Machine or
// the disk refused it before a grant.
func (r *runWorld) own(name string) (w ownWrite, submitted bool) {
	r.t.Helper()
	cl, before := r.closure(), len(r.a.grants)
	q, p := r.net.b.claim(roleA, name)
	q.Document.Internal.Intent = createIntent(p)
	w.operation = q.Operation
	w.request = sequencer.Request{Wire: q, Launch: r.nodes[roleA].launch, Command: p.Command, Cred: p.Cred, Allocation: p.Allocation}
	err := cl.sequence(r.t.Context(), func(ctx context.Context) error {
		if err := cl.machine.Submit(w.request); err != nil {
			return err
		}
		_, err := cl.pump(ctx, q.Operation)
		return err
	})
	if err != nil || len(r.a.grants) != before+1 {
		return w, false
	}
	grant := r.a.grants[before]
	var gerr error
	if w.grant, gerr = record.NormalReference(grant); gerr != nil {
		r.t.Fatal(gerr)
	}
	if err := r.net.b.bind(roleA, grant); err != nil {
		w.err = err
		return w, true
	}
	if w.origin, err = r.nodes[roleA].r.Origin(); err != nil {
		w.err = err
		return w, true
	}
	w.err = w.origin.HandleGrant(r.t.Context(), grant)
	r.net.settle()
	return w, true
}

// state is how far A's origin is with w.
func (w ownWrite) state() origin.State {
	if w.origin == nil {
		return 0
	}
	s, _ := w.origin.Status(w.operation)
	return s.State
}

// partner is B's kept role under the installed authority.
func (r *runWorld) partner() *KeptPartner {
	r.t.Helper()
	b := r.nodes[roleB].r
	p := b.roles.partners.of(b.hash)
	if p == nil {
		r.t.Fatal("B has no roles")
	}
	return p
}

// heldAtB is what B's ordinary role holds for w.
func (r *runWorld) heldAtB(w ownWrite) (memory.Holding, bool) {
	r.t.Helper()
	return r.partner().Writes().Holding(w.grant)
}

// accepted reports that B took w and that the write went the whole way. Until part 2 it
// stopped at B's COMMIT_ACCEPT: A's origin had written its COMMIT, and B held the slot with
// two acceptances. Its rule changed with A's end (part 8, item 6): B's COMMIT_ACCEPT feeds
// A's Machine, so the slot is selected, the origin writes its result, B accepts it, and A
// publishes. Now the origin has its reply and B holds three acceptances.
func (r *runWorld) accepted(w ownWrite) error {
	r.t.Helper()
	h, held := r.heldAtB(w)
	if w.err != nil || w.state() != origin.Replied || !held || h.Outcome != 1 || len(h.Accepted) != 3 {
		return fmt.Errorf("the origin is %v after %v; B holds it %v: %+v; carriers %v, %v", w.state(), w.err, held, h, r.net.carriers[roleA].LastError(), r.net.carriers[roleB].LastError())
	}
	return nil
}

// data collects the DATA frames between A and B from now on: those to B, and B's answers.
func (r *runWorld) data() func() (toB, fromB [][]byte) {
	var mu sync.Mutex
	var to, from [][]byte
	a, b := r.nodes[roleA].launch.Node, r.nodes[roleB].launch.Node
	r.net.lose.set(func(f transport.Frame) bool {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case f.Kind != transport.Data:
		case f.Source == b && f.Destination == a:
			from = append(from, bytes.Clone(f.Body))
		case f.Source == a && f.Destination == b:
			to = append(to, bytes.Clone(f.Body))
		}
		return false
	})
	return func() ([][]byte, [][]byte) {
		mu.Lock()
		defer mu.Unlock()
		return to, from
	}
}

// fragmentOf is A's fragment among frames.
func fragmentOf(t *testing.T, frames [][]byte) []byte {
	t.Helper()
	for _, raw := range frames {
		if ref, err := record.NormalReference(raw); err == nil && ref.Kind == record.NormalFragmentKind {
			return raw
		}
	}
	t.Fatal("A sent B no fragment")
	return nil
}

// B takes a write of A's own: the fragment, the choice, the result and the DURABLE of each.
// Its three answers reach A's origin and no session ends. (Until part 2 it gave two: the
// write stopped at B's COMMIT_ACCEPT.)
func TestBTakesAsOwnWrite(t *testing.T) {
	r := newRunWorld(t, 121)
	r.ready()
	sent := r.data()
	w, ok := r.own("own")
	if !ok {
		t.Fatal("A gave no grant for its own write")
	}
	if err := r.accepted(w); err != nil {
		t.Fatal(err)
	}
	var kinds []uint16
	_, answers := sent()
	for _, raw := range answers {
		ref, err := record.NormalReference(raw)
		if err != nil || ref.Creator != r.nodes[roleB].launch {
			t.Fatalf("B sent a frame of %v: %v", ref.Creator, err)
		}
		kinds = append(kinds, ref.Kind)
	}
	if len(kinds) != 3 || kinds[0] != record.NormalAcceptanceKind || kinds[1] != record.NormalAcceptanceKind || kinds[2] != record.NormalAcceptanceKind {
		t.Fatalf("B answered with kinds %v", kinds)
	}
	r.carriersWell()
}

// An own write of A beside a joined one: a rename of A's runs through B's phase role, then
// A's own write through B's ordinary role, then a write of C, whose M is A. B has one order
// for both of its roles, and takes the slot of the ordinary one behind those of the run.
func TestAnOwnWriteOfABesideAJoinedOneInOneOrder(t *testing.T) {
	r := newRunWorld(t, 122)
	r.ready()
	if out := answered(r, r.rename(1, "one", "two")); out.State != fsapi.Committed {
		t.Fatalf("%+v", out)
	}
	r.net.settle()
	before := r.partner().Known().Last
	w, ok := r.own("own")
	if !ok {
		t.Fatal("A gave no grant for its own write")
	}
	if err := r.accepted(w); err != nil {
		t.Fatal(err)
	}
	h, _ := r.heldAtB(w)
	if before == nil || h.Slot.Serial <= before.Slot.Serial {
		t.Fatalf("B took the slot %d of the own write, and knew the order up to %+v", h.Slot.Serial, before)
	}
	// Until part 2 the slot stayed open at A. Now it is published, and the view has both.
	if r.names() != "two" || !r.shows("own") {
		t.Fatalf("the view shows %q, and the own write %v", r.names(), r.shows("own"))
	}
	r.carriersWell()
}

// A fragment that B has gets the answer that B gave, byte for byte.
func TestBAnswersARepeatOfAsOwnWriteAsBefore(t *testing.T) {
	r := newRunWorld(t, 123)
	r.ready()
	sent := r.data()
	w, ok := r.own("own")
	if err := r.accepted(w); !ok || err != nil {
		t.Fatal(ok, err)
	}
	toB, first := sent()
	if err := r.a.Data(t.Context(), r.nodes[roleB].launch, fragmentOf(t, toB)); err != nil {
		t.Fatal(err)
	}
	r.net.settle()
	_, all := sent()
	if len(first) != 3 || len(all) != 4 || !bytes.Equal(all[3], first[0]) {
		t.Fatalf("%d answers, then %d; the repeat is answered as before: %v", len(first), len(all), len(all) == 4 && bytes.Equal(all[3], first[0]))
	}
	if h, _ := r.heldAtB(w); len(h.Accepted) != 3 {
		t.Fatalf("B holds %d acceptances", len(h.Accepted))
	}
	r.carriersWell()
}

// What is not A's own is not for B's ordinary role: the same fragment on a session with C
// is refused as before, and B holds nothing for it.
func TestBRefusesWhatIsNotAsOwn(t *testing.T) {
	r := newRunWorld(t, 124)
	var mu sync.Mutex
	var foreign []byte
	r.net.lose.set(func(f transport.Frame) bool { // the fragment of C's write in ready
		mu.Lock()
		defer mu.Unlock()
		if ref, err := record.NormalReference(f.Body); f.Kind == transport.Data && err == nil && ref.Kind == record.NormalFragmentKind && ref.Creator == r.nodes[roleC].launch {
			foreign = bytes.Clone(f.Body)
		}
		return false
	})
	r.ready()
	mu.Lock()
	r.net.lose.set(nil)
	mu.Unlock()
	if foreign == nil {
		t.Fatal("C sent no fragment")
	}
	id := r.net.open(roleB, roleC)
	sent := r.data()
	w, ok := r.own("own")
	if err := r.accepted(w); !ok || err != nil {
		t.Fatal(ok, err)
	}
	b := r.nodes[roleB].r
	header := r.net.b.header(roleC, roleB)
	if header.Session != id {
		t.Fatal("no session between B and C")
	}
	toB, _ := sent()
	if err := b.Data(t.Context(), header, fragmentOf(t, toB)); err == nil {
		t.Fatal("B took a frame of A's from C")
	}
	// On A's session, a fragment that C made: A may not hand B what is not of its own stream.
	if err := b.Data(t.Context(), r.net.b.header(roleA, roleB), foreign); !errors.Is(err, fsapi.Permission) {
		t.Fatalf("a fragment of C on A's session: %v", err)
	}
	// A DURABLE of A for a frame of another creator.
	other := w.grant
	other.Creator = r.nodes[roleC].launch
	err := b.Control(t.Context(), record.NormalControl{Header: r.net.b.header(roleA, roleB), Payload: record.Durable{Stream: other.Stream, Through: other.Sequence, Last: other}})
	if !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("a DURABLE of A for a frame that is not A's: %v", err)
	}
	if h, _ := r.heldAtB(w); len(h.Accepted) != 3 {
		t.Fatalf("B holds %d acceptances", len(h.Accepted))
	}
}

// B's ordinary role is kept by the authority for the life of the process: a second install
// of the same authority on B finds it with what it holds.
func TestBsOrdinaryRoleOutlivesAnInstall(t *testing.T) {
	r := newRunWorld(t, 125)
	r.ready()
	w, ok := r.own("own")
	if err := r.accepted(w); !ok || err != nil {
		t.Fatal(ok, err)
	}
	role := r.partner()
	if err := r.nodes[roleB].r.Install(r.authority); err != nil {
		t.Fatal(err)
	}
	r.net.settle()
	r.net.open(roleA, roleB)
	if r.partner() != role {
		t.Fatal("B's roles were made again")
	}
	if h, held := r.heldAtB(w); !held || h.Outcome != 1 || len(h.Accepted) != 3 {
		t.Fatalf("after the install B holds it %v: %+v", held, h)
	}
}

// A B that is lost refuses A's own write: its ordinary role takes no new slot. A's origin
// stays where its fragment is durable, and nothing is answered.
func TestALostBRefusesAsOwnWrite(t *testing.T) {
	r := newRunWorld(t, 126)
	r.ready()
	if _, err := r.nodes[roleB].r.roles.partners.Seal(r.nodes[roleB].r.hash); err != nil {
		t.Fatal(err)
	}
	r.net.settle()
	w, ok := r.own("own")
	if !ok {
		t.Log("A refuses its own write before the grant, for B said that it is lost")
		return
	}
	if _, held := r.heldAtB(w); held || w.state() == origin.Committed {
		t.Fatalf("a lost B took the write: the origin is %v", w.state())
	}
}

// shows reports whether A's view has the entry name in the root.
func (r *runWorld) shows(name string) bool {
	r.t.Helper()
	cl := r.closure()
	o, err := cl.view.Begin(r.t.Context())
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = o.Close() }()
	v := r.authority.Volumes[0].Volume
	c := fsapi.Command{Operation: fsapi.Lookup, Mount: v, Parent: fsapi.ObjectID{Home: v, Allocation: sim.UUID(1, "root")}, Name: name}
	_, err = cl.planner.Observe(r.t.Context(), o, roleOwner, c)
	return err == nil
}

// refusedForAnOwnWrite reports how the install of the successor on A ended behind a power
// cut: nil if it began, and else that it was refused by name for the ordinary write.
func (w *powerWorld) refusedForAnOwnWrite() (refused bool) {
	w.t.Helper()
	w.lineage = append(w.lineage, w.authority)
	err := w.nodes[roleA].r.Install(w.authority)
	w.lineage = w.lineage[:len(w.lineage)-1]
	if err == nil {
		return false
	}
	if !errors.Is(err, fsapi.Unsupported) || !errors.Is(err, ErrEarlierData) || !strings.Contains(err.Error(), "ordinary operation") || !strings.Contains(err.Error(), "no step of an operator changes it") {
		w.t.Fatalf("the successor: %v", err)
	}
	return true
}

// Nothing of an own write counts after a power cut of A, alone or with B, at each sync of A
// and at each message between A and B, and after the whole of what part 1 does. Before A's
// choice is durable the slot is a grant that nobody chose: it has no effect, the successor
// begins, the order goes on with the transactions that were asked for, and the entry of
// the own write is not there. From A's durable choice on the install is refused by name,
// since the recovery does not read an ordinary write yet. Nothing is taken as clean.
func TestNothingOfAnOwnWriteCountsAfterAPowerCut(t *testing.T) {
	for _, both := range []bool{false, true} {
		for _, bySync := range []bool{true, false} {
			t.Run(fmt.Sprintf("B too %v, at a sync %v", both, bySync), func(t *testing.T) {
				t.Parallel()
				began, refused := 0, 0
				for at := 1; ; at++ {
					w := newPowerWorld(t, 127, vfs.Lose)
					if !w.begin() || !w.work(1) {
						t.Fatal("dark")
					}
					if p := w.power[roleA]; bySync {
						p.mu.Lock()
						p.at = p.syncs + at
						p.mu.Unlock()
					} else {
						w.cutAtMessage(at)
					}
					write, granted := w.own("own") // the power may go at any step of it
					cut := w.dark()
					if !cut {
						if err := w.accepted(write); !granted || err != nil {
							t.Fatalf("cut %d: with the power on B did not take the write: %v", at, err)
						}
					}
					w.net.lose.set(nil)
					w.cut(both)
					whole := w.refusedForAnOwnWrite()
					if whole {
						refused++
					} else {
						began++
						w.finish()
						if w.shows("own") {
							t.Fatalf("cut %d: the successor shows the own write, which nobody selected", at)
						}
					}
					if !cut {
						if began == 0 || !whole {
							t.Fatalf("%d successors began and %d were refused; behind the whole write %v: the cuts do not go through an own write, or its choice does not count", began, refused, whole)
						}
						t.Logf("%d cuts: %d successors began, %d were refused, and the one behind the whole write", at-1, began, refused-1)
						return
					}
				}
			})
		}
	}
}

// recoverOwn recovers on A for the successor with the reading of own writes switched on.
func (w *powerWorld) recoverOwn() error {
	w.t.Helper()
	w.lineage = append(w.lineage, w.authority)
	defer func() { w.lineage = w.lineage[:len(w.lineage)-1] }()
	e, err := w.evidence(w.t.Context(), w.authority)
	if err != nil {
		w.t.Fatal(err)
	}
	a := w.nodes[roleA].r.roles
	a.cfg.runs.ownWrites = true
	defer func() { a.cfg.runs.ownWrites = false }()
	_, err = a.recoverRuns(w.t.Context(), a.cfg.Journals.(*SharedJournals).limits, w.authority, e)
	return err
}

// readOwnWrites returns what recoverOwn read: the own writes of A in the order of their
// slots. The successor itself is refused by name as long as it does not install them (slice
// 3a of part 9 of the transactions); began is true if there was none and it would begin.
func (w *powerWorld) readOwnWrites() (own []origintxn.OwnWrite, began bool) {
	w.t.Helper()
	err := w.recoverOwn()
	var read *fsservice.OwnWritesRead
	switch {
	case err == nil:
		return nil, true
	case !errors.As(err, &read) || !errors.Is(err, fsapi.Unsupported) || len(read.Writes) == 0:
		w.t.Fatalf("the recovery with own writes: %v", err)
	}
	return read.Writes, false
}

// X1: an own write was answered, then A and B lose their power, and A's disk cannot be
// read. The choice was in A's journal and in B's RAM, and both are gone: the recovery is
// refused by name (part 9 of the transactions, item 2), and the grant is never taken as
// without effect. With A's disk it reads the write.
func TestAnAnsweredOwnWriteWithoutAsDiskAndBsRAMIsRefusedByName(t *testing.T) {
	w := newPowerWorld(t, 131, vfs.Lose)
	if !w.begin() || !w.work(1) {
		t.Fatal("dark")
	}
	write, granted := w.own("own")
	if err := w.accepted(write); !granted || err != nil {
		t.Fatalf("B did not take the write: %v", err)
	}
	w.cut(true)
	if own, began := w.readOwnWrites(); began || len(own) != 1 || !own[0].Commit {
		t.Fatalf("with A's disk the recovery reads %+v, and a successor would begin: %v", own, began)
	}
	old := w.launches[roleA][0].Node
	w.hide = func(e *runEvidence) {
		e.Disks = slices.DeleteFunc(e.Disks, func(d sealedDisk) bool { return d.Reporter.Node == old })
	}
	err := w.recoverOwn()
	if !errors.Is(err, origintxn.ErrOwnUndecided) || !errors.Is(err, fsapi.Unavailable) || !strings.Contains(err.Error(), "an own write of A may be decided above the copy that is left") {
		t.Fatalf("without A's disk and B's RAM: %v", err)
	}
}

// The recovery reads an own write of A after a power cut of A, alone or with B, at each sync
// of A and at each message between A and B (part 9 of the transactions, item 2). What it
// reads is held against what A's client was answered: a write that was answered with its
// effect is read as chosen COMMIT, under its operation, and never as a grant without
// effect. Before A's choice is durable nothing is read and the successor would begin, as
// without the switch. Without the switch the install is refused as before.
func TestTheRecoveryReadsAnOwnWriteAtEachPowerCut(t *testing.T) {
	for _, both := range []bool{false, true} {
		for _, bySync := range []bool{true, false} {
			t.Run(fmt.Sprintf("B too %v, at a sync %v", both, bySync), func(t *testing.T) {
				t.Parallel()
				read, none, answered := 0, 0, 0
				for at := 1; ; at++ {
					w := newPowerWorld(t, 127, vfs.Lose)
					if !w.begin() || !w.work(1) {
						t.Fatal("dark")
					}
					if p := w.power[roleA]; bySync {
						p.mu.Lock()
						p.at = p.syncs + at
						p.mu.Unlock()
					} else {
						w.cutAtMessage(at)
					}
					write, _ := w.own("own")
					cut := w.dark()
					var told origin.Status
					if write.origin != nil {
						told, _ = write.origin.Status(write.operation)
					}
					w.net.lose.set(nil)
					w.cut(both)
					own, began := w.readOwnWrites()
					effect := told.State == origin.Replied && !told.NoEffect && told.Denied == nil
					switch {
					case began && effect:
						t.Fatalf("cut %d: the client was answered %+v, and the recovery reads no own write", at, told)
					case began:
						none++
					case len(own) != 1 || own[0].Operation != write.operation:
						t.Fatalf("cut %d: the recovery reads %+v for operation %v", at, own, write.operation)
					case effect && (!own[0].Commit || own[0].Result == nil):
						t.Fatalf("cut %d: the client was answered %+v, and the recovery reads %+v", at, told, own[0])
					default:
						read++
					}
					if effect {
						answered++
					}
					if began != !w.refusedForAnOwnWrite() {
						t.Fatalf("cut %d: with the switch a successor would begin: %v, and without it the other", at, began)
					}
					if !cut {
						if none == 0 || read < 2 || answered == 0 {
							t.Fatalf("%d cuts: %d read nothing, %d read the write, %d were answered: the cuts do not go through an own write", at, none, read, answered)
						}
						t.Logf("%d cuts: %d read nothing, %d read the write, %d of them answered", at, none, read, answered)
						return
					}
				}
			})
		}
	}
}
