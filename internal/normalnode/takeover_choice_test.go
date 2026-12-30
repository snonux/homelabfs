package normalnode

// L1 to M4 at two real nodes (task ad5, T11): A's disk is gone, and B and C choose, write their recovery and build the view, each
// from its own disk. The controller here is takeover.Courier; internal/recovery/takeover has the steps.

import (
	"context"
	"crypto/sha256"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/resolved"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// choosing are B and C of a world behind S5.
type choosing struct {
	*pairOf
	w     *lastWorld
	nodes [2]*reported
	q     record.ReportChoice
}

// copied is A's journal as catch-up copied it to B while A lived: up to the frame behind which half of the selections are, and at
// least one is not the last frame. n is 0 if A selected nothing: then there is no takeover (D1).
func (w *lastWorld) copied() (a *reported, n int, last record.NormalRef) {
	w.t.Helper()
	w.journals[roleA].Crash()
	a = newReported(w.t, w.authority, w.journals[roleA], w.nodes[roleA].launch)
	frames := a.frames()
	slices.Reverse(frames)
	var all []record.NormalRef
	for _, raw := range frames {
		ref, err := record.NormalReference(raw)
		if err != nil {
			w.t.Fatal(err)
		}
		if ref.Kind == record.NormalSelectionKind && int(ref.Sequence) < len(frames) {
			all = append(all, ref)
		}
	}
	if len(all) == 0 {
		return a, 0, last
	}
	if last = all[len(all)/2]; w.whole {
		last = all[len(all)-1]
	}
	return a, int(last.Sequence), last
}

// chooses brings b and c behind S5, under a promise of its own. ok is false if A selected nothing. begin, if there is one, can
// start a node otherwise.
func (w *lastWorld) chooses(b, c *reported, attempt byte, begin ...func(*choosing)) (x *choosing, ok bool) {
	w.t.Helper()
	promise := attemptOver(w.t, w.authority)
	a, n, last := w.copied()
	if n == 0 {
		return nil, false
	}
	promise.Exclusions[0] = last
	promise.Transition, promise.Epoch, promise.Term = id(attempt), promise.Epoch+uint64(attempt), promise.Term+uint64(attempt)
	b.promise, c.promise = promise, promise
	x = &choosing{pairOf: pairOfNodes(w.t, b, c), w: w, nodes: [2]*reported{b, c}}
	for _, f := range begin {
		f(x)
	}
	for _, n := range x.pairOf.nodes {
		x.serves(n)
	}
	x.copiesOf(a, b, n)
	if _, err := x.exchange(b, c); err != nil {
		w.t.Fatal(err)
	}
	x.givesUpA(w.authority)
	x.again()
	return x, true
}

// serves gives a launch the settings of the world.
func (x *choosing) serves(n *nodeReport) { n.settings = settingsOf(x.w.nodes[roleA].r.roles.cfg) }

// again is S5 and what the controller hands to both.
func (x *choosing) again() {
	x.t.Helper()
	b, c := x.nodes[0], x.nodes[1]
	agreed, err := x.agrees(b, c)
	if err != nil {
		x.t.Fatal(err)
	}
	next, err := resolved.Successor(x.w.authority, x.promise, id(222), [2]record.Launch{x.self(b), x.self(c)}, []record.Hash{{7}})
	if err != nil {
		x.t.Fatal(err)
	}
	x.q = record.ReportChoice{Survey: agreed, Successor: next}
}

func (x *choosing) at(i int) *nodeReport { return x.pairOf.nodes[x.nodes[i].starts[0].Node] }

func (x *choosing) says(what uint8, i int) (record.ReportChosen, error) {
	return x.courier().Choice(x.t.Context(), what, x.self(x.nodes[i]), x.q)
}

// selects is L1 and L2.
func (x *choosing) selects() error {
	x.t.Helper()
	x.q.Agreed = nil
	atB, err := x.says(record.ReportSelect, 0)
	if err != nil {
		return err
	}
	atC, err := x.says(record.ReportSelect, 1)
	if err != nil {
		return err
	}
	if atB != atC {
		x.t.Fatalf("B says %+v\nC says %+v", atB, atC)
	}
	x.q.Agreed = &atB
	return nil
}

// toM4 is L1 to M4.
func (x *choosing) toM4() error {
	if err := x.selects(); err != nil {
		return err
	}
	for _, what := range []uint8{record.ReportRecover, record.ReportView} {
		for i := range 2 {
			if _, err := x.says(what, i); err != nil {
				return err
			}
		}
	}
	return nil
}

// recoveries are those on the disk of node i, by the epoch of the successor, with their payloads.
func (x *choosing) recoveries(i int) map[uint64][][]byte {
	x.t.Helper()
	out := map[uint64][][]byte{}
	for _, raw := range x.nodes[i].frames() {
		f, err := record.DecodeNormal(raw)
		if err != nil {
			x.t.Fatal(err)
		}
		if r, ok := f.Payload.(record.NormalRecovery); ok {
			payload, err := record.EncodeNormalRecovery(&r)
			if err != nil {
				x.t.Fatal(err)
			}
			out[r.Authority.Volumes[0].Epoch] = append(out[r.Authority.Volumes[0].Epoch], payload)
		}
	}
	return out
}

// holds wants one recovery of this attempt at both nodes, the same, whose every frame is on both disks, and every write that a
// client was told of in the view that both said.
func (x *choosing) holds() {
	x.t.Helper()
	epoch := x.q.Successor.Volumes[0].Epoch
	b, c := x.recoveries(0)[epoch], x.recoveries(1)[epoch]
	if len(b) != 1 || len(c) != 1 || string(b[0]) != string(c[0]) || sha256.Sum256(b[0]) != x.q.Agreed.Recovery {
		x.t.Fatalf("%d recoveries at B, %d at C", len(b), len(c))
	}
	for i := range 2 {
		v, _ := x.w.view(x.at(i), x.promise, x.q.Survey)
		if history, ledger := v.Parts(); history != x.q.Agreed.History || ledger != x.q.Agreed.Ledger {
			x.t.Fatalf("node %d has another view than it said", i)
		}
		x.w.tells(contents(v.Inherited().Files))
	}
}

// Two clients write while A dies at any point, then all lose their power. B and C make the same recovery and the same view, with
// every write that a client was told of. The next attempt, over disks that have a recovery of the one before, does so too.
func TestBothNodesChooseTheSame(t *testing.T) {
	ran, slots := 0, uint64(0)
	for seed := range uint64(9) {
		w := newLastWorld(t, 900+seed)
		w.diesAt(int64(seed * 43)) // 0 is never
		w.works(6)
		b, c := w.reported()
		x, ok := w.chooses(b, c, 1)
		if !ok {
			continue
		}
		if err := x.toM4(); err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		x.holds()
		before := len(b.frames()) + len(c.frames())
		if err := x.toM4(); err != nil {
			t.Fatalf("seed %d, a repeat: %v", seed, err)
		}
		if n := len(b.frames()) + len(c.frames()); n != before {
			t.Fatalf("seed %d: a repeat wrote %d frames", seed, n-before)
		}
		ran, slots = ran+1, slots+x.q.Agreed.Through
		b.crash()
		c.crash()
		first := *x.q.Agreed
		if x, ok = w.chooses(b, c, 2); !ok {
			t.Fatal("the certificate is gone")
		}
		if err := x.toM4(); err != nil {
			t.Fatalf("seed %d, the next attempt: %v", seed, err)
		}
		x.holds()
		if x.q.Agreed.History != first.History || x.q.Agreed.Cut == (record.Hash{}) || x.q.Agreed.Recovery == first.Recovery || len(x.recoveries(0)) != 2 {
			t.Fatalf("seed %d: the next attempt has another history, or the same recovery", seed)
		}
	}
	t.Logf("%d worlds, %d slots", ran, slots)
	if ran < 6 || slots < 30 {
		t.Fatal("too few")
	}
}

// aWorld is one in which A lived to the end, with everything of it copied.
func aWorld(t *testing.T, seed uint64, begin ...func(*choosing)) *choosing {
	t.Helper()
	w := newLastWorld(t, seed)
	w.works(4)
	b, c := w.reported()
	x, ok := w.chooses(b, c, 1, begin...)
	if !ok {
		t.Fatal("A selected nothing")
	}
	return x
}

// The power of one node goes at each of its syncs of L1 to M4. The attempt is over; the next one, with the next launch, comes to
// M4, no write is lost, and what the first one left is in nobody's way.
func TestThePowerGoesInTheChoice(t *testing.T) {
	for victim := range 2 {
		for at := 1; ; at++ {
			gone := &power{}
			x := aWorld(t, 950, func(x *choosing) {
				n := x.nodes[victim]
				gone.Simulator = n.disk
				x.pairOf.nodes[n.starts[0].Node] = n.launch(func(d *vfs.Simulator) segment.Backend {
					if d == n.disk {
						return gone
					}
					return d
				})
			})
			gone.at = gone.syncs + at
			err := x.toM4()
			if err == nil {
				if at < 2 {
					t.Fatal("no sync at all")
				}
				t.Logf("node %d: %d syncs", victim, at-1)
				break
			}
			if takeover.WaitReason(err) == "" {
				t.Fatalf("node %d, sync %d: an end and no wait: %v", victim, at, err)
			}
			for _, n := range x.nodes {
				n.crash()
			}
			next, ok := x.w.chooses(x.nodes[0], x.nodes[1], 2)
			if !ok {
				t.Fatal("the certificate is gone")
			}
			if err := next.toM4(); err != nil {
				t.Fatalf("node %d, sync %d, the next attempt: %v", victim, at, err)
			}
			next.holds()
		}
	}
}

// lateFrame brings B one frame of A more.
func (x *choosing) lateFrame() {
	x.t.Helper()
	a, n, last := x.w.copied()
	frames := a.frames()
	slices.Reverse(frames)
	if err := x.at(0).storeFrames(x.t.Context(), last.Stream, frames[n:n+1]); err != nil {
		x.t.Fatal(err)
	}
}

// What comes between S5 and each step, and what is asked otherwise than S5 or the promise allow, ends the attempt by name.
func TestTheChoiceEnds(t *testing.T) {
	lateFrame := (*choosing).lateFrame
	flips := func(i int, of func(x *choosing) string) func(*choosing) {
		return func(x *choosing) { flipInJournal(t, x.nodes[i].disk, of(x)) }
	}
	ofB := func(x *choosing) string { return receiver.CopyDirectory(x.at(0).firstJournal(t)) }
	own := func(x *choosing) string { return segment.OriginDirectory(x.at(1).firstJournal(t)) }
	noLedger := func(x *choosing) { x.at(1).settings.limits.Ledger = 0 }
	for name, y := range map[string]struct {
		behind int // 0: S5, 1: L2, 2: M3
		do     func(*choosing)
		want   string
	}{
		"a late frame of A":                {0, lateFrame, "survey-changed:0"},
		"a late frame of A behind L2":      {1, lateFrame, "survey-changed:0"},
		"a late frame of A behind M3":      {2, lateFrame, "survey-changed:0"},
		"another byte in a copy at C":      {0, flips(1, ofB), "disk-damaged:1"},
		"another byte in a copy at C, L2":  {1, flips(1, ofB), "disk-damaged:1"},
		"another byte in a copy at C, M3":  {2, flips(1, ofB), "disk-damaged:1"},
		"another byte in C's journal":      {1, flips(1, own), "disk-damaged:1"},
		"another survey":                   {0, func(x *choosing) { x.q.Survey[0]++ }, "survey-changed:0"},
		"a base":                           {0, func(x *choosing) { x.q.Base = 1 }, "base"},
		"another epoch":                    {0, func(x *choosing) { x.q.Successor.Volumes[0].Epoch++ }, "successor-authority"},
		"the pair the other way round":     {0, func(x *choosing) { s := &x.q.Successor; s.Sequencer, s.OwnerPartner = s.OwnerPartner, s.Sequencer }, "successor-authority"},
		"a launch that did not report":     {0, func(x *choosing) { x.q.Successor.OwnerPartner.Incarnation = id(99) }, "successor-authority"},
		"no new fence":                     {0, func(x *choosing) { x.q.Successor.FenceLineage = x.w.authority.FenceLineage }, "successor-authority"},
		"another setting":                  {0, func(x *choosing) { x.q.Successor.ManifestSHA256[0]++ }, "successor-authority"},
		"another word of both":             {1, func(x *choosing) { x.q.Agreed.Cut[0]++ }, "choice-changed:0"},
		"no permanent ledger at C":         {0, noLedger, "no-view:1"},
		"C does not know the empty volume": {0, func(x *choosing) { x.at(1).settings.empty = nil }, "no-view:1"},
		"another configuration":            {2, func(x *choosing) { x.q.Successor.Volumes[0].Configuration = id(223) }, "choice-changed:0"},
		"and both agree on it": {2, func(x *choosing) {
			x.q.Successor.Volumes[0].Configuration = id(223)
			if err := x.selects(); err != nil {
				t.Fatal(err)
			}
		}, "recovery-differs:0"},
	} {
		t.Run(name, func(t *testing.T) {
			x := aWorld(t, 970)
			if y.behind > 0 {
				if err := x.selects(); err != nil {
					t.Fatal(err)
				}
			}
			if y.behind > 1 {
				for i := range 2 {
					if _, err := x.says(record.ReportRecover, i); err != nil {
						t.Fatal(err)
					}
				}
			}
			y.do(x)
			var err error
			switch y.behind {
			case 0:
				err = x.selects()
			case 1:
				for i := 0; i < 2 && err == nil; i++ {
					_, err = x.says(record.ReportRecover, i)
				}
			case 2:
				for i := 0; i < 2 && err == nil; i++ {
					_, err = x.says(record.ReportView, i)
				}
			}
			want := y.want
			for i, n := range x.nodes {
				want = strings.Replace(want, ":"+string(rune('0'+i)), ":"+n.starts[0].Node.String(), 1)
			}
			if got := takeover.EndName(err); got != "NEEDS_OPERATOR("+want+")" {
				t.Fatalf("%s: %v", got, err)
			}
		})
	}
}

// firstJournal is the first journal of B's node: what C has a copy of.
func (r *nodeReport) firstJournal(t *testing.T) (none record.OriginStream) {
	t.Helper()
	own, err := EarlierStreams(t.Context(), segment.ReadOnly(r.journals.backend), r.authority, r.self.Node, record.UUID{})
	if err != nil || len(own) == 0 {
		t.Fatal(own, err)
	}
	for _, s := range own {
		if s.Journal != r.current {
			return s
		}
	}
	return none
}

// flipInJournal changes one byte in the middle of the largest file below dir.
func flipInJournal(t *testing.T, disk *vfs.Simulator, dir string) {
	t.Helper()
	names, err := namesIn(t.Context(), disk, dir)
	if err != nil {
		t.Fatal(err)
	}
	largest, size := "", int64(0)
	for _, name := range names {
		if info, err := disk.Stat(t.Context(), dir+"/"+name); err == nil && info.Size > size && !strings.Contains(name, "lock") {
			largest, size = dir+"/"+name, info.Size
		}
	}
	f, err := disk.Open(t.Context(), largest, 2, 0)
	if err != nil {
		t.Fatal(largest, err)
	}
	b := []byte{0}
	if _, err = f.ReadAt(t.Context(), b, size/2); err == nil {
		b[0] ^= 1
		if _, err = f.WriteAt(t.Context(), b, size/2); err == nil {
			err = f.Sync(t.Context())
		}
	}
	if err = errors.Join(err, f.Close()); err != nil {
		t.Fatal(err)
	}
}

// A sync that fails while the node lives on: the frame can be read back from memory, and no answer may call it kept. A new start
// ends the attempt.
func TestARecoveryWithoutItsSyncIsNoReceipt(t *testing.T) {
	disk := &unsynced{}
	x := aWorld(t, 950, func(x *choosing) {
		n := x.nodes[0]
		disk.Simulator = n.disk
		x.pairOf.nodes[n.starts[0].Node] = n.launch(func(d *vfs.Simulator) segment.Backend {
			if d == n.disk {
				return disk
			}
			return d
		})
	})
	if err := x.selects(); err != nil {
		t.Fatal(err)
	}
	disk.once.Store(true)
	for try := range 3 {
		if _, err := x.says(record.ReportRecover, 0); takeover.WaitReason(err) == "" {
			t.Fatalf("try %d: %v", try, err)
		}
	}
	if disk.once.Load() || len(x.recoveries(0)[x.q.Successor.Volumes[0].Epoch]) != 1 {
		t.Fatal("no sync failed behind a whole frame")
	}
	if _, err := x.says(record.ReportView, 0); err == nil {
		t.Fatal("a view behind a recovery that no sync covers")
	}
}

// unsynced is a disk whose next sync of a file fails once.
type unsynced struct {
	*vfs.Simulator
	once atomic.Bool
}

func (d *unsynced) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	f, err := d.Simulator.Open(ctx, name, flag, perm)
	if err != nil {
		return nil, err
	}
	return unsyncedFile{f, d}, nil
}

type unsyncedFile struct {
	vfs.File
	d *unsynced
}

func (f unsyncedFile) Stat(ctx context.Context) (vfs.Info, error) {
	return f.File.(vfs.Statter).Stat(ctx)
}

func (f unsyncedFile) Sync(ctx context.Context) error {
	if f.d.once.CompareAndSwap(true, false) {
		return errors.New("this sync fails")
	}
	return f.File.Sync(ctx)
}

func (f unsyncedFile) DataSync(ctx context.Context) error {
	if f.d.once.CompareAndSwap(true, false) {
		return errors.New("this sync fails")
	}
	return f.File.DataSync(ctx)
}
