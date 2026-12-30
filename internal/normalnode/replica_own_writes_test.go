package normalnode

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// Rebuilds of a whole view behind a checkpoint with writes of A's own among the
// publications (task hb5). B's receipts for those are in B's RAM alone. The world has runs
// from its start, so A's producer, the sessions, all frames and all receipts are real. By
// hand: A's client refuses its own calls, so ownWrite submits their requests to A's origin,
// and the copies and the policy get to B as in every rebuildWorld.

// withRuns gives a role of a client world runs, with what the daemon's attach adds to them.
func withRuns(c *RoleConfig) {
	carrier := c.Carrier.(*SessionCarrier)
	carrier.repl.Authorizer().AdmitOneOrder()
	carrier.order = carrier.repl.order.end.Load
	c.Carrier = &grantHolder{SessionCarrier: carrier}
	rolls(c)
	c.room = roomFor(c)
	c.runs = &runsConfig{now: time.Now}
}

// grantHolder is a carrier that can keep back the grants of A to itself.
type grantHolder struct {
	*SessionCarrier
	mu     sync.Mutex
	hold   bool
	grants [][]byte
}

func (c *grantHolder) Grant(ctx context.Context, to record.Launch, frame []byte) error {
	c.mu.Lock()
	kept := c.hold && to == c.repl.local
	if kept {
		c.grants = append(c.grants, slices.Clone(frame))
	}
	c.mu.Unlock()
	if kept {
		return nil
	}
	return c.SessionCarrier.Grant(ctx, to, frame)
}

// holds sets whether grants are kept back, and returns those that were.
func (c *grantHolder) holds(on bool) (kept [][]byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	kept, c.hold, c.grants = c.grants, on, nil
	return kept
}

func newOwnWritesWorld(t *testing.T, seed uint64) *rebuildWorld {
	t.Helper()
	return newRebuildWorld(t, seed, withRuns)
}

// submits asks A's origin for command, in the request that A's client path makes of it, and
// names the object of it.
func (w *rebuildWorld) submits(command fsapi.Command) (o *origin.Origin, id record.UUID, object fsapi.ObjectID) {
	w.t.Helper()
	a := w.nodes[roleA].r
	command.Mount = w.authority.Volumes[0].Volume
	q, object, err := w.clients[roleA].claim(clientCall{request: fsapi.NewRequest(fsapi.Cred{}), command: command}, originStream(w.authority, a.local.Node, a.roles.cfg.Journal), nil)
	if err != nil {
		w.t.Fatal(err)
	}
	if o, err = a.Origin(); err == nil {
		_, err = o.Submit(w.t.Context(), q)
	}
	if err != nil {
		w.t.Fatal(err)
	}
	w.net.settle()
	return o, q.Operation, object
}

// ownWrite is a write of A's own, answered. It returns the object.
func (w *rebuildWorld) ownWrite(command fsapi.Command) fsapi.ObjectID {
	w.t.Helper()
	o, id, object := w.submits(command)
	if out, ok := o.Outcome(id); !ok || out.NoEffect || out.Result.Code != 0 {
		s, _ := o.Status(id)
		w.t.Fatalf("%+v, %+v; carriers %v, %v", out, s, w.net.carriers[roleA].LastError(), w.net.carriers[roleB].LastError())
	}
	return object
}

func (w *rebuildWorld) ownFile(name string) fsapi.ObjectID {
	w.t.Helper()
	return w.ownWrite(fsapi.Command{Operation: fsapi.Create, Parent: w.rootOf(roleA), Name: name, Mode: 0o644, Flags: clientFlags})
}

