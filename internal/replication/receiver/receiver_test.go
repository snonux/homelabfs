package receiver

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

func id(n byte) record.UUID { return record.UUID{0: n, 15: n} }

// Node ids: r=10 is the receiver; o1..o3=21..23 are outside origins; 30 is a
// further replica; 40 is a node outside S.
var (
	selfNode = id(10)
	origins  = []record.UUID{id(21), id(22), id(23)}
)

func authority() record.NormalAuthority {
	return record.NormalAuthority{
		Cluster:  id(1),
		Admitted: []record.UUID{selfNode, id(21), id(22), id(23), id(30)},
		Volumes: []record.NormalVolume{{
			Volume: id(2), Generation: id(3), Configuration: id(4), Epoch: 1,
			Replicas: []record.UUID{selfNode, id(23), id(30)},
		}},
	}
}

func streamOf(origin record.UUID) record.OriginStream {
	return record.OriginStream{Cluster: id(1), Volume: id(2), Generation: id(3), Configuration: id(4), Epoch: 1, Origin: origin, Journal: id(50)}
}

func launchOf(node record.UUID) record.Launch { return record.Launch{Node: node, Incarnation: id(60)} }

// foreign builds a contiguous foreign stream of alternating OriginOpen and
// OriginSeal frames, so every frame from next is a non-checkpoint frame.
type foreign struct {
	t      *testing.T
	stream record.OriginStream
	frames [][]byte
}

func newForeign(t *testing.T, origin record.UUID) *foreign {
	return &foreign{t: t, stream: streamOf(origin)}
}

func (f *foreign) record(n uint64) record.NormalRecord {
	r := record.NormalRecord{Stream: f.stream, Sequence: n, Operation: id(byte(80 + n)), Creator: launchOf(f.stream.Origin)}
	if n == 1 {
		r.Payload = record.OriginOpen{Segment: id(70), MaximumBytes: 1024}
		return r
	}
	prev, err := record.NormalReference(f.frames[n-2])
	if err != nil {
		f.t.Fatal(err)
	}
	if prev.Kind != record.NormalSeal {
		r.Payload = record.OriginSeal{Segment: id(70), First: n - 1, Last: n - 1, Bytes: uint64(len(f.frames[n-2])), SHA256: prev.SHA256}
		return r
	}
	r.Payload = record.OriginOpen{Segment: id(70), Previous: &prev, MaximumBytes: 1024}
	return r
}

func (f *foreign) encode(r record.NormalRecord) []byte {
	b, err := record.EncodeNormal(r)
	if err != nil {
		f.t.Fatal(err)
	}
	return b
}

// next appends one more non-checkpoint frame and returns its bytes.
func (f *foreign) next() []byte {
	b := f.encode(f.record(uint64(len(f.frames) + 1)))
	f.frames = append(f.frames, b)
	return b
}

// nextCheckpoint appends a top-level NormalFrontier (the origin's own
// checkpoint frame) and returns its bytes.
func (f *foreign) nextCheckpoint() []byte {
	n := uint64(len(f.frames) + 1)
	b := f.encode(record.NormalRecord{Stream: f.stream, Sequence: n, Operation: id(byte(80 + n)), Creator: launchOf(f.stream.Origin), Payload: record.NormalFrontier{Stream: streamOf(id(30))}})
	f.frames = append(f.frames, b)
	return b
}

type lab struct {
	t     *testing.T
	sim   *vfs.Simulator
	own   *segment.OriginSource
	limit segment.OriginLimits
	self  record.Launch
	rcv   *Receiver
	clock time.Time
	// step is how far each Now call advances the clock; zero freezes it so a
	// test controls the batching interval with advance.
	step      time.Duration
	copyLimit segment.OriginLimits
	cuts      func(record.OriginStream) (*record.SelectedRef, *record.SelectedRef, *record.SelectedRef)
}

func ownStream() record.OriginStream { return streamOf(selfNode) }

func mkdirs(t *testing.T, b segment.Backend, dir string) {
	t.Helper()
	cur := "."
	for _, part := range strings.Split(dir, "/") {
		next := path.Join(cur, part)
		if err := b.Mkdir(context.Background(), next, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			t.Fatal(err)
		}
		if err := b.SyncDir(context.Background(), cur); err != nil {
			t.Fatal(err)
		}
		cur = next
	}
}

