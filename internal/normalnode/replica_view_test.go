package normalnode

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/viewdigest"
)

// viewWorld has the real catch-up service on each node, over the disk of its own journal.
// Only the transport of the copies is by hand (fed).
type viewWorld struct {
	*clientWorld
	svc  [3]*CatchUp
	read map[[2]int]*segment.OriginCursor // by receiver and creator
	want map[uint64]string                // the digest of A's view at each slot (seen)
	hook []*copyReads                     // of each node
}

// copyReads calls a hook before it opens a file of a copy, and another one before a file of a
// checkpoint, with its name.
type copyReads struct {
	*vfs.Simulator
	reads       hook[func()]
	checkpoints hook[func(name string)]
}

func (d *copyReads) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	if f := d.reads.get(); f != nil && flag == os.O_RDONLY && strings.HasPrefix(name, "replica-v3/") {
		f()
	}
	if f := d.checkpoints.get(); f != nil && flag == os.O_RDONLY && (strings.HasPrefix(name, closurestore.Root+"/") || strings.HasPrefix(name, "replica-gated-v3/")) {
		f(name)
	}
	return d.Simulator.Open(ctx, name, flag, mode)
}

// overDisks makes a world whose nodes have the journals of the daemon, on hooked disks.
func overDisks(t *testing.T, seed uint64, options ClientOptions) (w *clientWorld, disks []*copyReads) {
	t.Helper()
	return overDisksLimited(t, seed, options, simLimits)
}

func overDisksLimited(t *testing.T, seed uint64, options ClientOptions, limits logicalview.Limits) (w *clientWorld, disks []*copyReads) {
	t.Helper()
	return overDisksUnder(t, seed, options, limits, func(*clientWorld) {})
}

func overDisksUnder(t *testing.T, seed uint64, options ClientOptions, limits logicalview.Limits, under func(*clientWorld)) (w *clientWorld, disks []*copyReads) {
	t.Helper()
	w = newClientWorldUnder(t, seed, options, limits, under, func(c *RoleConfig) {
		disks = append(disks, &copyReads{Simulator: c.Journals.(SegmentJournals).Backend.(*vfs.Simulator)})
		c.Journals = NewSharedJournals(disks[len(disks)-1], segment.OriginLimits{Instance: trimLimits.Instance})
	})
	return w, disks
}

func overViews(t *testing.T, w *clientWorld, disks []*copyReads) *viewWorld {
	t.Helper()
	v := &viewWorld{clientWorld: w, hook: disks, read: map[[2]int]*segment.OriginCursor{}, want: map[uint64]string{}}
	for i, n := range w.nodes {
		svc, err := newCatchUp(n.r, w.net.carriers[i], CatchUpOptions{
			Dial: func(context.Context, fsapi.UUID) (*transport.Conn, error) {
				return nil, errors.New("no bulk in this world")
			},
			Interval: time.Millisecond, Space: roomy, Report: func(string, record.UUID, error) {}})
		if err != nil {
			t.Fatal(err)
		}
		svc.cancel = func() {}
		close(svc.done)
		t.Cleanup(func() { _ = svc.Close() })
		v.svc[i] = svc
		v.begins(i)
	}
	return v
}

func (v *viewWorld) begins(i int) {
	v.t.Helper()
	a, _, generation, ok := v.nodes[i].r.installedAt()
	if !ok {
		v.t.Fatal("no authority")
	}
	if err := v.svc[i].begin(v.t.Context(), a, generation); err != nil {
		v.t.Fatal(err)
	}
}

// newViewWorld is a volume to which B and C write.
func newViewWorld(t *testing.T, seed uint64) *viewWorld {
	t.Helper()
	w, disks := overDisks(t, seed, ClientOptions{})
	return overViews(t, w, disks)
}

// labViews is the lab mount with the services of its three nodes.
func labViews(t *testing.T, seed uint64) (*labMountWorld, *viewWorld) {
	t.Helper()
	over, disks := overDisks(t, seed, ClientOptions{Barriers: true, LabMount: true, ReplyTimeout: gcWait})
	w := &labMountWorld{clientWorld: over}
	var errC, errRoot error
	w.mount, errC = w.clients[roleC].LabMount(t.Context())
	w.root, errRoot = w.clients[roleC].Root()
	if err := errors.Join(errC, errRoot); err != nil {
		t.Fatal(err)
	}
	return w, overViews(t, w.clientWorld, disks)
}

