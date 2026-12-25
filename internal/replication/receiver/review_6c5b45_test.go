package receiver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

// Independent review of task 9d5, slice 6c5b, conditions 4 and 5.

// rev45 is one node over many lifetimes: each writes an own journal of its own.
type rev45 struct {
	t       *testing.T
	disk    *vfstest.Cut
	f       *foreign
	n       byte
	streams []record.OriginStream
	rcv     *Receiver
	own     *segment.OriginSource
	// taken is the last frame that the receiver said it has, confirmed the highest that a
	// checkpoint in an own journal names.
	taken, confirmed uint64
}

func (m *rev45) start() error {
	ctx := m.t.Context()
	var earlier []*segment.OriginSource
	for _, s := range m.streams {
		src, err := segment.OpenRollingOriginSource(ctx, m.disk, s, segment.OriginLimits{})
		if err != nil {
			seen, serr := segment.InspectOriginSource(ctx, m.disk, s, segment.OriginLimits{})
			if serr != nil || seen.Torn == nil {
				return errors.Join(err, serr)
			}
			if src, err = segment.ReleaseOriginTornTail(ctx, m.disk, s, segment.TornRelease{Sealed: *seen.Torn, Authorize: func(context.Context, record.TornTail) error { return nil }}); err != nil {
				return err
			}
		}
		earlier = append(earlier, src)
	}
	m.n++
	stream := ownStream()
	stream.Journal = id(m.n)
	if err := mkdirAll(ctx, m.disk, segment.OriginDirectory(stream)); err != nil {
		return err
	}
	m.streams = append(m.streams, stream)
	var err error
	if m.own, err = segment.OpenRollingOriginSource(ctx, m.disk, stream, segment.OriginLimits{}); err != nil {
		return err
	}
	self := launchOf(selfNode)
	self.Incarnation = id(m.n)
	m.rcv, err = Open(ctx, Config{Backend: m.disk, Self: self, Authority: authority(), Volume: id(2), Own: m.own, OwnStream: stream, CopyLimits: twoEach, Earlier: earlier, Interval: time.Nanosecond})
	if err != nil {
		return err
	}
	if c := m.rcv.streams[m.f.stream]; c != nil {
		return c.err
	}
	return nil
}

func (m *rev45) deliver(to int) error {
	for len(m.f.frames) < to {
		m.f.next()
	}
	for n := 1; n <= to; n++ {
		rep, err := m.rcv.Ingest(m.t.Context(), id(30), m.f.frames[n-1])
		if err != nil {
			return err
		}
		if rep.Action != Appended && rep.Action != Duplicate {
			return fmt.Errorf("frame %d: action %d", n, rep.Action)
		}
		m.taken = max(m.taken, uint64(n))
	}
	return nil
}

func (m *rev45) confirms() error {
	if err := m.rcv.Flush(m.t.Context()); err != nil {
		return err
	}
	m.confirmed = max(m.confirmed, m.rcv.Status(m.f.stream).CheckpointThrough)
	return nil
}

func newRev45(t *testing.T, seed uint64) *rev45 {
	t.Helper()
	// Not vfs.Tear: a write with holes stays refused, a limit of condition 1's own spec.
	loss := vfs.Lose
	if seed%2 == 1 {
		loss = vfs.Keep
	}
	sim, err := vfs.NewSimulator(vfs.Config{Seed: seed, DataLoss: loss, NamespaceLoss: vfs.Random})
	if err != nil {
		t.Fatal(err)
	}
	m := &rev45{t: t, disk: &vfstest.Cut{Simulator: sim, Left: -1}, f: newForeign(t, origins[0]), n: 100}
	return m
}

