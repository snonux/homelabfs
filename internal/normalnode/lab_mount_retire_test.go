package normalnode

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Task 9d5: the lab mount beside retirement. A sync leaves a frame and a holding at A and
// an operation at C, and all three must go, or the volume ends with them.

// retireMount is a lab mount whose A retires: its producer reads the copies of A's own
// receiver. Nothing runs by itself; round does one of each.
type retireMount struct {
	*labMountWorld
	*retireWorld
}

func newRetireMount(t *testing.T, seed, every uint64) *retireMount {
	t.Helper()
	return newRetireMountWith(t, seed, every, false)
}

// newRetireMountWith is newRetireMount. With back, node C can come back with its data.
func newRetireMountWith(t *testing.T, seed, every uint64, back bool) *retireMount {
	t.Helper()
	var edit []func(*RoleConfig)
	if back {
		edit = append(edit, rolls, withRights)
	}
	limits := ledgerLimits(2000)
	limits.MaxSnapshotBytes = 512 << 10
	c := newClientWorldLimited(t, seed, ClientOptions{ReadTimeout: time.Second, HolderWait: testHolderWait, ReplyTimeout: gcWait, Barriers: true, LabMount: true, Retirement: true, LabRestart: back}, limits, edit...)
	copies := copiesFor(c)
	copies.asInventory()
	w := &retireMount{&labMountWorld{clientWorld: c}, &retireWorld{claimWorld: &claimWorld{clientWorld: c, disk: newStoreDisk(t, vfs.Config{Seed: seed, DataLoss: vfs.Random, NamespaceLoss: vfs.Random})}, copies: copies, every: every}}
	w.p = w.producerAt(roleA, w.disk, every)
	t.Cleanup(func() { stopProducer(t, w.p) })
	w.opensB()
	var err, rootErr error
	w.mount, err = c.clients[roleC].LabMount(t.Context())
	w.root, rootErr = c.clients[roleC].Root()
	if err = errors.Join(err, rootErr); err != nil {
		t.Fatal(err)
	}
	return w
}