// fed brings the copies of node i up to date.
func (v *viewWorld) fed(i int) {
	v.t.Helper()
	for j := range v.nodes {
		if i != j {
			v.fedOf(i, j)
		}
	}
}

// fedOf brings node i's copy of the journal of node j up to date.
func (v *viewWorld) fedOf(i, j int) {
	v.t.Helper()
	v.net.settle()
	at := [2]int{i, j}
	if v.read[at] == nil {
		cur, err := v.svc[j].current().own.Cursor(v.t.Context(), nil)
		if err != nil {
			v.t.Fatal(err)
		}
		v.read[at] = cur
	}
	for {
		frame, _, err := v.read[at].Next(v.t.Context())
		if errors.Is(err, io.EOF) {
			return
		}
		if err == nil {
			_, err = v.svc[i].ingest(v.t.Context(), v.nodes[j].launch.Node, frame)
		}
		if err != nil {
			v.t.Fatal(err)
		}
	}
}

func (v *viewWorld) volume() fsapi.UUID { return v.authority.Volumes[0].Volume }

// seen notes the digest of what A's view shows, and returns its slot.
func (v *viewWorld) seen() uint64 {
	v.t.Helper()
	v.net.settle()
	a := v.closureOfA().view
	cut := *a.Frontiers().Visible
	got, err := viewdigest.Inspect(v.t.Context(), a, v.volume(), cut)
	if err != nil {
		v.t.Fatal(err)
	}
	v.want[cut.Slot.Serial] = got.Digest
	return cut.Slot.Serial
}

// shows wants node i to rebuild slot with A's digest, and to get its whole budget back.
func (v *viewWorld) shows(i int, slot uint64) {
	v.t.Helper()
	s, cut, err := v.svc[i].replicaView(v.t.Context(), slot)
	if err != nil {
		v.t.Fatalf("node %d, slot %d: %v", i, slot, err)
	}
	got, err := viewdigest.Inspect(v.t.Context(), s, v.volume(), cut)
	if err != nil || cut.Slot.Serial != slot || v.want[slot] == "" || got.Digest != v.want[slot] {
		v.t.Fatalf("node %d, slot %d: %+v, %v; A had %s", i, slot, got, err, v.want[slot])
	}
	if _, err := s.Stage(v.t.Context(), logicalview.Stage{}); !errors.Is(err, fsapi.Unsupported) {
		v.t.Fatalf("a rebuilt view takes a write: %v", err)
	}
	if err := s.Close(); err != nil {
		v.t.Fatal(err)
	}
	v.unused(i)
}

// unused wants no rebuild to hold anything.
func (v *viewWorld) unused(i int) {
	v.t.Helper()
	if b := v.svc[i].views.budget; b != nil && b.Usage() != (admission.Usage{}) {
		v.t.Fatalf("node %d: a rebuild keeps %+v", i, b.Usage())
	}
}

func (v *viewWorld) refuses(i int, slot uint64, want error, why string) {
	v.t.Helper()
	s, cut, err := v.svc[i].replicaView(v.t.Context(), slot)
	if s != nil || cut != (record.SelectedRef{}) || !errors.Is(err, want) || !strings.Contains(err.Error(), why) {
		v.t.Fatalf("node %d, slot %d: %v, %+v, %v; want %v (%s)", i, slot, s != nil, cut, err, want, why)
	}
	v.unused(i)
}