func newLab(t *testing.T, limit segment.OriginLimits) *lab {
	t.Helper()
	sim, err := vfs.NewSimulator(vfs.Config{DataLoss: vfs.Lose, NamespaceLoss: vfs.Lose})
	if err != nil {
		t.Fatal(err)
	}
	mkdirs(t, sim, segment.OriginDirectory(ownStream()))
	l := &lab{t: t, sim: sim, limit: limit, self: launchOf(selfNode), clock: time.Unix(1000, 0), step: time.Hour}
	l.open()
	return l
}

// open (re)opens the own stream and the receiver from durable state only.
func (l *lab) open() {
	l.t.Helper()
	ctx := context.Background()
	own, err := segment.OpenRollingOriginSource(ctx, l.sim, ownStream(), l.limit)
	if err != nil {
		l.t.Fatal(err)
	}
	l.own = own
	rcv, err := Open(ctx, Config{
		Backend: l.sim, Self: l.self, Authority: authority(), Volume: id(2),
		Own: own, OwnStream: ownStream(), OwnLimits: l.limit, CopyLimits: l.copyLimit,
		Cuts: l.cuts, Interval: time.Second, Now: l.now,
	})
	if err != nil {
		l.t.Fatal(err)
	}
	l.rcv = rcv
}

func (l *lab) now() time.Time { l.clock = l.clock.Add(l.step); return l.clock }

func (l *lab) advance(d time.Duration) { l.clock = l.clock.Add(d) }

func (l *lab) ingest(frame []byte) Reply {
	l.t.Helper()
	rep, err := l.rcv.Ingest(context.Background(), id(30), frame)
	if err != nil {
		l.t.Fatal(err)
	}
	return rep
}

func (l *lab) flush() {
	l.t.Helper()
	if err := l.rcv.Flush(context.Background()); err != nil {
		l.t.Fatal(err)
	}
}

// ownFrames returns every decoded frame of r's own stream.
func (l *lab) ownFrames() []record.NormalRecord {
	l.t.Helper()
	c, err := l.own.Cursor(context.Background(), nil)
	if err != nil {
		l.t.Fatal(err)
	}
	var out []record.NormalRecord
	for {
		b, _, err := c.Next(context.Background())
		if err != nil {
			return out
		}
		r, err := record.DecodeNormal(b)
		if err != nil {
			l.t.Fatal(err)
		}
		out = append(out, r)
	}
}

func frontierOf(t *testing.T, b []byte) (record.NormalRecord, record.NormalFrontier) {
	t.Helper()
	r, err := record.DecodeNormal(b)
	if err != nil {
		t.Fatal(err)
	}
	f, ok := r.Payload.(record.NormalFrontier)
	if !ok {
		t.Fatalf("checkpoint payload %T", r.Payload)
	}
	return r, f
}

func TestDuplicateFrameIsNoOp(t *testing.T) {
	l := newLab(t, segment.OriginLimits{})
	f := newForeign(t, origins[0])
	one, two := f.next(), f.next()
	if rep := l.ingest(one); rep.Action != Appended || rep.Through != 1 {
		t.Fatalf("first frame: %+v", rep)
	}
	l.ingest(two)
	l.flush()
	before := len(l.ownFrames())
	for _, frame := range [][]byte{one, two} {
		rep := l.ingest(frame)
		if rep.Action != Duplicate || rep.Through != 2 {
			t.Fatalf("duplicate: %+v", rep)
		}
		_, fr := frontierOf(t, rep.Checkpoint)
		if fr.Durable != 2 || fr.Stream != f.stream {
			t.Fatalf("duplicate reply checkpoint %+v", fr)
		}
	}
	l.flush()
	if after := len(l.ownFrames()); after != before {
		t.Fatalf("duplicate wrote %d own frames", after-before)
	}
	if st := l.rcv.Status(f.stream); st.State != StateOK || st.Through != 2 || st.Pending {
		t.Fatalf("status after duplicates %+v", st)
	}
}