// Kills and power cuts alone, over many lifetimes, never make a copy lost or closed, and
// never take a frame that was taken.
func TestReview45KillsAloneLoseNothing(t *testing.T) {
	set, kills := 0, 0
	for seed := range uint64(60) {
		m, rng := newRev45(t, seed), rand.New(rand.NewPCG(seed, 45))
		if err := m.start(); err != nil {
			t.Fatal(err)
		}
		for life := range 12 {
			m.disk.Left, m.disk.Part, m.disk.Hit = rng.IntN(60), rng.IntN(3), false
			for m.disk.Hit == false {
				err := m.deliver(int(m.taken) + 1 + rng.IntN(3))
				if err == nil && rng.IntN(2) == 0 {
					err = m.confirms()
				}
				if err != nil && !m.disk.Hit {
					t.Fatalf("seed %d, life %d: %v", seed, life, err)
				}
			}
			kills++
			m.disk.Crash()
			m.disk.Left = rng.IntN(12) // the next start is cut as well
			m.disk.Hit = false
			if err := m.start(); err != nil && !m.disk.Hit {
				t.Fatalf("seed %d, life %d: %v", seed, life, err)
			}
			m.disk.Crash()
			m.disk.Left = -1
			if err := m.start(); err != nil {
				t.Fatalf("seed %d, life %d: %v", seed, life, err)
			}
			set += len(m.rcv.SetAside())
			if len(m.rcv.Lost()) != 0 || len(m.rcv.Refused()) != 0 || m.rcv.Status(m.f.stream).Through < m.taken {
				t.Fatalf("seed %d, life %d: %+v, lost %+v, taken %d", seed, life, m.rcv.Status(m.f.stream), m.rcv.Lost(), m.taken)
			}
			if m.taken > 0 {
				if err := m.rcv.Holds(t.Context(), m.f.refs(int(m.taken))...); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	t.Logf("%d kills, %d cut ends set aside", kills, set)
	if set == 0 {
		t.Fatal("no kill cut a write")
	}
}

// A disk that loses synced files or cuts one, again and again. Whoever may rest on the copy
// finds the highest frame that was ever confirmed, and once the origin has sent everything
// the copy is good again: it is never lost for good.
func TestReview45LossesNeverHideAndAlwaysEnd(t *testing.T) {
	lost, held := 0, 0
	for seed := range uint64(150) {
		m, rng := newRev45(t, seed), rand.New(rand.NewPCG(seed, 54))
		if err := m.start(); err != nil {
			t.Fatal(err)
		}
		look := func(what string) {
			t.Helper()
			if m.confirmed == 0 {
				return
			}
			if _, err := m.rcv.Copy(m.f.stream); err == nil {
				if err := m.rcv.Holds(t.Context(), m.f.ref(int(m.confirmed))); err != nil {
					t.Fatalf("seed %d, %s: usable, and frame %d was confirmed: %v", seed, what, m.confirmed, err)
				}
			}
		}
		top := 1
		for range 25 {
			switch rng.IntN(4) {
			case 0:
				top += rng.IntN(3)
				if err := m.deliver(top); err != nil {
					t.Fatalf("seed %d: %v", seed, err)
				}
				look("frames")
			case 1:
				if err := m.confirms(); err != nil {
					t.Fatal(err)
				}
				look("a checkpoint")
			case 2: // a part of the way back
				if err := m.deliver(max(1, top-rng.IntN(3))); err != nil {
					t.Fatalf("seed %d: %v", seed, err)
				}
				look("a part")
			case 3:
				m.ruins(rng)
				if err := m.start(); err != nil {
					t.Fatalf("seed %d: %v", seed, err)
				}
				for _, l := range m.rcv.Lost() {
					lost++
					if l.Cut {
						held++
					}
				}
				look("a start")
			}
		}
		if err := m.deliver(top); err != nil {
			t.Fatal(err)
		}
		look("the end")
		if st := m.rcv.Status(m.f.stream); st.State != StateOK || len(m.rcv.Lost()) != 0 {
			t.Fatalf("seed %d: every frame is there, and the copy is %+v, lost %+v", seed, st, m.rcv.Lost())
		}
		if err := m.rcv.Holds(t.Context(), m.f.refs(top)...); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("%d losses, %d with a held frame", lost, held)
}

// ruins takes the last files of the copy away, and leaves the beginning of one in half the
// cases. Seals behind the end go with them.
func (m *rev45) ruins(rng *rand.Rand) {
	st := m.rcv.Status(m.f.stream)
	end := int(st.Through)
	if m.rcv.streams[m.f.stream] == nil || m.rcv.streams[m.f.stream].held != nil || end == 0 {
		return
	}
	keep := max(0, end-rng.IntN(4))
	for n := keep + 1; n <= end; n++ {
		if err := m.disk.Unlink(m.t.Context(), copyFile(m.f.stream, n)); err != nil {
			m.t.Fatal(err)
		}
	}
	files, err := listNames(m.t.Context(), m.disk, replicaDirectory(m.f.stream))
	if err != nil {
		m.t.Fatal(err)
	}
	for _, name := range files { // the seals of the instances that lost frames, two frames each
		var i int
		if n, _ := fmt.Sscanf(name, "x%020d.seal", &i); n == 1 && i*2+2 > keep {
			if err := m.disk.Unlink(m.t.Context(), replicaDirectory(m.f.stream)+"/"+name); err != nil {
				m.t.Fatal(err)
			}
		}
	}
	if keep < end && rng.IntN(2) == 0 {
		frame := m.f.frames[keep]
		put(m.t, m.disk, copyFile(m.f.stream, keep+1), frame[:rng.IntN(len(frame))], true)
	}
	if err := m.disk.SyncDir(m.t.Context(), replicaDirectory(m.f.stream)); err != nil {
		m.t.Fatal(err)
	}
}

// rev45Disk fails the at-th changing call, without or after its effect, or cancels there.
type rev45Disk struct {
	*vfs.Simulator
	at, n  int
	after  bool
	cancel context.CancelFunc
}

func (d *rev45Disk) do(op func() error) error {
	if d.n++; d.n != d.at {
		return op()
	}
	if d.cancel != nil {
		d.cancel()
		return op()
	}
	if d.after {
		_ = op()
	}
	return errDisk
}

func (d *rev45Disk) Rename(ctx context.Context, from, to string) error {
	return d.do(func() error { return d.Simulator.Rename(ctx, from, to) })
}

func (d *rev45Disk) Mkdir(ctx context.Context, name string, mode fs.FileMode) error {
	return d.do(func() error { return d.Simulator.Mkdir(ctx, name, mode) })
}

func (d *rev45Disk) SyncDir(ctx context.Context, name string) error {
	return d.do(func() error { return d.Simulator.SyncDir(ctx, name) })
}

func (d *rev45Disk) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (f vfs.File, err error) {
	if flag&os.O_CREATE == 0 {
		f, err = d.Simulator.Open(ctx, name, flag, mode)
	} else {
		err = d.do(func() error { f, err = d.Simulator.Open(ctx, name, flag, mode); return err })
	}
	if err != nil {
		return nil, err
	}
	return rev45File{f, d}, nil
}

type rev45File struct {
	vfs.File
	d *rev45Disk
}

func (f rev45File) Stat(ctx context.Context) (vfs.Info, error) {
	return f.File.(vfs.Statter).Stat(ctx)
}

func (f rev45File) WriteAt(ctx context.Context, p []byte, off int64) (n int, err error) {
	err = f.d.do(func() error { n, err = f.File.WriteAt(ctx, p, off); return err })
	return n, err
}

func (f rev45File) Sync(ctx context.Context) error {
	return f.d.do(func() error { return f.File.Sync(ctx) })
}

// One call fails, or the context ends, at each step between the arrival of O's frame and its
// append, and the process goes on. The bytes stay, nobody may rest on the copy, and the next
// open, in the same process, finishes it.
func TestReview45ReleaseFailsAtEachStep(t *testing.T) {
	for _, mode := range []string{"before", "after", "cancel"} {
		steps := 0
		for at := 1; ; at++ {
			l, f := lostLab(t, 5, 3, 150)
			cfg := l.rcv.cfg
			d := &rev45Disk{Simulator: l.sim, after: mode == "after"}
			cfg.Backend = d
			open := func() *Receiver {
				t.Helper()
				r, err := Open(t.Context(), cfg)
				if err != nil {
					t.Fatal(err)
				}
				return r
			}
			r := open()
			ctx, cancel := context.WithCancel(t.Context())
			if mode == "cancel" {
				d.cancel = cancel
			}
			d.at, d.n = at, 0
			_, err := r.Ingest(ctx, id(30), f.frames[3])
			cancel()
			if d.n < at {
				break
			}
			steps++
			d.at = 0
			rest := 0
			for _, data := range treeOf(t, l.sim, "replica-v3") {
				if data == string(f.frames[3][:150]) {
					rest++
				}
			}
			if rest != 1 {
				t.Fatalf("%s, step %d: the cut bytes are there %d times", mode, at, rest)
			}
			if herr := r.Holds(t.Context(), f.ref(1)); herr == nil {
				t.Fatalf("%s, step %d: somebody may rest on it", mode, at)
			}
			r = open()
			if st := r.Status(f.stream); st.State != StateLost || err == nil && st.Through != 4 {
				t.Fatalf("%s, step %d: %+v, %v, the frame: %v", mode, at, st, r.streams[f.stream].err, err)
			}
			for _, frame := range f.frames[:5] {
				if rep, err := r.Ingest(t.Context(), id(30), frame); err != nil || rep.Action != Appended && rep.Action != Duplicate {
					t.Fatalf("%s, step %d: %+v, %v", mode, at, rep, err)
				}
			}
			if err := r.Holds(t.Context(), f.refs(5)...); err != nil {
				t.Fatalf("%s, step %d: %v", mode, at, err)
			}
		}
		t.Logf("%s: %d steps", mode, steps)
	}
}

// rev45Read fails the at-th open of one file.
type rev45Read struct {
	*vfs.Simulator
	name  string
	at, n int
}

func (d *rev45Read) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	if name == d.name {
		if d.n++; d.n == d.at {
			return nil, errDisk
		}
	}
	return d.Simulator.Open(ctx, name, flag, mode)
}

// One read of the confirmed frame fails while the copy is opened; the file is whole. The copy
// may be refused until the frame was read, but not for the whole lifetime.
func TestReview45OneFailedRead(t *testing.T) {
	l, f := cutLab(t, 5, segment.OriginLimits{})
	l.flush()
	l.relaunch(61, l.own)
	for at := 1; ; at++ {
		cfg := l.rcv.cfg
		d := &rev45Read{Simulator: l.sim, name: copyFile(f.stream, 5), at: at}
		cfg.Backend = d
		r, err := Open(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		if d.n < at {
			break
		}
		if r.Status(f.stream).State != StateLost {
			continue
		}
		for _, frame := range append(f.frames[:5:5], f.next()) {
			if _, err := r.Ingest(t.Context(), id(30), frame); err != nil {
				t.Fatal(err)
			}
		}
		if err := r.Flush(t.Context()); err != nil { // the daemon does this every second
			t.Fatal(err)
		}
		if got := r.Lost(); len(got) != 0 {
			t.Errorf("read %d of frame 5 failed once; every frame is there, and the copy stays lost: %+v", at, got)
		}
		return
	}
}

// Two launches confirmed another frame of the same number. Whatever the order of the
// journals, and wherever the second word is, one of the two is missing.
func TestReview45TwoHashesOfOneNumber(t *testing.T) {
	words := func(present bool, order [2]int) *Receiver {
		l, f := cutLab(t, 3, segment.OriginLimits{})
		l.flush() // frame 3
		first := l.own
		if err := l.sim.Unlink(t.Context(), copyFile(f.stream, 3)); err != nil {
			t.Fatal(err)
		}
		put(t, l.sim, copyFile(f.stream, 3), swapped(f, 3), true)
		l.relaunch(61) // as a version before this change, which did not keep the word
		l.flush()
		if st := l.rcv.Status(f.stream); st.CheckpointThrough != 3 {
			t.Fatalf("%+v", st)
		}
		if present {
			l.relaunch(61, first)
			return l.rcv
		}
		both := []*segment.OriginSource{first, l.own}
		l.relaunch(62, both[order[0]], both[order[1]])
		return l.rcv
	}
	for name, r := range map[string]*Receiver{
		"the second word is of this launch": words(true, [2]int{}),
		"the first journal comes first":     words(false, [2]int{0, 1}),
		"the first journal comes second":    words(false, [2]int{1, 0}),
	} {
		if len(r.Refused()) == 0 {
			t.Errorf("%s: nobody notices that this node confirmed two frames 3", name)
		}
	}
}

// A resync over two copies, of which the second has a waiting cut frame, changes nothing. If
// it covers that frame, it is the last way out: the origin may have it no more.
func TestReview45ResyncBesideAHeldFrame(t *testing.T) {
	l, f := lostLab(t, 5, 3, 60)
	other := newForeign(t, origins[1])
	for range 3 {
		if rep, err := l.rcv.Ingest(t.Context(), origins[1], other.next()); err != nil || rep.Action != Appended {
			t.Fatalf("%+v, %v", rep, err)
		}
	}
	other.next()
	for range 2 {
		other.next()
	}
	last, otherLast := f.ref(5), other.ref(6)
	policy := f.ref(1)
	policy.Kind = record.NormalReplicaPolicyKind
	plan := &stagePlan{d: record.Hash{9}, basis: policy, m: record.ClosureCheckpoint{Sources: []record.SourceCut{
		{Stream: other.stream, Through: 6, Last: &otherLast}, {Stream: f.stream, Through: 5, Last: &last}}}}
	before := len(treeOf(t, l.sim, "replica-v3"))
	if err := l.rcv.installCopies(t.Context(), plan); err == nil || !strings.Contains(err.Error(), "frame 4 of the copy") {
		t.Fatalf("the resync went over the held frame: %v", err)
	}
	if after := len(treeOf(t, l.sim, "replica-v3")); after != before {
		t.Errorf("%d files of the copies before, %d after a resync that was refused", before, after)
	}
	if _, err := l.rcv.Ingest(t.Context(), origins[1], other.frames[3]); err != nil {
		t.Errorf("the other copy, which was whole, takes no frame any more: %v", err)
	}
}

// A kill between the move and the append. With the cut frame in place another frame 4 was a
// conflict; the bytes that would show it lie among the evidence now. This is a known limit, like
// W5 (docs/design/Core-client-release.md, 4 and 5): the frame is taken, the evidence stays. Who
// closes it finds this test red.
func TestReview45AnotherFrameAfterAKill(t *testing.T) {
	l, f := lostLab(t, 5, 3, 200)
	other := swapped(f, 4)
	if bytes.HasPrefix(other, f.frames[3][:200]) {
		t.Fatal("alike")
	}
	c := l.rcv.streams[f.stream]
	if _, _, err := segment.ReleaseHeldFrame(t.Context(), l.rcv.copies, l.rcv.cfg.CopyLimits, *c.held, f.frames[3]); err != nil {
		t.Fatal(err)
	}
	l.sim.Crash()
	cfg := l.rcv.cfg
	var err error
	cfg.Own, err = segment.OpenRollingOriginSource(t.Context(), l.sim, cfg.OwnStream, segment.OriginLimits{})
	if err != nil {
		t.Fatal(err)
	}
	first, err := segment.OpenRollingOriginSource(t.Context(), l.sim, ownStream(), segment.OriginLimits{})
	if err != nil {
		t.Fatal(err)
	}
	cfg.Earlier = []*segment.OriginSource{first}
	if l.rcv, err = Open(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	if rep := l.ingest(other); rep.Action != Appended {
		t.Fatalf("the limit is closed: %+v; the design says it is open", rep)
	}
	l.ingest(f.frames[4])
	if err := l.rcv.Holds(t.Context(), f.ref(4)); err == nil {
		t.Fatal("frame 4 counts, and another one is there")
	}
	if st := l.rcv.Status(f.stream); st.State != StateOK {
		t.Errorf("the limit is closed: %+v; the design says it is open", st)
	}
	evidence := 0
	for _, data := range treeOf(t, l.sim, "replica-v3") {
		if data == string(f.frames[3][:200]) {
			evidence++
		}
	}
	if evidence != 1 {
		t.Errorf("the cut bytes, which would show it, are there %d times", evidence)
	}
}

// The closure checkpoint alone has frame 4. A kill between the move and the append leaves a
// copy without a cut end, so the receiver does not ask again. What may rest on it then?
func TestReview45ClosureWordAfterAKill(t *testing.T) {
	l, f := cutLab(t, 3, segment.OriginLimits{})
	l.flush()
	put(t, l.sim, copyFile(f.stream, 4), f.frames[3][:60], true)
	ref := f.ref(4)
	l.covers(&ref, nil)
	if _, _, err := segment.ReleaseHeldFrame(t.Context(), l.rcv.copies, l.rcv.cfg.CopyLimits, *l.rcv.streams[f.stream].held, f.frames[3]); err != nil {
		t.Fatal(err)
	}
	asked := l.covers(&ref, nil)
	st := l.rcv.Status(f.stream)
	t.Logf("asked %d times, %+v, lost %+v", asked, st, l.rcv.Lost())
	if err := l.rcv.Holds(t.Context(), ref); err == nil {
		t.Fatal("frame 4 counts, and it is not there")
	}
	if st.CheckpointThrough > 3 {
		t.Fatal("frame 4 is confirmed")
	}
	if len(l.rcv.Refused()) == 0 {
		t.Log("the receiver does not know of the loss (the known gap)")
	}
}

// While the frame is held no way through the open copy changes, counts or lists it.
func TestReview45HeldFrameIsOutOfReach(t *testing.T) {
	l, f := lostLab(t, 5, 3, 150)
	c := l.rcv.streams[f.stream]
	before := treeOf(t, l.sim, "replica-v3")
	if _, err := c.src.Append(t.Context(), f.frames[3]); err == nil {
		t.Fatal("the open copy writes over it")
	}
	if err := c.src.Reopen(t.Context()); err != nil {
		t.Logf("reopen: %v", err)
	}
	if _, err := c.src.Read(t.Context(), f.ref(4)); err == nil {
		t.Fatal("it is read")
	}
	if n := c.src.Instances(); len(n) == 0 || n[len(n)-1].Last != 3 {
		t.Fatalf("%+v", n)
	}
	_, err := c.src.InstallResync(t.Context(), segment.ResyncInstall{Through: 5, LastHash: f.ref(5).SHA256, Policy: func() record.NormalRef {
		p := f.ref(1)
		p.Kind = record.NormalReplicaPolicyKind
		return p
	}(), Checkpoint: record.Hash{9}, TempName: newTempName})
	t.Logf("a resync past the receiver's check: %v", err)
	after := treeOf(t, l.sim, "replica-v3")
	if after[copyFile(f.stream, 4)] != before[copyFile(f.stream, 4)] {
		t.Fatal("the cut frame was changed")
	}
	// A second open in this process, beside the first one, sees and keeps the same.
	r, err2 := Open(t.Context(), l.rcv.cfg)
	if err2 != nil {
		t.Fatal(err2)
	}
	t.Logf("a second open: %+v, %v", r.Status(f.stream), r.streams[f.stream].err)
	if treeOf(t, l.sim, "replica-v3")[copyFile(f.stream, 4)] != before[copyFile(f.stream, 4)] {
		t.Fatal("the cut frame was changed")
	}
}

// The origin leaves S while its cut frame waits, and comes back: nothing moves meanwhile, and
// the way back is the same.
func TestReview45OriginLeavesBesideAHeldFrame(t *testing.T) {
	l, f := lostLab(t, 5, 3, 150)
	before := treeOf(t, l.sim, "replica-v3")
	earlier := append(l.rcv.cfg.Earlier, l.own)
	l.relaunchKept(l.sim, 62, true, origins[:1], earlier...)
	l.flush()
	if got := l.checkpointsOf(f.stream); len(got) != 0 {
		t.Fatalf("a checkpoint of the closed copy: %v", got)
	}
	earlier = append(earlier, l.own)
	l.relaunchKept(l.sim, 63, true, nil, earlier...)
	l.lostAsItIs(f, LostCopy{Stream: f.stream, Through: 3, Confirmed: 5, Cut: true}, before)
	l.ingest(f.frames[3])
	l.ingest(f.frames[4])
	l.whole(f, 5)
}

// rev45Count counts the opens of files for reading.
type rev45Count struct {
	*vfs.Simulator
	n int
}

func (d *rev45Count) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	if flag&os.O_CREATE == 0 {
		d.n++
	}
	return d.Simulator.Open(ctx, name, flag, mode)
}

// How often the arrival of O's frame reads the whole copy, with the receiver's lock held.
func TestReview45CostOfTheRelease(t *testing.T) {
	l, f := lostLab(t, 301, 300, 150)
	cfg := l.rcv.cfg
	d := &rev45Count{Simulator: l.sim}
	cfg.Backend = d
	r, err := Open(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("the open: %.1f reads of each frame", float64(d.n)/300)
	d.n = 0
	if rep, err := r.Ingest(t.Context(), id(30), f.frames[300]); err != nil || rep.Action != Appended {
		t.Fatalf("%+v, %v", rep, err)
	}
	t.Logf("the frame that ends the wait: %.1f reads of each frame", float64(d.n)/300)
}