// ownDeclined is a write of A's own that is cancelled between its request and its grant, so
// that A's origin declines the slot.
func (w *rebuildWorld) ownDeclined(name string) {
	w.t.Helper()
	carrier := w.nodes[roleA].r.roles.cfg.Carrier.(*grantHolder)
	carrier.holds(true)
	o, id, _ := w.submits(fsapi.Command{Operation: fsapi.Create, Parent: w.rootOf(roleA), Name: name, Mode: 0o644, Flags: clientFlags})
	_, err := o.Cancel(w.t.Context(), id)
	kept := carrier.holds(false)
	if err != nil || len(kept) != 1 {
		w.t.Fatal(len(kept), err)
	}
	if err := carrier.Grant(w.t.Context(), w.authority.Sequencer, kept[0]); err != nil {
		w.t.Fatal(err)
	}
	w.net.settle()
	if out, ok := o.Outcome(id); !ok || !out.NoEffect {
		w.t.Fatalf("not declined: %+v", out)
	}
}

// written writes data to object at node i.
func (w *rebuildWorld) written(i int, object fsapi.ObjectID, data string) {
	w.t.Helper()
	if r := w.done(i, fsapi.Command{Operation: fsapi.Write, Object: object, Data: []byte(data)}); r.Code != fsapi.OK {
		w.t.Fatal(r.Code)
	}
}

// ownSlots are the slots of A's own from first on.
func (w *rebuildWorld) ownSlots(first uint64) (serials []uint64) {
	w.t.Helper()
	for _, c := range w.everyClaim() {
		if c.Stage.OriginLaunch == w.authority.Sequencer && c.Stage.Slot.Serial >= first {
			serials = append(serials, c.Stage.Slot.Serial)
		}
	}
	return serials
}

// lets lets B's role release A's own slots through last, by what B's receiver has on B's
// disk, and wants it to hold held of them and to keep the receipts of released.
func (w *rebuildWorld) lets(last uint64, held, released int) {
	w.t.Helper()
	p := w.b.roles.partners.of(w.b.hash)
	w.hosts[roleB].catchUp.Store(w.c)
	upTo := map[record.NormalRef]bool{}
	for _, h := range p.Writes().Retained() {
		frames, err := framesOf(h)
		if err != nil {
			w.t.Fatal(err)
		}
		for _, f := range frames {
			upTo[f] = h.Slot.Serial <= last
		}
	}
	p.releases(func(ctx context.Context, frames []record.NormalRef) error {
		if slices.ContainsFunc(frames, func(f record.NormalRef) bool { return !upTo[f] }) {
			return receiver.ErrNotYet
		}
		return w.hosts[roleB].holds(ctx, frames)
	})
	if mine, err := w.b.releaseOwn(); !mine || err != nil {
		w.t.Fatal(mine, err)
	}
	if h, r := len(p.Writes().Retained()), len(p.receipts.choices); h != held || r != released {
		w.t.Fatalf("B holds %d slots and %d receipts, want %d and %d", h, r, held, released)
	}
}

// B rebuilds the whole view from A's checkpoint and the writes of all three nodes behind it:
// while its role holds A's own slots, when it let some of them go, and when it let all go.
func TestRebuildReplicaWithAsOwnWrites(t *testing.T) {
	w := newOwnWritesWorld(t, 6901)
	w.writes(roleC, "of C")
	mine := w.ownFile("of A")
	w.writes(roleB, "of B")
	theirs := w.file(roleC, "for A")
	w.ownWrite(fsapi.Command{Operation: fsapi.Write, Object: mine, Data: []byte("A in its own file")})
	w.written(roleC, mine, "C")
	w.ownWrite(fsapi.Command{Operation: fsapi.Write, Object: theirs, Data: []byte("A in C's file")})
	w.ownDeclined("never")
	w.written(roleB, theirs, "B")
	w.ownFile("last")
	if got := w.ownSlots(4); !slices.Equal(got, []uint64{5, 8, 10, 11, 13}) {
		t.Fatal("A's own slots", got)
	}
	w.meets()
	w.catchesUp()
	w.lets(0, 5, 0)
	w.rebuilt(4)
	w.lets(8, 3, 2)
	w.rebuilt(4)
	w.lets(13, 0, 5)
	w.rebuilt(4)
}