func TestConflictingFrameIsQuarantined(t *testing.T) {
	l := newLab(t, segment.OriginLimits{})
	f := newForeign(t, origins[0])
	one := f.next()
	l.ingest(one)
	r := f.record(1)
	r.Operation = id(99)
	changed := f.encode(r)
	rep := l.ingest(changed)
	if rep.Action != Conflict {
		t.Fatalf("conflict not reported: %+v", rep)
	}
	q, err := l.rcv.Quarantined(context.Background(), f.stream)
	if err != nil || len(q) != 1 || !bytes.Equal(q[0], changed) {
		t.Fatalf("conflicting bytes not preserved: %v %d", err, len(q))
	}
	// The copy keeps the original bytes and ingest for s stops.
	if rep := l.ingest(f.next()); rep.Action != Conflict || rep.Through != 1 {
		t.Fatalf("ingest continued after conflict: %+v", rep)
	}
	if rep := l.ingest(one); rep.Action != Conflict {
		t.Fatalf("original bytes accepted after conflict: %+v", rep)
	}
	l.sim.Crash()
	l.self.Incarnation = id(61)
	l.open()
	if st := l.rcv.Status(f.stream); st.State != StateConflict || st.Through != 1 {
		t.Fatalf("conflict lost on restart: %+v", st)
	}
	// Another stream is unaffected.
	g := newForeign(t, origins[1])
	if rep := l.ingest(g.next()); rep.Action != Appended {
		t.Fatalf("conflict blocked other stream: %+v", rep)
	}
}

func TestGapLeadsToNeed(t *testing.T) {
	l := newLab(t, segment.OriginLimits{})
	f := newForeign(t, origins[0])
	l.ingest(f.next())
	l.flush()
	f.next()
	three := f.next()
	rep := l.ingest(three)
	if rep.Action != Hole || rep.HoleAt != 2 || rep.Through != 1 {
		t.Fatalf("hole: %+v", rep)
	}
	_, fr := frontierOf(t, rep.Checkpoint)
	if fr.Durable != 1 || len(fr.Sources) != 1 || fr.Sources[0].Through != 1 {
		t.Fatalf("need checkpoint %+v", fr)
	}
	if st := l.rcv.Status(f.stream); st.Through != 1 || st.State != StateHole || st.HoleAt != 2 {
		t.Fatalf("hole frame stored or state wrong: %+v", st)
	}
	// Filling the hole resumes ingest.
	if rep := l.ingest(f.frames[1]); rep.Action != Appended || rep.Through != 2 {
		t.Fatalf("fill: %+v", rep)
	}
	if st := l.rcv.Status(f.stream); st.State != StateOK || st.HoleAt != 0 {
		t.Fatalf("fill left hole state: %+v", st)
	}
	if rep := l.ingest(three); rep.Action != Appended || rep.Through != 3 {
		t.Fatalf("after fill: %+v", rep)
	}
}

