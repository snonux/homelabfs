package receiver

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// failDisk fails one mutating step while armed.
type failDisk struct {
	*vfs.Simulator
	armed bool
	at, n int
}

var errDisk = errors.New("injected")

func (d *failDisk) step() error {
	if !d.armed {
		return nil
	}
	if d.n++; d.n == d.at {
		return errDisk
	}
	return nil
}

func (d *failDisk) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if flag&os.O_CREATE != 0 {
		if err := d.step(); err != nil {
			return nil, err
		}
	}
	f, err := d.Simulator.Open(ctx, name, flag, mode)
	if err != nil {
		return nil, err
	}
	return failFile{f, d}, nil
}

func (d *failDisk) SyncDir(ctx context.Context, name string) error {
	if err := d.step(); err != nil {
		return err
	}
	return d.Simulator.SyncDir(ctx, name)
}

type failFile struct {
	vfs.File
	d *failDisk
}

func (f failFile) Stat(ctx context.Context) (vfs.Info, error) { return f.File.(vfs.Statter).Stat(ctx) }

func (f failFile) WriteAt(ctx context.Context, p []byte, off int64) (int, error) {
	if err := f.d.step(); err != nil {
		n, _ := f.File.WriteAt(ctx, p[:len(p)/2], off)
		return n, err
	}
	return f.File.WriteAt(ctx, p, off)
}

func (f failFile) Sync(ctx context.Context) error {
	if err := f.d.step(); err != nil {
		return err
	}
	return f.File.Sync(ctx)
}

// openKept opens the lab on b under an authority without the nodes in left,
// with an own stream that is trimmed when trims is set.
func (l *lab) openKept(b segment.Backend, trims bool, left ...record.UUID) error {
	l.t.Helper()
	ctx := context.Background()
	own, err := segment.OpenRollingOriginSource(ctx, b, ownStream(), l.limit)
	if err != nil {
		return err
	}
	if trims {
		if err := own.ReserveRelease(ctx, []record.UUID{}); err != nil {
			l.t.Fatal(err)
		}
	}
	a := authority()
	a.Admitted = slices.DeleteFunc(a.Admitted, func(n record.UUID) bool { return slices.Contains(left, n) })
	rcv, err := Open(ctx, Config{Backend: b, Self: l.self, Authority: a, Volume: id(2), Own: own, OwnStream: ownStream(),
		OwnLimits: l.limit, CopyLimits: l.copyLimit, Interval: time.Second, Now: l.now})
	if err != nil {
		return err
	}
	l.own, l.rcv = own, rcv
	return nil
}

func (l *lab) mustKeep(b segment.Backend, trims bool, left ...record.UUID) {
	l.t.Helper()
	if err := l.openKept(b, trims, left...); err != nil {
		l.t.Fatal(err)
	}
}

// checkpointsOf lists the positions of the checkpoints of s in r's own stream.
func (l *lab) checkpointsOf(s record.OriginStream) (out []uint64) {
	l.t.Helper()
	for _, r := range l.ownFrames() {
		if f, ok := r.Payload.(record.NormalFrontier); ok && f.Stream == s {
			out = append(out, r.Sequence)
		}
	}
	return out
}

func (l *lab) wantCheckpoints(why string, s record.OriginStream, want ...uint64) {
	l.t.Helper()
	if got := l.checkpointsOf(s); !slices.Equal(got, want) {
		l.t.Fatalf("%s: checkpoints at %v, want %v", why, got, want)
	}
}

// keptLab has one quiet foreign stream with one frame, checkpointed at 2 of
// r's own stream, whose instances hold eight frames.
func keptLab(t *testing.T, trims bool) (*lab, *foreign) {
	t.Helper()
	return keptLabOf(t, trims, 8, 12)
}

func keptLabOf(t *testing.T, trims bool, frames, instances int) (*lab, *foreign) {
	t.Helper()
	l := newLab(t, segment.OriginLimits{Instance: segment.Limits{Segments: frames, Bytes: 64 << 10}, Instances: instances})
	l.mustKeep(l.sim, trims)
	f := newForeign(t, origins[0])
	l.ingest(f.next())
	l.flush()
	l.wantCheckpoints("first", f.stream, 2)
	return l, f
}