// The same across a new session of A and B and a restart of C, whose journals are two.
func TestRebuildReplicaWithAsOwnWritesAcrossSessions(t *testing.T) {
	w := newOwnWritesWorld(t, 6902)
	w.ownFile("own1")
	w.writes(roleC, "after1")
	w.meets()
	w.ownFile("own2")
	was := w.restartsC(171)
	w.writes(roleC, "after2")
	w.ownFile("own3")
	w.meets()
	w.catchesUp(was)
	w.rebuilt(4)
	w.lets(9, 0, 3)
	w.rebuilt(4)
}

// A's producer takes a write of A's own into a checkpoint like any other. B rebuilds from
// it, with more of them behind it.
func TestRebuildReplicaFromACheckpointOverAsOwnWrites(t *testing.T) {
	w := newOwnWritesWorld(t, 6903)
	w.ownFile("own1")
	w.writes(roleC, "after1")
	w.ownFile("own2")
	w.net.settle()
	w.copies.feedAll()
	w.again()
	w.mustPass(w.p)
	stopProducer(t, w.p)
	if _, m, err := storeHolder(t.Context(), w.disk, w.authority); err != nil || m.Cut.Slot.Serial != 6 {
		t.Fatal("want a checkpoint over A's own writes", err)
	}
	w.ownFile("own3")
	w.writes(roleB, "after2")
	w.meets()
	w.catchesUp()
	w.rebuilt(7)
	w.lets(8, 0, 3)
	w.rebuilt(7)
}

// refusesClean is refuses, and wants the disk unchanged too.
func (w *rebuildWorld) refusesClean(why string, want error) {
	w.t.Helper()
	before := diskFiles(w.t, w.own)
	w.refuses(why, want)
	if !maps.Equal(before, diskFiles(w.t, w.own)) {
		w.t.Fatal("the refused rebuild changed the disk")
	}
}

// C has the same checkpoint and all journals, but B's receipts are in B's RAM. It rebuilds
// as long as no write of A's own lies behind the checkpoint.
func TestRebuildReplicaOnAThirdNodeWithAsOwnWrites(t *testing.T) {
	for _, own := range []bool{false, true} {
		w := newOwnWritesWorld(t, 6904)
		w.b = w.nodes[roleC].r
		w.writes(roleB, "after1")
		if own {
			w.ownFile("own1")
		}
		w.writes(roleC, "after2")
		w.meets()
		w.catchesUp()
		if !own {
			w.rebuilt(4)
			continue
		}
		w.refusesClean("", fsapi.Unavailable)
	}
}

// A B that lost its receipts refuses: the role is gone, as with its process, or a single
// receipt is.
func TestRebuildReplicaWithoutBsReceipts(t *testing.T) {
	w := newOwnWritesWorld(t, 6905)
	w.writes(roleC, "after1")
	w.ownFile("own1")
	w.writes(roleC, "after2")
	w.ownFile("own2")
	w.meets()
	w.catchesUp()
	w.lets(7, 0, 2)
	p := w.b.roles.partners.of(w.b.hash)
	if len(p.receipts.answers) != 6 {
		t.Fatalf("%d receipts, want 6", len(p.receipts.answers))
	}
	for ref, frame := range maps.Clone(p.receipts.answers) {
		delete(p.receipts.answers, ref)
		view := w.settings()
		none := view.Budget.Usage()
		s, err := w.c.rebuildReplica(t.Context(), view)
		// Which check misses it first depends on what it is the receipt of.
		if s != nil || !errors.Is(err, fsapi.Unavailable) && !errors.Is(err, receiver.ErrCopyUnusable) || view.Budget.Usage() != none {
			t.Fatalf("without the receipt of a frame of kind %d: %v", ref.Kind, err)
		}
		p.receipts.answers[ref] = frame
	}
	w.rebuilt(4)
	delete(w.b.roles.partners.kept, w.b.hash)
	w.refusesClean("", fsapi.Unavailable)
}