// opensB gives A the first frame of B's stream. B takes no change here, but its receiver
// writes there in a daemon, and without any copy of it A publishes no checkpoint.
func (w *retireMount) opensB() {
	t, b := w.retireWorld.t, w.nodes[roleB]
	t.Helper()
	stream := originStream(w.authority, b.launch.Node, w.clients[roleB].repl.roles.cfg.Journal)
	raw, err := record.EncodeNormal(record.NormalRecord{Stream: stream, Sequence: 1, Operation: id(200), Creator: b.launch, Payload: record.OriginOpen{Segment: stream.Journal, MaximumBytes: 1 << 20}})
	if err == nil {
		_, err = w.copies.rcv.Ingest(t.Context(), b.launch.Node, raw)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// round is what A's catch-up and producer do beside the clients.
func (w *retireMount) round() error {
	w.net.settle()
	return errors.Join(w.copies.feed(roleC, nil), w.closureOfA().releasePublished(), w.p.pass(w.retireWorld.t.Context()))
}

func (w *retireMount) writesSynced(f fsapi.ObjectID, data string) {
	t := w.retireWorld.t
	t.Helper()
	w.ok(fsapi.Command{Operation: fsapi.Write, Object: f, Data: []byte(data)})
	w.ok(fsapi.Command{Operation: fsapi.Sync, Object: f, Durability: fsapi.FileDurability})
}

// syncFrames are the syncs whose frames A's FrameStore has.
func (w *retireMount) syncFrames() (n int) {
	for _, ref := range w.closureOfA().frames.Refs() {
		if ref.Kind == record.NormalBarrierKind {
			n++
		}
	}
	return n
}

// 300 changes, each with its own sync, through a view with room for 63. What A and C hold of
// the syncs does not grow, every file is right, and every acknowledged change is on two disks
// after a power cut.
func TestLabMountBeyondItsView(t *testing.T) {
	w := newRetireMount(t, 90301, 16)
	files, want := []fsapi.ObjectID{}, map[fsapi.ObjectID]string{}
	for i := range 5 {
		files = append(files, w.file(fmt.Sprint("file ", i)))
	}
	var kept, frames, claims int
	for n := range 294 {
		f, data := files[n%5], fmt.Sprintf("write %03d", n)
		w.writesSynced(f, data)
		want[f] = data
		if n%8 == 7 {
			if err := w.round(); err != nil {
				t.Fatalf("change %d: %v", n, err)
			}
		}
		if held := w.clients[roleC].syncs.Load(); held > 1 {
			t.Fatalf("change %d: C keeps %d syncs", n, held)
		}
		kept, frames, claims = max(kept, len(w.closureOfA().recipient.HeldBarriers())), max(frames, w.syncFrames()), max(claims, len(w.live()))
	}
	if w.published() != 300 || w.mount.Failed() || kept > 9 || frames > 40 || claims >= 63 {
		t.Fatalf("slot %d, failed %t; at most %d syncs, %d of their frames, %d claims", w.published(), w.mount.Failed(), kept, frames, claims)
	}
	for f, data := range want {
		if r := w.ok(fsapi.Command{Operation: fsapi.Read, Object: f, Size: 64}); string(r.Data) != data {
			t.Fatalf("%q, want %q", r.Data, data)
		}
	}
	if err := w.round(); err != nil {
		t.Fatal(err)
	}
	w.lastHolds(want)
	w.crashed(300)
}

// A gives a sync up on the word of its own disk alone: not while its copy ends before the
// sync, and not on the word of another node.
func TestSyncStaysUntilACopies(t *testing.T) {
	w := newRetireMount(t, 90302, 1)
	f := w.file("file")
	w.writesSynced(f, "one")
	w.net.settle()
	cl := w.closureOfA()
	held := cl.recipient.HeldBarriers()
	if len(held) != 1 {
		t.Fatalf("A holds %d syncs", len(held))
	}
	before := held[0]
	frames := w.copies.journal(roleC)
	last, err := record.NormalReference(frames[before.Sequence-2])
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(w.copies.feed(roleC, &last), cl.releasePublished()); err != nil {
		t.Fatal(err)
	}
	if got := cl.recipient.HeldBarriers(); !slices.Equal(got, held) || len(w.held()) != 0 {
		t.Fatalf("a copy that ends before the sync: %d syncs and slots %v held", len(got), w.held())
	}
	if err := w.p.pass(t.Context()); err == nil || w.syncFrames() != 1 || len(w.live()) == 0 {
		t.Fatalf("a checkpoint without the sync that its cut rests on: %v; %d frames of syncs", err, w.syncFrames())
	}
	other := record.SourceCoverage{Stream: before.Stream, Holder: w.nodes[roleB].launch, Through: before.Sequence, Last: before}
	if err := cl.recipient.ReleaseBarrier(before, other); !errors.Is(err, fsapi.Permission) {
		t.Fatalf("on the word of B: %v", err)
	}
	if err := errors.Join(w.copies.feed(roleC, nil), cl.releasePublished()); err != nil || len(cl.recipient.HeldBarriers()) != 0 {
		t.Fatalf("after the copy: %v", err)
	}
}

// Without any release the limit on syncs still holds at A: a full view refuses the change
// first, so no sync that a mount sends is ever refused, which would end the run.
func TestLabMountFullViewComesBeforeTheSyncs(t *testing.T) {
	w := newRetireMount(t, 90303, 1000) // no checkpoint gets due
	f := w.file("file")
	n := 0
	for ; ; n++ {
		r := w.do(fsapi.Command{Operation: fsapi.Write, Object: f, Data: []byte{byte(n)}})
		if r.Code != fsapi.OK {
			if r.Code != fsapi.Unavailable && r.Code != fsapi.NoSpace {
				t.Fatalf("change %d: %v", n, r.Code)
			}
			break
		}
		if s := w.syncDir(); s.Code != fsapi.OK {
			t.Fatalf("sync %d: %v", n, s.Code)
		}
	}
	if n < 55 || w.mount.Failed() {
		t.Fatalf("full after %d changes, failed %t", n, w.mount.Failed())
	}
	w.p = func() *checkpointer { stopProducer(t, w.p); return w.producerAt(roleA, w.disk, 1) }()
	if err := w.round(); err != nil {
		t.Fatal(err)
	}
	w.writesSynced(f, "after")
}

// A change that comes to a full view waits for the pass that is due, and has one effect. On a busy machine the pass can
// take longer than the change waits. Then it is asked again, as the kernel does.
func TestLabMountWaitsForRoom(t *testing.T) {
	w := newRetireMount(t, 90304, 16)
	f := w.file("file")
	for n := w.published(); n < 63; n++ {
		w.writesSynced(f, fmt.Sprint(n))
	}
	done := make(chan fsapi.Result, 1)
	go func() {
		q := fsapi.Command{Operation: fsapi.Write, Mount: w.root.Home, Object: f, Data: []byte("waited")}
		for end := time.Now().Add(2 * time.Minute); ; {
			began := time.Now()
			r := w.mount.call(t.Context(), fsapi.Cred{}, q)
			if r.Code != fsapi.Unavailable || time.Since(began) < mountRoomWait || time.Now().After(end) {
				done <- r
				return
			}
		}
	}()
	select {
	case r := <-done:
		t.Fatalf("a full view: %v", r.Code)
	case <-time.After(300 * time.Millisecond):
	}
	began := time.Now()
	if err := w.round(); err != nil {
		t.Fatal(err)
	}
	t.Log("the pass took", time.Since(began))
	if r := <-done; r.Code != fsapi.OK || w.published() != 64 {
		t.Fatalf("%v at slot %d", r.Code, w.published())
	}
	if r := w.ok(fsapi.Command{Operation: fsapi.Read, Object: f, Size: 64}); string(r.Data) != "waited" {
		t.Fatalf("%q", r.Data)
	}
}

// What excludes what. A node that comes back needs every frame of the run at A, or the floor
// that retirement gives it (return_floor.go).
func TestLabMountRetirementOptions(t *testing.T) {
	for name, o := range map[string]ClientOptions{
		"checkpoints without retirement": {Barriers: true, LabMount: true, ReplyTimeout: time.Second, Checkpoints: &ClientCheckpoints{}},
		"a restart without retirement":   {Barriers: true, LabMount: true, LabRestart: true, ReplyTimeout: time.Second, Checkpoints: &ClientCheckpoints{}},
		"numbered requests":              {Barriers: true, LabMount: true, Numbered: true, ReplyTimeout: time.Second, Retirement: true},
	} {
		n := &Node{repl: &Replication{}}
		if _, err := n.prepareClient(ReplicationConfig{OrderedReplica: true, Roles: &RoleConfig{Limits: simLimits}, Carrier: &CarrierOptions{}, Client: &o}); err == nil {
			t.Errorf("%s is accepted", name)
		}
	}
}