// The checkpoint of a quiet stream is written again once it lies two instances
// back, once, with the same claim; not at all when nothing is ever trimmed.
func TestQuietCheckpointWrittenAgain(t *testing.T) {
	for _, trims := range []bool{false, true} {
		l, f := keptLab(t, trims)
		fillOwn(t, l, 16)
		l.flush()
		l.wantCheckpoints("one instance back", f.stream, 2)
		fillOwn(t, l, 17)
		l.flush()
		l.flush()
		if !trims {
			l.wantCheckpoints("no trims", f.stream, 2)
			continue
		}
		l.wantCheckpoints("two instances back", f.stream, 2, 18)
		frames := l.ownFrames()
		if c, err := ValidateCheckpoint(frames[17]); err != nil || c.Durable != 1 || c.Sources[0].Last != l.rcv.streams[f.stream].last {
			t.Fatalf("%+v %v", c, err)
		}
		if st := l.rcv.Status(f.stream); st.State != StateOK || st.CheckpointThrough != 1 || st.Pending || st.Blocked {
			t.Fatalf("%+v", st)
		}
		l.sim.Crash()
		l.mustKeep(l.sim, true)
		if st := l.rcv.Status(f.stream); st.State != StateOK || st.CheckpointThrough != 1 || st.Pending {
			t.Fatalf("restarted: %+v", st)
		}
	}
}

// Writing checkpoints again never makes another one due, however small the
// instances and however many the streams: an idle node falls silent (D7).
func TestQuietCheckpointsSettle(t *testing.T) {
	l := newLab(t, segment.OriginLimits{Instance: segment.Limits{Segments: 2, Bytes: 64 << 10}, Instances: 200})
	l.mustKeep(l.sim, true)
	for _, o := range append(slices.Clone(origins), id(30)) {
		l.ingest(newForeign(t, o).next())
	}
	for range 5 {
		l.flush()
	}
	fillOwn(t, l, 21) // an even start: the four then span three instances
	l.flush()
	settled := len(l.ownFrames())
	if settled != 25 {
		t.Fatalf("%d frames, want each of the four written again", settled)
	}
	for range 30 {
		l.flush()
	}
	if n := len(l.ownFrames()); n != settled {
		t.Fatalf("an idle node wrote %d more checkpoints", n-settled)
	}
}

// release is the origin's SourceRelease as its next frame.
func (f *foreign) release() []byte {
	n := uint64(len(f.frames) + 1)
	last, err := record.NormalReference(f.frames[0])
	if err != nil {
		f.t.Fatal(err)
	}
	floors := make([]record.CategoryFloor, record.RetentionCategories)
	for i := range floors {
		floors[i] = record.CategoryFloor{Category: uint16(i + 1), State: record.FloorNone}
	}
	b := f.encode(record.NormalRecord{Stream: f.stream, Sequence: n, Operation: id(byte(80 + n)), Creator: launchOf(f.stream.Origin), Payload: record.SourceRelease{
		Authority: record.Hash{1}, Stream: f.stream, Through: 1, Last: last, Seal: record.Hash{2}, Checkpoint: record.Hash{3}, Lease: launchOf(f.stream.Origin).Incarnation, Floors: floors}})
	f.frames = append(f.frames, b)
	return b
}

// fillUp appends new work until the own stream has no room for more.
func (l *lab) fillUp() {
	l.t.Helper()
	for !l.own.Reserve().Full {
		ins := l.own.Instances()
		fillOwn(l.t, l, int(ins[len(ins)-1].Last)+1)
	}
}

// On a full stream only what a trim waits for is written: the checkpoint that
// discharges the origin's release, and one that lies in the oldest instance.
// The budget per instance does not stop those, and other progress waits.
func TestFullStreamWritesOnlyAwaitedCheckpoints(t *testing.T) {
	l, f := keptLabOf(t, true, 32, 4) // a budget of four per instance
	l.fillUp()
	l.flush()
	moved := l.checkpointsOf(f.stream)
	if len(moved) != 2 {
		t.Fatalf("the pin in the oldest instance did not move: %v", moved)
	}
	l.ingest(f.next())
	l.flush()
	l.wantCheckpoints("ordinary progress", f.stream, moved...)
	if st := l.rcv.Status(f.stream); !st.Blocked || !st.Pending || st.CheckpointThrough != 1 {
		t.Fatalf("%+v", st)
	}
	for i := range uint64(3) { // more than one eighth of an instance
		l.ingest(f.release())
		l.flush()
		if st := l.rcv.Status(f.stream); st.Blocked || st.Pending || st.CheckpointThrough != 3+i {
			t.Fatalf("release %d: %+v", i, st)
		}
	}
	// Its room is used up now. The next one waits, and nothing fails.
	l.ingest(f.release())
	l.flush()
	if st := l.rcv.Status(f.stream); !st.Blocked || !st.Pending || st.CheckpointThrough != 5 {
		t.Fatalf("%+v", st)
	}
}

