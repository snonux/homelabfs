package receiver

import (
	"bytes"
	"context"
	"os"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// writeRaw creates one private synced file holding data.
func writeRaw(t *testing.T, l *lab, dir, name string, data []byte) {
	t.Helper()
	ctx := context.Background()
	f, err := l.sim.Open(ctx, dir+"/"+name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(ctx, data, 0); err != nil {
		t.Fatal(err)
	}
	if err := f.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := l.sim.SyncDir(ctx, dir); err != nil {
		t.Fatal(err)
	}
}

func TestTornCopyBlocksOnlyThatStream(t *testing.T) {
	l := newLab(t, segment.OriginLimits{})
	f, g := newForeign(t, origins[0]), newForeign(t, origins[1])
	l.ingest(f.next())
	l.ingest(g.next())
	l.flush()
	// f's frame 2 has its full length and a wrong second half (one that is only cut
	// off is set aside: cut_test.go); a stray name sits in the volume's copy tree.
	two := bytes.Clone(f.next())
	clear(two[len(two)/2:])
	writeRaw(t, l, replicaDirectory(f.stream), "s00000000000000000002.hfsn", two)
	writeRaw(t, l, volumeDirectory(f.stream), "stray", []byte("x"))
	l.self.Incarnation = id(61)
	l.open()
	if st := l.rcv.Status(f.stream); st.State != StateFailed {
		t.Fatalf("torn copy not blocked: %+v", st)
	}
	if _, err := l.rcv.Ingest(context.Background(), id(30), f.next()); err == nil {
		t.Fatal("ingest into a torn copy accepted")
	}
	if st := l.rcv.Status(g.stream); st.State != StateOK || st.Through != 1 {
		t.Fatalf("healthy stream affected: %+v", st)
	}
	if rep := l.ingest(g.next()); rep.Action != Appended || rep.Through != 2 {
		t.Fatalf("healthy stream ingest: %+v", rep)
	}
	before := len(l.ownFrames())
	l.flush()
	if len(l.ownFrames()) != before+1 {
		t.Fatal("checkpoint writing stopped by one torn copy")
	}
	if got := l.rcv.Strays(); len(got) != 1 {
		t.Fatalf("stray not reported: %v", got)
	}
}

func TestBatchingIntervalAllowsOneCheckpointPerStream(t *testing.T) {
	l := newLab(t, segment.OriginLimits{})
	l.step = 0
	f := newForeign(t, origins[0])
	l.ingest(f.next())
	l.flush()
	before := len(l.ownFrames())
	l.ingest(f.next())
	l.advance(time.Second - time.Nanosecond)
	l.flush()
	if len(l.ownFrames()) != before || !l.rcv.Status(f.stream).Pending {
		t.Fatal("second checkpoint inside one interval, or pending dropped")
	}
	l.advance(time.Nanosecond)
	l.flush()
	if len(l.ownFrames()) != before+1 || l.rcv.Status(f.stream).CheckpointThrough != 2 {
		t.Fatal("pending checkpoint not written after the interval")
	}
}

func TestReassertionOncePerNewLaunch(t *testing.T) {
	l := newLab(t, segment.OriginLimits{})
	f := newForeign(t, origins[0])
	l.ingest(f.next())
	l.flush()
	// Same launch, copy unchanged: nothing due.
	l.open()
	if l.rcv.Status(f.stream).Pending {
		t.Fatal("same launch re-asserted without progress")
	}
	// New launch, copy unchanged: exactly one re-assertion.
	l.self.Incarnation = id(61)
	l.open()
	if !l.rcv.Status(f.stream).Pending {
		t.Fatal("new launch did not re-assert")
	}
	before := len(l.ownFrames())
	l.flush()
	l.flush()
	frames := l.ownFrames()
	if len(frames) != before+1 || frames[len(frames)-1].Creator != l.self {
		t.Fatalf("re-assertion count %d", len(frames)-before)
	}
}

// fillOwn appends non-checkpoint origin frames to r's own stream until it
// holds total frames, as origin work sharing the stream would.
func fillOwn(t *testing.T, l *lab, total int) {
	t.Helper()
	ctx := context.Background()
	c, err := l.own.Cursor(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	f := &foreign{t: t, stream: l.rcv.cfg.OwnStream}
	for {
		b, _, err := c.Next(ctx)
		if err != nil {
			break
		}
		f.frames = append(f.frames, b)
	}
	for len(f.frames) < total {
		if _, err := l.own.Append(ctx, f.next()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBlockedCheckpointWrittenAfterOwnRollover(t *testing.T) {
	// 16 frames per own instance: the checkpoint budget is 16/8 = 2 frames.
	l := newLab(t, segment.OriginLimits{Instance: segment.Limits{Segments: 16}})
	var fs []*foreign
	for _, o := range origins {
		f := newForeign(t, o)
		l.ingest(f.next())
		fs = append(fs, f)
	}
	l.flush()
	var blocked *foreign
	for _, f := range fs {
		if l.rcv.Status(f.stream).Blocked {
			blocked = f
		}
	}
	if blocked == nil {
		t.Fatal("no checkpoint blocked")
	}
	fillOwn(t, l, 15)
	l.flush()
	if !l.rcv.Status(blocked.stream).Blocked {
		t.Fatal("budget released without a new instance")
	}
	fillOwn(t, l, 16)
	l.flush()
	st := l.rcv.Status(blocked.stream)
	if st.Blocked || st.Pending || st.CheckpointThrough != 1 {
		t.Fatalf("blocked checkpoint not written after rollover: %+v", st)
	}
	if n := len(l.own.Instances()); n != 2 {
		t.Fatalf("own instances %d", n)
	}
	// The new instance's budget holds a second checkpoint.
	other := fs[0]
	if other == blocked {
		other = fs[1]
	}
	l.ingest(other.next())
	l.flush()
	if st := l.rcv.Status(other.stream); st.Blocked || st.CheckpointThrough != 2 {
		t.Fatalf("fresh instance budget not available: %+v", st)
	}
}

func TestCopyAtCapStopsWithoutSkipping(t *testing.T) {
	l := newLab(t, segment.OriginLimits{})
	l.copyLimit = segment.OriginLimits{Instance: segment.Limits{Segments: 2}, Instances: 1}
	l.open()
	f := newForeign(t, origins[0])
	l.ingest(f.next())
	l.ingest(f.next())
	three := f.next()
	if rep := l.ingest(three); rep.Action != Blocked || rep.Through != 2 {
		t.Fatalf("cap: %+v", rep)
	}
	if rep := l.ingest(f.next()); rep.Through != 2 {
		t.Fatalf("frame past the cap stored: %+v", rep)
	}
	if rep := l.ingest(three); rep.Action != Blocked {
		t.Fatalf("cap not sticky: %+v", rep)
	}
	if st := l.rcv.Status(f.stream); st.State != StateCapped || st.Through != 2 {
		t.Fatalf("cap status %+v", st)
	}
}

// Without room on the disk a frame is not taken, a new copy is not begun, and nothing is
// written. It is no cap: with room the same frame is next. A frame that the copy has needs none.
func TestCopyWaitsForRoomOnTheDisk(t *testing.T) {
	l := newLab(t, segment.OriginLimits{})
	var asked []int
	free := true
	l.room = func(size int, _ CopyFrame) bool { asked = append(asked, size); return free }
	l.open()
	f, other := newForeign(t, origins[0]), newForeign(t, origins[1])
	one, two := f.next(), f.next()
	l.ingest(one)
	free = false
	for range 2 {
		if rep := l.ingest(two); rep.Action != Blocked || rep.Through != 1 {
			t.Fatalf("without room: %+v", rep)
		}
	}
	if rep := l.ingest(other.next()); rep.Action != Blocked || l.rcv.Status(other.stream) != (Status{}) {
		t.Errorf("a new copy without room: %+v", rep)
	}
	if rep := l.ingest(one); rep.Action != Duplicate {
		t.Errorf("a frame that is there: %+v", rep)
	}
	if st := l.rcv.Status(f.stream); st.State != StateOK {
		t.Errorf("%+v", st)
	}
	free = true
	if rep := l.ingest(two); rep.Action != Appended || asked[len(asked)-1] != len(two) {
		t.Errorf("with room: %+v, asked %v", rep, asked)
	}
}

// A release and the checkpoints in front of it go into a copy as long as there is room for what a
// trim waits for, an ordinary frame does not, nor one behind it. The status says which one waits.
func TestCopyTakesAReleaseWithoutRoomForOthers(t *testing.T) {
	l := newLab(t, segment.OriginLimits{})
	l.mustKeep(l.sim, true)
	f := newForeign(t, origins[0])
	l.ingest(f.next())
	low := false
	l.rcv.cfg.Room = func(_ int, frame CopyFrame) bool { return frame != Ordinary && low }
	checkpoint, release := f.nextCheckpoint(), f.release()
	want := func(frame []byte, action Action, through uint64, waits CopyFrame) {
		t.Helper()
		rep := l.ingest(frame)
		if st := l.rcv.Status(f.stream); rep.Action != action || st.Through != through || st.TrimWaits != waits || st.State != StateOK {
			t.Fatalf("%+v, %+v", rep, st)
		}
	}
	want(checkpoint, Blocked, 1, CopiedCheckpoint)
	low = true
	want(checkpoint, Appended, 2, Ordinary)
	low = false
	want(release, Blocked, 2, CopiedRelease)
	low = true
	want(release, Appended, 3, Ordinary)
	want(f.next(), Blocked, 3, Ordinary)
	low = false
	release = f.release()
	if rep := l.ingest(release); rep.Action != Hole {
		t.Fatalf("a release behind an ordinary frame: %+v", rep)
	}
}

// With trims off nothing gives room back, so a checkpoint is a frame like others.
func TestCopyTakesNoCheckpointWithTrimsOff(t *testing.T) {
	l := newLab(t, segment.OriginLimits{})
	l.mustKeep(l.sim, false)
	f := newForeign(t, origins[0])
	l.ingest(f.next())
	l.rcv.cfg.Room = func(_ int, frame CopyFrame) bool { return frame != Ordinary }
	if rep := l.ingest(f.nextCheckpoint()); rep.Action != Blocked || l.rcv.Status(f.stream).TrimWaits != Ordinary {
		t.Fatalf("%+v, %+v", rep, l.rcv.Status(f.stream))
	}
}

func TestCutsInAnotherHistoryAreWrittenAbsent(t *testing.T) {
	l := newLab(t, segment.OriginLimits{})
	slot := func(seq byte, serial uint64) *record.SelectedRef {
		cert := record.NormalRef{Stream: streamOf(id(seq)), Sequence: serial, Creator: launchOf(id(seq)), Kind: record.NormalSelectionKind}
		return &record.SelectedRef{Slot: record.OrderedSlot{Authority: record.Hash{1}, Sequencer: launchOf(id(seq)), Serial: serial}, Certificate: cert}
	}
	selected, oldInstalled, oldCheckpoint := slot(30, 5), slot(23, 9), slot(23, 8)
	l.cuts = func(record.OriginStream) (*record.SelectedRef, *record.SelectedRef, *record.SelectedRef) {
		return selected, oldInstalled, oldCheckpoint
	}
	l.open()
	f := newForeign(t, origins[0])
	l.ingest(f.next())
	l.flush()
	rep, _ := l.rcv.Need(context.Background(), f.stream)
	_, fr := frontierOf(t, rep.Checkpoint)
	if fr.Selected == nil || *fr.Selected != *selected || fr.Installed != nil || fr.Checkpoint != nil {
		t.Fatalf("other-history cuts written: %+v", fr)
	}
	// Same history: Installed and Checkpoint are kept.
	installed, ckpt := slot(30, 4), slot(30, 3)
	l.cuts = func(record.OriginStream) (*record.SelectedRef, *record.SelectedRef, *record.SelectedRef) {
		return selected, installed, ckpt
	}
	l.open()
	l.ingest(f.next())
	l.flush()
	rep, _ = l.rcv.Need(context.Background(), f.stream)
	if _, fr := frontierOf(t, rep.Checkpoint); fr.Installed == nil || *fr.Installed != *installed || fr.Checkpoint == nil || *fr.Checkpoint != *ckpt {
		t.Fatalf("same-history cuts dropped: %+v", fr)
	}
}

func TestDecreasingCheckpointOfOneLaunchIsNotEvidence(t *testing.T) {
	l := newLab(t, segment.OriginLimits{})
	f := newForeign(t, origins[0])
	l.ingest(f.next())
	l.ingest(f.next())
	l.flush()
	first, _ := record.NormalReference(f.frames[0])
	seq := uint64(len(l.ownFrames()) + 1)
	b, err := record.EncodeNormal(record.NormalRecord{Stream: ownStream(), Sequence: seq, Operation: id(77), Creator: l.self, Payload: record.NormalFrontier{
		Stream: f.stream, Received: 1, Durable: 1,
		Sources: []record.SourceCoverage{{Stream: f.stream, Holder: l.self, Through: 1, Last: first}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.own.Append(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	l.open()
	if st := l.rcv.Status(f.stream); st.CheckpointThrough != 2 || st.Pending {
		t.Fatalf("decreasing checkpoint taken as evidence: %+v", st)
	}
}