// Every node rebuilds each slot of a lab mount from its own disk, with the digest that A's
// view had then: the first one, those in between, and the last, while the volume goes on. B
// only listens, so it hears of the newer slots because it asks.
func TestReplicaViewOfTheLabMount(t *testing.T) {
	w, v := labViews(t, 7601)
	v.seen()
	ok := func(q fsapi.Command) fsapi.ObjectID {
		r := w.ok(q)
		v.seen()
		if r.Attr == nil {
			return fsapi.ObjectID{}
		}
		return r.Attr.Object
	}
	mkdir := func(name string) fsapi.ObjectID {
		return ok(fsapi.Command{Operation: fsapi.Mkdir, Parent: w.root, Name: name, Mode: 0o700})
	}
	dir := mkdir("d")
	f := ok(fsapi.Command{Operation: fsapi.Create, Parent: dir, Name: "a", Mode: 0o644, Flags: clientFlags})
	for i := range 3 {
		ok(fsapi.Command{Operation: fsapi.Write, Object: f, Data: fmt.Appendf(nil, "content %d", i), Offset: int64(5000 * i)})
	}
	for _, i := range []int{roleB, roleC, roleA} {
		v.fed(i)
		before := diskFiles(t, v.svc[i].journals.backend)
		for slot := uint64(1); slot <= 6; slot++ {
			v.shows(i, slot)
		}
		if !maps.Equal(before, diskFiles(t, v.svc[i].journals.backend)) {
			t.Fatalf("node %d: a rebuild changed the disk", i)
		}
	}
	id := uint32(21001)
	ok(fsapi.Command{Operation: fsapi.Setattr, Object: f, Attributes: fsapi.Attributes{UID: &id, GID: &id}})
	ok(fsapi.Command{Operation: fsapi.LinkOp, Object: f, Destination: w.root, DestinationMount: w.root.Home, NewName: "b"})
	ok(fsapi.Command{Operation: fsapi.SymlinkOp, Parent: w.root, Name: "s", Data: []byte("d/a")})
	ok(fsapi.Command{Operation: fsapi.RenameOp, Parent: dir, Name: "a", Destination: w.root, DestinationMount: w.root.Home, NewName: "b2"})
	ok(fsapi.Command{Operation: fsapi.Truncate, Object: f, Size: 3})
	ok(fsapi.Command{Operation: fsapi.Unlink, Parent: w.root, Name: "s"})
	ok(fsapi.Command{Operation: fsapi.Rmdir, Parent: w.root, Name: "d"})
	if r := w.syncDir(); r.Code != fsapi.OK { // a barrier is no slot
		t.Fatal(r.Code)
	}
	for _, i := range []int{roleB, roleC, roleA} {
		v.fed(i)
		for _, slot := range []uint64{13, 1, 9, 4, 12} {
			v.shows(i, slot)
		}
	}
	if w.mount.Failed() {
		t.Fatal("the rebuilds ended the lab run")
	}
}

// The volume of the lab is full: B rebuilds the last write that A takes.
func TestReplicaViewOfAFullVolume(t *testing.T) {
	w, v := labViews(t, 7602)
	f := w.file("file")
	for n := 0; ; n++ {
		if r := w.do(fsapi.Command{Operation: fsapi.Write, Object: f, Data: []byte{byte(n)}}); r.Code == fsapi.NoSpace {
			break
		} else if r.Code != fsapi.OK {
			t.Fatal(r.Code)
		}
	}
	last := v.seen()
	if last < 60 {
		t.Fatalf("full after %d changes", last)
	}
	v.fed(roleB)
	v.shows(roleB, last)
}

// Two writers, and slots without an effect among theirs.
func TestReplicaViewWithDeclines(t *testing.T) {
	v := newViewWorld(t, 7603)
	v.writes(roleB, "one")
	v.seen()
	for range 2 {
		r, resume := v.pausedWrite(roleC)
		o, _ := v.ofC()
		if _, err := o.Cancel(t.Context(), v.lastRequest(roleC).Operation); err != nil {
			t.Fatal(err)
		}
		resume()
		_ = v.code(r)
		v.net.lose.set(nil)
		v.until("the slot ends", v.quiescent)
		v.seen()
	}
	v.writes(roleC, "two")
	v.seen()
	v.writes(roleB, "three")
	v.seen()
	if claims := v.everyClaim(); len(claims) != 5 || !claims[1].Evidence.NoEffect || !claims[2].Evidence.NoEffect {
		t.Fatalf("%d slots, want the second and the third declined", len(claims))
	}
	for i := range v.nodes {
		v.fed(i)
		for slot := uint64(1); slot <= 5; slot++ {
			v.shows(i, slot)
		}
	}
}