// Below the room that is kept for granted writes only what a trim waits for is written, also
// when it comes behind an ordinary one in the pass, and nothing below its own limit. All of it
// goes on with room. Without trims nothing is awaited.
func TestOnlyAwaitedCheckpointsWithoutRoom(t *testing.T) {
	for _, trims := range []bool{true, false} {
		l := newLab(t, segment.OriginLimits{})
		l.mustKeep(l.sim, trims)
		ordinary, other := newForeign(t, origins[0]), newForeign(t, origins[1])
		if compareStreams(ordinary.stream, other.stream) > 0 {
			ordinary, other = other, ordinary
		}
		l.ingest(ordinary.next())
		l.ingest(other.next())
		l.flush()
		room, awaitedRoom := false, false
		l.rcv.cfg.OwnRoom = func(awaited bool) bool { return room || awaited && awaitedRoom }
		l.ingest(ordinary.next())
		l.ingest(other.release())
		want := func(why string, first, second uint64) {
			t.Helper()
			l.flush()
			one, two := l.rcv.Status(ordinary.stream), l.rcv.Status(other.stream)
			if one.CheckpointThrough != first || two.CheckpointThrough != second || one.Blocked != (first == 1) || two.Blocked != (second == 1) {
				t.Fatalf("trims %v, %s: %+v, %+v", trims, why, one, two)
			}
		}
		want("no room at all", 1, 1)
		awaitedRoom = true
		if trims {
			want("room for what is awaited", 1, 2)
		} else {
			want("nothing is awaited", 1, 1)
		}
		room = true
		want("room", 2, 2)
	}
}

// When many streams keep the room of several instances, the stream is full with
// one sealed. A checkpoint in that one is written again, though it is not two
// instances back.
func TestFullStreamMovesOldestCheckpoint(t *testing.T) {
	l := newLab(t, segment.OriginLimits{Instance: segment.Limits{Segments: 8, Bytes: 64 << 10}, Instances: 4})
	l.mustKeep(l.sim, true)
	for _, o := range origins {
		l.ingest(newForeign(t, o).next())
	}
	l.flush()
	l.fillUp()
	if n := len(l.own.Instances()); n != 2 {
		t.Fatalf("full with %d instances", n)
	}
	l.flush()
	for _, o := range origins {
		if at := l.checkpointsOf(streamOf(o)); len(at) != 2 || at[1] <= 8 {
			t.Fatalf("origin %v: checkpoints at %v", o[0], at)
		}
	}
}

// Without trims a stream at its hard bound fails the flush, as ever.
func TestFlushAtHardBoundWithoutTrims(t *testing.T) {
	l, f := keptLab(t, false)
	fillOwn(t, l, 12*8)
	l.ingest(f.next())
	if err := l.rcv.Flush(context.Background()); !errors.Is(err, segment.ErrLimit) {
		t.Fatalf("%v", err)
	}
}