func TestNeedForUnknownCopyWritesDurableZero(t *testing.T) {
	l := newLab(t, segment.OriginLimits{})
	s := streamOf(origins[1])
	rep, err := l.rcv.Need(context.Background(), s)
	if err != nil || rep.Checkpoint != nil || rep.HoleAt != 1 {
		t.Fatalf("need before checkpoint: %+v %v", rep, err)
	}
	l.flush()
	rep, err = l.rcv.Need(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	rec, fr := frontierOf(t, rep.Checkpoint)
	if fr.Durable != 0 || len(fr.Sources) != 0 || rec.Creator != l.self || rec.Stream != ownStream() {
		t.Fatalf("durable-zero checkpoint %+v %+v", rec, fr)
	}
	frames := l.ownFrames()
	if len(frames) != 2 {
		t.Fatalf("own stream frames %d", len(frames))
	}
	if _, ok := frames[0].Payload.(record.OriginOpen); !ok {
		t.Fatalf("own stream not opened with OriginOpen: %T", frames[0].Payload)
	}
	// Only one Durable=0 checkpoint per stream and launch.
	if _, err := l.rcv.Need(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	l.flush()
	if len(l.ownFrames()) != 2 {
		t.Fatal("second durable-zero checkpoint written")
	}
}

func TestCheckpointSurvivesCrashBetweenFrameAndCheckpointSync(t *testing.T) {
	l := newLab(t, segment.OriginLimits{})
	f := newForeign(t, origins[0])
	l.ingest(f.next())
	l.ingest(f.next())
	l.flush()
	l.ingest(f.next()) // frame 3 synced; its checkpoint never written
	l.sim.Crash()
	l.self.Incarnation = id(61)
	l.open()
	st := l.rcv.Status(f.stream)
	if st.Through != 3 || st.CheckpointThrough != 2 || !st.Pending || st.State != StateOK {
		t.Fatalf("restart status %+v", st)
	}
	l.flush()
	rep, err := l.rcv.Need(context.Background(), f.stream)
	if err != nil {
		t.Fatal(err)
	}
	rec, fr := frontierOf(t, rep.Checkpoint)
	last, _ := record.NormalReference(f.frames[2])
	if rec.Creator != l.self || fr.Durable != 3 || fr.Sources[0].Holder != l.self || fr.Sources[0].Last != last {
		t.Fatalf("copy did not win over stale checkpoint: %+v %+v", rec, fr)
	}
	// A crash after the checkpoint sync keeps it.
	l.sim.Crash()
	l.self.Incarnation = id(62)
	l.open()
	if st := l.rcv.Status(f.stream); st.CheckpointThrough != 3 || st.Through != 3 {
		t.Fatalf("synced checkpoint lost: %+v", st)
	}
}

func TestLostCopyStopsAssertingCoverage(t *testing.T) {
	l := newLab(t, segment.OriginLimits{})
	f := newForeign(t, origins[0])
	l.ingest(f.next())
	l.ingest(f.next())
	l.flush()
	// Lose the copy's directory (lost disk) and restart under the same launch.
	dir := replicaDirectory(f.stream)
	for _, n := range []string{"s00000000000000000002.hfsn", "s00000000000000000001.hfsn"} {
		if err := l.sim.Unlink(context.Background(), dir+"/"+n); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.sim.SyncDir(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	l.open()
	if st := l.rcv.Status(f.stream); st.State != StateLost || st.Through != 0 {
		t.Fatalf("lost coverage not reported: %+v", st)
	}
	// A hole while LOST is still recorded for the need.
	if rep := l.ingest(f.frames[1]); rep.Action != Hole {
		t.Fatalf("hole while lost: %+v", rep)
	}
	if st := l.rcv.Status(f.stream); st.State != StateLost || st.HoleAt != 1 {
		t.Fatalf("hole not recorded while lost: %+v", st)
	}
	// Lost bytes end this launch's assertions for s, even past the old Through.
	before := len(l.ownFrames())
	l.ingest(f.frames[0])
	l.ingest(f.frames[1])
	l.ingest(f.next())
	l.flush()
	if st := l.rcv.Status(f.stream); st.Through != 3 || st.HoleAt != 0 {
		t.Fatalf("refill status %+v", st)
	}
	if len(l.ownFrames()) != before {
		t.Fatal("lost launch asserted coverage again")
	}
	// A new launch re-verifies and re-asserts.
	l.self.Incarnation = id(61)
	l.open()
	l.flush()
	rep, _ := l.rcv.Need(context.Background(), f.stream)
	if rec, fr := frontierOf(t, rep.Checkpoint); rec.Creator != l.self || fr.Durable != 3 {
		t.Fatalf("re-assertion %+v %+v", rec, fr)
	}
}

func TestCheckpointOnlyIngestDoesNotTriggerCheckpoint(t *testing.T) {
	l := newLab(t, segment.OriginLimits{})
	f := newForeign(t, origins[0])
	l.ingest(f.next())
	l.flush()
	before := len(l.ownFrames())
	if rep := l.ingest(f.nextCheckpoint()); rep.Action != Appended || rep.Through != 2 {
		t.Fatalf("checkpoint frame ingest %+v", rep)
	}
	l.flush()
	if len(l.ownFrames()) != before {
		t.Fatal("checkpoint-only progress wrote a checkpoint")
	}
	l.ingest(f.next())
	l.flush()
	if len(l.ownFrames()) != before+1 {
		t.Fatal("real progress wrote no checkpoint")
	}
}

func TestCheckpointBudgetBlocksUntilRollover(t *testing.T) {
	// 16 frames per own instance: the checkpoint budget is 16/8 = 2 frames.
	l := newLab(t, segment.OriginLimits{Instance: segment.Limits{Segments: 16}})
	var fs []*foreign
	for _, o := range origins {
		f := newForeign(t, o)
		l.ingest(f.next())
		fs = append(fs, f)
	}
	l.flush()
	blocked := 0
	for _, f := range fs {
		st := l.rcv.Status(f.stream)
		if st.Blocked {
			blocked++
			if !st.Pending || st.CheckpointThrough != 0 {
				t.Fatalf("blocked checkpoint dropped: %+v", st)
			}
		}
	}
	if blocked != 1 || len(l.ownFrames()) != 3 {
		t.Fatalf("budget: blocked=%d own=%d", blocked, len(l.ownFrames()))
	}
	// Ingest continues while blocked.
	if rep := l.ingest(fs[0].next()); rep.Action != Appended {
		t.Fatalf("ingest stopped by checkpoint budget: %+v", rep)
	}
}

func TestRejectsBeforeAppend(t *testing.T) {
	l := newLab(t, segment.OriginLimits{})
	ctx := context.Background()
	other := newForeign(t, origins[0])
	other.stream.Volume = id(9)
	self := newForeign(t, selfNode)
	outside := newForeign(t, id(40))
	cases := map[string]struct {
		fwd   record.UUID
		frame []byte
	}{
		"other volume":    {id(30), other.next()},
		"own stream":      {id(30), self.next()},
		"origin not in S": {id(30), outside.next()},
		"forwarder not S": {id(40), newForeign(t, origins[0]).next()},
		"garbage":         {id(30), []byte("not a frame")},
	}
	for name, c := range cases {
		if _, err := l.rcv.Ingest(ctx, c.fwd, c.frame); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if len(l.ownFrames()) != 0 {
		t.Fatal("rejected frames changed state")
	}
}

func TestValidateCheckpointShape(t *testing.T) {
	f := newForeign(t, origins[0])
	f.next()
	last, _ := record.NormalReference(f.frames[0])
	self := launchOf(selfNode)
	good := func() record.NormalRecord {
		return record.NormalRecord{Stream: ownStream(), Sequence: 2, Operation: id(5), Creator: self, Payload: record.NormalFrontier{
			Stream: f.stream, Received: 1, Durable: 1,
			Sources: []record.SourceCoverage{{Stream: f.stream, Holder: self, Through: 1, Last: last}},
		}}
	}
	if _, err := ValidateCheckpoint(good()); err != nil {
		t.Fatal(err)
	}
	sel := &record.SelectedRef{Slot: record.OrderedSlot{Serial: 1}}
	mutants := map[string]func(*record.NormalFrontier, *record.NormalRecord){
		"holder not creator": func(fr *record.NormalFrontier, _ *record.NormalRecord) { fr.Sources[0].Holder.Incarnation = id(1) },
		"through not durable": func(fr *record.NormalFrontier, _ *record.NormalRecord) {
			fr.Durable, fr.Received = 2, 2
		},
		"visible set": func(fr *record.NormalFrontier, _ *record.NormalRecord) { fr.Visible = sel; fr.Selected = sel },
		"acceptances": func(fr *record.NormalFrontier, _ *record.NormalRecord) { fr.Acceptances = []record.NormalRef{last} },
		"no sources":  func(fr *record.NormalFrontier, _ *record.NormalRecord) { fr.Sources = nil },
		"dependencies": func(fr *record.NormalFrontier, _ *record.NormalRecord) {
			fr.Sources[0].Dependencies = []record.NormalRef{last}
		},
		"own stream":        func(fr *record.NormalFrontier, _ *record.NormalRecord) { fr.Stream = ownStream() },
		"installed no sel":  func(fr *record.NormalFrontier, _ *record.NormalRecord) { fr.Installed = sel },
		"zero with sources": func(fr *record.NormalFrontier, _ *record.NormalRecord) { fr.Durable, fr.Received = 0, 0 },
	}
	for name, mutate := range mutants {
		r := good()
		fr := r.Payload.(record.NormalFrontier)
		fr.Sources = append([]record.SourceCoverage(nil), fr.Sources...)
		mutate(&fr, &r)
		r.Payload = fr
		if _, err := ValidateCheckpoint(r); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

type approval struct{ ok bool }

func (a approval) ApproveResync(record.OriginStream, record.Hash) error {
	if !a.ok {
		return errors.New("not approved")
	}
	return nil
}

func TestUnknownBaseGoesToGatedDestination(t *testing.T) {
	l := newLab(t, segment.OriginLimits{})
	ctx := context.Background()
	f := newForeign(t, origins[0])
	l.ingest(f.next())
	base := []byte("pinned verified closure checkpoint")
	if _, err := l.rcv.StageGatedBase(ctx, f.stream, base, nil); err == nil {
		t.Fatal("ungated base accepted without a transition")
	}
	if _, err := l.rcv.StageGatedBase(ctx, f.stream, base, approval{}); err == nil {
		t.Fatal("refused transition accepted")
	}
	name, err := l.rcv.StageGatedBase(ctx, f.stream, base, approval{ok: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(name, "replica-gated-v3/") {
		t.Fatalf("gated base outside private destination: %s", name)
	}
	if st := l.rcv.Status(f.stream); st.Through != 1 || st.Pending != true {
		t.Fatalf("gated base changed copy or coverage: %+v", st)
	}
}