// B has all frames of a slot that A selected but does not show, also its certificate. It
// asks A, and refuses.
func TestReplicaViewRefusesWhatIsOnlySelected(t *testing.T) {
	v := newViewWorld(t, 7604)
	v.writes(roleC, "one")
	v.writes(roleC, "two")
	v.seen()
	cl := v.closureOfA()
	read, err := cl.view.Begin(t.Context()) // A cannot publish beside this reader
	if err != nil {
		t.Fatal(err)
	}
	r, err := v.create(roleC, "three")
	if err != nil {
		t.Fatal(err)
	}
	ac := v.ac
	v.until("the publication fails", func() bool { return !v.nodes[roleA].r.SessionReady(ac) })
	v.fed(roleB)
	if s := cl.view.Frontiers().Selected; s == nil || s.Slot.Serial != 3 {
		t.Fatal("slot 3 is not selected")
	} else if _, err := v.svc[roleB].current().receiver.Copy(s.Certificate.Stream); err != nil {
		t.Fatal(err)
	} else if src, _ := v.svc[roleB].current().receiver.Copy(s.Certificate.Stream); src != nil {
		if _, err := src.Read(t.Context(), s.Certificate); err != nil {
			t.Fatal("B does not have the certificate", err)
		}
	}
	v.refuses(roleB, 3, errViewBehind, "A is at 2")
	v.shows(roleB, 2)
	v.refuses(roleA, 3, errViewBehind, "A is at 2") // A's own word is what it shows, too
	if err := read.Close(); err != nil {
		t.Fatal(err)
	}
	v.nodes[roleC].r.CloseSession(ac)
	_ = v.code(r)
}

func TestReplicaViewBehind(t *testing.T) {
	v := newViewWorld(t, 7605)
	v.clients[roleB].timeout = 50 * time.Millisecond // A answers no read before it published
	v.refuses(roleB, 1, fsapi.Unavailable, "A did not say how far it published")
	v.refuses(roleA, 1, errViewBehind, "published none")
	v.refuses(roleB, 0, fsapi.Invalid, "")
	v.clients[roleB].timeout = defaultReadTimeout
	v.writes(roleC, "one")
	v.seen()
	v.refuses(roleB, 1, fsapi.Unavailable, "does not hold frame") // published, but not here yet
	v.fed(roleB)
	v.shows(roleB, 1)
	v.refuses(roleB, 2, errViewBehind, "A is at 1")
	v.writes(roleC, "two")
	v.seen()
	v.fed(roleB)
	v.shows(roleB, 2)
	v.away(roleB, v.sessionOf(roleB))
	v.refuses(roleB, 2, ErrNotReady, "no READY session with A")
}

// B writes, so it hears of each new cut before its copies have the frames. A rebuild that has
// to wait for the copies gets there, though B goes on.
func TestReplicaViewOfANodeThatGoesOnWriting(t *testing.T) {
	v := newViewWorld(t, 7616)
	v.writes(roleB, "one")
	v.seen()
	v.fed(roleB)
	v.writes(roleB, "two")
	v.seen()
	v.refuses(roleB, 1, fsapi.Unavailable, "certificate of slot 2")
	v.fed(roleB)
	v.writes(roleB, "three")
	v.seen()
	v.shows(roleB, 1)
	v.shows(roleB, 2)
	v.refuses(roleB, 3, fsapi.Unavailable, "certificate of slot 3")
	v.fed(roleB)
	v.shows(roleB, 3)
}

func (v *viewWorld) sessionOf(i int) fsapi.UUID {
	v.t.Helper()
	s, ok := v.nodes[i].r.SessionWith(v.authority.Sequencer.Node)
	if !ok {
		v.t.Fatal("no session with A")
	}
	return s
}