// A canceled look at a departed copy is no verdict on it.
func TestDepartedCopyCanceledLook(t *testing.T) {
	l, f := keptLab(t, true)
	l.mustKeep(&failDisk{Simulator: l.sim}, true, origins[0])
	fillOwn(t, l, 17)
	if err := l.rcv.scanOwn(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if c := l.rcv.departed[f.stream]; c == nil || l.rcv.departedReady(ctx, c) {
		t.Fatalf("%+v", c)
	}
	l.flush()
	l.wantCheckpoints("after a canceled look", f.stream, 2, 18)
}

// A checkpoint written again is one append: whichever step of it fails, and
// whether the node then crashes or only restarts, the stream still has its
// checkpoint, the old or the new one, and goes on.
func TestQuietCheckpointFailedWrite(t *testing.T) {
	failed := 0
	for at := 1; ; at++ {
		done := false
		for _, crash := range []bool{false, true} {
			l, f := keptLab(t, true)
			disk := &failDisk{Simulator: l.sim, at: at}
			l.mustKeep(disk, true)
			fillOwn(t, l, 17)
			disk.armed = true
			err := l.rcv.Flush(context.Background())
			disk.armed = false
			if err == nil {
				done = true
				continue
			}
			failed++
			if !errors.Is(err, errDisk) {
				t.Fatalf("step %d: %v", at, err)
			}
			if crash {
				l.sim.Crash()
			}
			why := fmt.Sprintf("step %d, crash %v", at, crash)
			if err := l.openKept(l.sim, true); err != nil {
				if crash {
					t.Fatalf("%s: %v", why, err)
				}
				continue // the torn frame is still there; the opener repairs nothing
			}
			if st := l.rcv.Status(f.stream); st.State != StateOK || st.CheckpointThrough != 1 {
				t.Fatalf("%s: %+v", why, st)
			}
			l.flush()
			if got := l.checkpointsOf(f.stream); len(got) != 2 || got[1] != 18 {
				t.Fatalf("%s: checkpoints at %v", why, got)
			}
		}
		if done {
			break
		}
	}
	if failed < 6 {
		t.Fatalf("only %d failures", failed)
	}
}

// An origin that left S writes nothing more and nobody delivers its stream.
// Its checkpoint is written again as long as the copy, verified in full, holds
// what it claims; else the old one stays, and with it the knowledge of a loss.
func TestDepartedOriginCheckpoint(t *testing.T) {
	name := func(s record.OriginStream, n int) string { return replicaDirectory(s) + fmt.Sprintf("/s%020d.hfsn", n) }
	for what, c := range map[string]struct {
		damage func(t *testing.T, l *lab, s record.OriginStream)
		again  bool
		state  State
	}{
		"intact": {func(*testing.T, *lab, record.OriginStream) {}, true, StateOK},
		"shorter": {func(t *testing.T, l *lab, s record.OriginStream) {
			if err := l.sim.Unlink(context.Background(), name(s, 2)); err != nil {
				t.Fatal(err)
			}
		}, false, StateLost},
		"damaged": {func(t *testing.T, l *lab, s record.OriginStream) {
			f, err := l.sim.Open(context.Background(), name(s, 1), os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.WriteAt(context.Background(), []byte("xxxx"), 100); err != nil {
				t.Fatal(err)
			}
			_ = f.Close()
		}, false, StateFailed},
	} {
		t.Run(what, func(t *testing.T) {
			l, f := keptLab(t, true)
			fillOwn(t, l, 9)
			l.ingest(f.next())
			l.flush() // 10: through 2
			c.damage(t, l, f.stream)
			l.self.Incarnation = id(61)
			l.mustKeep(l.sim, true, origins[0])
			if st := l.rcv.Status(f.stream); st != (Status{}) {
				t.Fatalf("copy looked at early: %+v", st)
			}
			fillOwn(t, l, 25)
			l.flush()
			l.flush()
			st := l.rcv.Status(f.stream)
			if st.State != c.state || st.CheckpointThrough != 2 || st.Blocked == c.again || st.Pending {
				t.Fatalf("%+v", st)
			}
			if _, err := l.rcv.Ingest(context.Background(), id(30), f.next()); !errors.Is(err, ErrRejected) {
				t.Fatalf("a departed origin's frame: %v", err)
			}
			if !c.again {
				l.wantCheckpoints("copy does not hold it", f.stream, 2, 10)
				if what == "shorter" { // back in S, the loss is still known
					l.mustKeep(l.sim, true)
					if st := l.rcv.Status(f.stream); st.State != StateLost {
						t.Fatalf("back in S: %+v", st)
					}
				}
				return
			}
			l.wantCheckpoints("again", f.stream, 2, 10, 26)
			l.sim.Crash()
			l.mustKeep(l.sim, true)
			if st := l.rcv.Status(f.stream); st.State != StateOK || st.CheckpointThrough != 2 || st.Pending {
				t.Fatalf("back in S: %+v", st)
			}
		})
	}
}

// A copy that is gone as a whole is not made anew for an origin that left.
func TestDepartedOriginWithoutCopy(t *testing.T) {
	l, f := keptLab(t, true)
	ctx := context.Background()
	dir := replicaDirectory(f.stream)
	names, err := listNames(ctx, l.sim, dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		if err := l.sim.Unlink(ctx, dir+"/"+n); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.sim.Rmdir(ctx, dir); err != nil {
		t.Fatal(err)
	}
	l.mustKeep(l.sim, true, origins[0])
	fillOwn(t, l, 17)
	l.flush()
	l.wantCheckpoints("no copy", f.stream, 2)
	if st := l.rcv.Status(f.stream); st.State != StateFailed || !st.Blocked {
		t.Fatalf("%+v", st)
	}
	if err := l.sim.Rmdir(ctx, dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the copy's directory came back: %v", err)
	}
}