// A's reply names a certificate for slot 2 that is not the one in the copy, or none that a
// copy could have.
func TestReplicaViewRefusesAnotherCertificate(t *testing.T) {
	v := newViewWorld(t, 7606)
	for _, name := range []string{"one", "two", "three"} {
		v.writes(roleC, name)
		v.seen()
	}
	v.fed(roleB)
	v.shows(roleB, 3) // the cut that the client path heard is of slot 3
	c := v.clients[roleB]
	real := *c.seen
	for name, change := range map[string]func(*record.SelectedRef){
		"other bytes":   func(s *record.SelectedRef) { s.Certificate.SHA256[0] ^= 1 },
		"another frame": func(s *record.SelectedRef) { s.Certificate = v.everyClaim()[1].Evidence.Selected.Certificate },
	} {
		told := real
		change(&told)
		c.seen = &told
		s, _, err := v.svc[roleB].replicaView(t.Context(), 2)
		if s != nil || err == nil {
			t.Errorf("%s: rebuilt", name)
		}
	}
	c.seen = &real
	v.shows(roleB, 2)
}

// copyFiles are the files of node i's copy of node j's journal that hold the given frame.
func (v *viewWorld) copyFile(i, j int, sequence uint64) string {
	dir := "replica-v3" + strings.TrimPrefix(segment.OriginDirectory(v.svc[j].current().own.Stream()), "origin-v3")
	return fmt.Sprintf("%s/s%020d.hfsn", dir, sequence)
}

// Each frame that a rebuild reads is lost, and then damaged: no digest, and none for the
// slots before it that need it. Frames of later slots do not matter.
func TestReplicaViewRefusesADamagedCopy(t *testing.T) {
	v := newViewWorld(t, 7607)
	for _, name := range []string{"one", "two", "three"} {
		v.writes(roleC, name)
		v.seen()
	}
	v.fed(roleB)
	v.shows(roleB, 3)
	disk := &gcDisk{faultDisk: &faultDisk{Simulator: v.hook[roleB].Simulator}}
	checked := 0
	for _, claim := range v.everyClaim()[1:2] {
		for _, ref := range framesOfClaim(t, v, claim) {
			j := roleA
			if ref.Creator == v.nodes[roleC].launch {
				j = roleC
			}
			checkInstalledDamage(t, disk, v.copyFile(roleB, j, ref.Sequence), func() {
				if s, _, err := v.svc[roleB].replicaView(t.Context(), 2); s != nil || err == nil {
					t.Fatalf("rebuilt slot 2 without %+v", ref.Kind)
				}
				if ref != claim.Evidence.Selected.Certificate { // the way from A's word to slot 1 leads over that one
					v.shows(roleB, 1)
				}
				checked++
			})
		}
	}
	if checked != 2*7 {
		t.Fatalf("%d cases", checked)
	}
	v.shows(roleB, 3)
	if err := v.svc[roleB].current().receiver.NoteDoubt(t.Context()); err != nil {
		t.Fatal(err)
	}
	v.refuses(roleB, 3, fsapi.Unavailable, "lost frames once")
}

// framesOfClaim are the grant, its fragment, the choice, the certificate, the result and the
// three receipts, without the prepared one, which stands or falls with its choice.
func framesOfClaim(t *testing.T, v *viewWorld, c logicalview.Claim) []record.NormalRef {
	t.Helper()
	h, err := newReplicaHistory(t.Context(), v.svc[roleB].current().receiver.Copy, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	decode := func(ref record.NormalRef) any {
		raw, ok := h.Frame(ref)
		if !ok {
			t.Fatal(h.failed)
		}
		f, err := record.DecodeNormal(raw)
		if err != nil {
			t.Fatal(err)
		}
		return f.Payload
	}
	p := decode(c.Evidence.Selected.Certificate).(record.SlotSelection)
	choice := decode(p.Choice).(record.OriginChoice)
	return []record.NormalRef{c.Evidence.Selected.Certificate, p.Grant, choice.Fragment[0], p.Choice, p.Acceptance, c.Evidence.Sources[0].Last, c.Evidence.Acceptances[1]}
}

// B believes in another empty volume than A.
func TestReplicaViewRefusesAForeignBaseline(t *testing.T) {
	v := newViewWorld(t, 7608)
	v.writes(roleC, "one")
	v.seen()
	v.fed(roleB)
	cfg := &v.nodes[roleB].r.roles.cfg
	ours := cfg.Committed
	cfg.Committed = foreignEmpty(t, v)
	v.refuses(roleB, 1, errViewStart, "only A knows the baseline")
	cfg.Committed = EmptyBaseline{Limits: storeLimits, MaxBytes: 1 << 20}
	v.refuses(roleB, 1, errViewStart, "only A knows the baseline")
	cfg.Committed = ours
	v.shows(roleB, 1)

	h, err := newReplicaHistory(t.Context(), v.svc[roleB].current().receiver.Copy, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	through := v.everyClaim()[0].Evidence.Selected
	if _, err := fsservice.GenesisSuffix(record.Hash{1}, through, 8, h); !errors.Is(err, fsapi.Stale) || !strings.Contains(err.Error(), "another baseline") {
		t.Fatal("a chain from another baseline", err)
	}
	v.checksAgainst(h, through, record.Hash{1}, fsapi.Stale)
	v.checksAgainst(h, through, v.closureOfA().machineBaseline(t, v), nil)
}

// forgedResult has another result for one slot than its origin wrote, with a receipt for it.
// Nothing before them names these two frames, so only the checks can find it.
type forgedResult struct {
	*replicaHistory
	slot   uint64
	change func(*record.NormalRecord) // the result
	t      *testing.T
	result record.NormalRef
	frames map[record.NormalRef][]byte
}

func (h *forgedResult) encode(f record.NormalRecord) []byte {
	raw, ref := reviewBootstrapEncode(h.t, f)
	h.frames[ref] = raw
	if ref.Kind == record.NormalResultKind {
		h.result = ref
	}
	return raw
}

func (h *forgedResult) Frame(ref record.NormalRef) ([]byte, bool) {
	if raw, ok := h.frames[ref]; ok {
		return raw, true
	}
	return h.replicaHistory.Frame(ref)
}

func (h *forgedResult) After(ref record.NormalRef, match func(record.NormalRecord) bool) ([]byte, bool) {
	forged := record.NormalRecord{}
	raw, ok := h.replicaHistory.After(ref, func(f record.NormalRecord) bool {
		switch p := f.Payload.(type) {
		case record.NormalResult:
			if p.Selected.Slot.Serial == h.slot {
				h.change(&f)
			}
		case record.MemoryAcceptance:
			if p.Slot.Serial == h.slot && p.Phase == 3 {
				p.Dependencies = slices.Clone(p.Dependencies)
				for i, d := range p.Dependencies {
					if d == p.Target {
						p.Dependencies[i] = h.result
					}
				}
				p.Target = h.result
				f.Payload = p
			}
		}
		forged = f
		return match(f)
	})
	if !ok {
		return nil, false
	}
	if got, err := record.EncodeNormal(forged); err == nil && !bytes.Equal(got, raw) {
		return h.encode(forged), true
	}
	return raw, true
}

// The replay from slot 1 has the checks of the one behind a checkpoint, in slot 1 as in the
// next one: a result that the grant did not fix, which the view's verifier finds, and one at
// a position that is used already, which behind slot 1 only CheckGenesisPublications finds.
func TestReplicaViewRefusesAForgedResult(t *testing.T) {
	v := newViewWorld(t, 7615)
	v.writes(roleC, "one")
	v.writes(roleC, "two")
	v.seen()
	v.fed(roleB)
	r, err := v.svc[roleB].newViewRun(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	baseline, hash, err := r.baseline(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	cut := v.everyClaim()[1].Evidence.Selected
	otherValue := func(f *record.NormalRecord) {
		p := f.Payload.(record.NormalResult)
		p.Value.AcceptedBytes++
		f.Payload = p
	}
	usedPosition := func(f *record.NormalRecord) { f.Sequence-- }
	for _, x := range []struct {
		slot   uint64
		change func(*record.NormalRecord)
		why    string
	}{{0, nil, ""}, {1, otherValue, "result differs"}, {2, otherValue, "result differs"}, {1, usedPosition, "evidence graph"}, {2, usedPosition, "inconsistent publication in slot 2"}} {
		h, err := newReplicaHistory(t.Context(), r.wholeCopy, r.round.own, nil)
		if err != nil {
			t.Fatal(err)
		}
		forged := &forgedResult{replicaHistory: h, slot: x.slot, change: x.change, t: t, frames: map[record.NormalRef][]byte{}}
		s, err := r.replay(t.Context(), cut, baseline, hash, forged)
		if x.slot == 0 { // nothing is forged
			if err != nil || len(forged.frames) != 0 {
				t.Fatal(err)
			}
			closeReplicaView(t, s)
		} else if s != nil || len(forged.frames) != 2 || err == nil || !strings.Contains(err.Error(), x.why) {
			t.Fatalf("slot %d with a forged result: %d frames, %v; want %s", x.slot, len(forged.frames), err, x.why)
		}
		v.unused(roleB)
	}
}

func foreignEmpty(t *testing.T, v *viewWorld) Committed {
	t.Helper()
	return StoreBaseline{Store: roleStore(t, v.authority)}
}

// machineBaseline is the hash that A's grants have.
func (c *closure) machineBaseline(t *testing.T, v *viewWorld) record.Hash {
	t.Helper()
	snapshot, limits, err := EmptyBaseline{Limits: storeLimits, MaxBytes: 1 << 20, Shared: true}.BaselineFor(t.Context(), v.authority)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := baselineHash(snapshot, limits)
	if err != nil {
		t.Fatal(err)
	}
	return hash
}

// checksAgainst replays slot 1 on the right volume with a check for the baseline hash.
func (v *viewWorld) checksAgainst(h fsservice.ReplicaHistory, through record.SelectedRef, hash record.Hash, want error) {
	t := v.t
	t.Helper()
	right := v.closureOfA().machineBaseline(t, v)
	suffix, err := fsservice.GenesisSuffix(right, through, 8, h)
	if err != nil {
		t.Fatal(err)
	}
	check, err := fsservice.CheckGenesisPublications(v.authority, hash, h)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, _, err := EmptyBaseline{Limits: storeLimits, MaxBytes: 1 << 20, Shared: true}.BaselineFor(t.Context(), v.authority)
	if err != nil {
		t.Fatal(err)
	}
	claim, err := suffix.Next(t.Context(), 0, snapshot.Image)
	if err != nil {
		t.Fatal(err)
	}
	if err := check(t.Context(), storage.CopyImage(snapshot.Image), claim); !errors.Is(err, want) {
		t.Fatalf("checked against %x: %v, want %v", hash[:2], err, want)
	}
}

// A journal that a trim or a resync gave another start.
func TestReplicaViewNeedsWholeJournals(t *testing.T) {
	w := newPolicyStepWorld(t, 7613)
	w.mustStep()
	w.fill(12)
	if err := wholeJournal(w.own.OriginSource); err != nil {
		t.Fatal(err)
	}
	basis := w.sameAsAFullScan()[w.nodes[roleB].launch.Node].ref
	w.trims(12)
	if err := wholeJournal(w.own.OriginSource); !errors.Is(err, errViewStart) {
		t.Fatal("a trimmed journal", err)
	}
	other := newPolicyStepWorld(t, 7614)
	next := other.own
	in := segment.ResyncInstall{Through: 9, Policy: basis, Checkpoint: w.current(), TempName: func() string { return "7614" }}
	if done, err := next.InstallResync(t.Context(), in); err != nil || !done {
		t.Fatal(done, err)
	}
	other.c.journals = NewSharedJournals(other.watch, policyLimits)
	other.round(next.Stream().Journal) // the copy opens anew
	next = other.own
	if err := wholeJournal(next.OriginSource); !errors.Is(err, errViewStart) {
		t.Fatal("a journal behind a resync anchor", err)
	}
}

// A slot below the installed checkpoint, and a node with runs.
func TestReplicaViewRefusesAnotherStart(t *testing.T) {
	w := newRebuildWorld(t, 7609)
	w.meets()
	w.catchesUp()
	w.b.roles.cfg.runs = nil
	_, _, generation, _ := w.b.installedAt()
	w.c.round.generation = generation
	if _, _, err := w.c.replicaView(t.Context(), 2); !errors.Is(err, errViewStart) || !strings.Contains(err.Error(), "slot 2 is below the cut of the checkpoint that this node installed, slot 3") {
		t.Fatal("a slot that the installed checkpoint covers", err)
	}
	w.b.roles.cfg.runs = &runsConfig{}
	if _, _, err := w.c.replicaView(t.Context(), 2); !errors.Is(err, errViewStart) || !strings.Contains(err.Error(), "transactions") {
		t.Fatal("a node with runs", err)
	}
}

// A new install in the middle of a rebuild: the service ends its round without waiting for
// more than the frame that is read, and the rebuild fails. So does one that the round
// outlives, at its end.
func TestReplicaViewEndsWithItsAuthority(t *testing.T) {
	v := newViewWorld(t, 7610)
	for _, name := range []string{"one", "two"} {
		v.writes(roleC, name)
		v.seen()
	}
	v.fed(roleB)
	v.shows(roleB, 2)
	c, r := v.svc[roleB], v.nodes[roleB].r

	reading, goOn := make(chan struct{}), make(chan struct{})
	var first sync.Once
	v.hook[roleB].reads.set(func() { first.Do(func() { close(reading); <-goOn }) })
	got := make(chan error, 1)
	go func() { _, _, err := c.replicaView(t.Context(), 2); got <- err }()
	<-reading
	if err := r.Install(v.authority); err != nil { // does not wait for the rebuild at all
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- c.end() }()
	v.until("the round ends", func() bool { return c.current() == nil })
	select {
	case err := <-ended:
		t.Fatal("the round ended while a rebuild still read its copies", err)
	case <-time.After(20 * time.Millisecond):
	}
	close(goOn)
	if err := <-ended; err != nil {
		t.Fatal(err)
	}
	if err := <-got; !errors.Is(err, ErrNotReady) {
		t.Fatal("a rebuild across an install", err)
	}
	v.hook[roleB].reads.set(nil)
	v.unused(roleB)
	v.refuses(roleB, 2, ErrNotReady, "no catch-up round")
	v.begins(roleB)
	v.net.open(roleA, roleB)
	v.shows(roleB, 2)

	once := false
	v.hook[roleB].reads.set(func() {
		if !once {
			once = true
			if err := r.Install(v.authority); err != nil {
				t.Error(err)
			}
		}
	})
	v.refuses(roleB, 2, ErrNotReady, "another authority was installed")
}

// One rebuild at a time: the second one waits, no longer than its context, and there is
// room for one view only.
func TestReplicaViewOneAtATime(t *testing.T) {
	v := newViewWorld(t, 7611)
	v.writes(roleC, "one")
	v.seen()
	v.fed(roleB)
	c := v.svc[roleB]
	c.views.turn.Lock()
	short, end := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer end()
	if _, _, err := c.replicaView(short, 1); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("did not wait for the other one", err)
	}
	c.views.turn.Unlock()

	serving := v.nodes[roleB].r.roles.cfg.Budget.Usage()
	first, _, err := c.replicaView(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if u := v.nodes[roleB].r.roles.cfg.Budget.Usage(); !reflect.DeepEqual(u, serving) {
		t.Fatalf("a rebuild took from the budget of the roles: %+v", u)
	}
	if s, _, err := c.replicaView(t.Context(), 1); s != nil || !errors.Is(err, fsapi.NoSpace) {
		t.Fatal("a second view beside an open one", err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	v.shows(roleB, 1)
	over, stop := context.WithCancel(t.Context())
	stop()
	if s, _, err := c.replicaView(over, 1); s != nil || !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	v.unused(roleB)
}

// Frames arrive and A goes on while rebuilds run.
func TestReplicaViewBesideNewWrites(t *testing.T) {
	v := newViewWorld(t, 7612)
	v.writes(roleC, "zero")
	v.seen()
	v.fed(roleB)
	v.shows(roleB, 1)
	done, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case <-done:
				return
			default:
			}
			s, _, err := v.svc[roleB].replicaView(context.Background(), 1)
			if err != nil {
				t.Error(err)
				return
			}
			if err := s.Close(); err != nil {
				t.Error(err)
			}
		}
	}()
	for i := range 8 {
		v.writes([]int{roleB, roleC}[i%2], fmt.Sprint("file ", i))
		v.fed(roleB)
	}
	close(done)
	<-stopped
	v.shows(roleB, v.seen())
}
