package normalnode

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/retention"
)

// trimWorld is a catchUpWorld whose node B may trim: its current own stream,
// one of an earlier lifetime and its copy of C's stream. Each has a sealed
// first instance and an open second one, and every node has every frame.
type trimWorld struct {
	*catchUpWorld
	earlier record.OriginStream
	streams map[record.OriginStream]int // to the node that wrote it
	leases  atomic.Int64
	// published is the closure checkpoint of this lifetime: a holder that names
	// a new one in every pass is never trimmed.
	published *record.ClosureCheckpoint
}

const trimFrames = 134 // more than one instance of trimLimits

// trimLimits allow 16 checkpoints per instance. A node that has used them up
// writes no more until its stream rolls, and then no release is ever discharged.
var trimLimits = segment.OriginLimits{Instance: segment.Limits{Segments: 128, Bytes: 1 << 20}, Instances: 32}

func newTrimWorld(t *testing.T, seed uint64) *trimWorld {
	t.Helper()
	return newTrimWorldWith(t, seed, trimLimits)
}

// newTrimWorldWith is newTrimWorld with other limits for the streams and
// copies of A and B.
func newTrimWorldWith(t *testing.T, seed uint64, replicas segment.OriginLimits) *trimWorld {
	t.Helper()
	w := &trimWorld{streams: map[record.OriginStream]int{}}
	// A pass that is cut starts again behind the last checkpoint. The first frames are
	// awaited without one, so a machine that needs longer for them would send for ever.
	o := CatchUpOptions{Interval: 10 * time.Millisecond, Retention: &CatchUpRetention{Leases: w}, pass: gcWait}
	w.catchUpWorld = newCatchUpWorldWith(t, seed, o, trimLimits, func(c *catchUpWorld) {
		w.earlier = originStream(c.w.authority, c.w.nodes[roleB].launch.Node, id(210))
		w.streams[w.earlier] = roleB
		w.writeEarlier(c)
		for _, m := range []int{roleA, roleB} {
			c.w.nodes[m].r.roles.cfg.Journals = NewSharedJournals(c.disks[m], replicas)
		}
	})
	for m := range w.svc {
		w.streams[w.own(m).Stream()] = m
	}
	w.write(roleB, trimFrames) // first: B's checkpoints then lie in its second instance
	w.write(roleA, trimFrames)
	w.write(roleC, trimFrames)
	w.openAll()
	for _, svc := range w.svc {
		svc.step(t.Context()) // now it knows its replicas
	}
	w.await("every frame everywhere", w.arrived) // one checkpoint for all of them
	w.until("the checkpoints", w.covered)
	for m := range w.svc {
		w.lookedAtAll(m) // as after the first round of trimAll, which these tests do not run
	}
	return w
}

// lookedAtAll says that a pass of m has looked at each of its streams (trim_hold.go). A test that
// restarts a node says it again, if it is not about the time before that.
func (w *trimWorld) lookedAtAll(m int) { w.svc[m].looked(w.svc[m].current().targets()) }

// lookAfterRestart runs one round of B after a restart. The first round ends as blocked and
// does not count; later rounds in the caller count once the others have told this lifetime
// how far they are.
func (w *trimWorld) lookAfterRestart() {
	w.svc[roleB].trimAll(w.w.t.Context())
}

func (w *trimWorld) writeEarlier(c *catchUpWorld) {
	t := c.w.t
	if err := makeOriginDirectory(t.Context(), c.disks[roleB], w.earlier); err != nil {
		t.Fatal(err)
	}
	src, err := segment.OpenRollingOriginSource(t.Context(), c.disks[roleB], w.earlier, trimLimits)
	if err != nil {
		t.Fatal(err)
	}
	for n := range uint64(trimFrames) {
		if _, err := src.Append(t.Context(), ownFrame(t, w.earlier, n+1)); err != nil {
			t.Fatal(err)
		}
	}
}

// arrived reports that every node has every written frame of the others.
func (w *trimWorld) arrived() bool {
	for m, svc := range w.svc {
		for stream, origin := range w.streams {
			if m != origin && svc.current().receiver.Status(stream).Through < trimFrames {
				return false
			}
		}
	}
	return true
}

// covered reports that every node's durable checkpoints of every stream reach
// its last owed frame, and that B knows them.
func (w *trimWorld) covered() bool {
	for m, s := range w.svc {
		o, ok := s.DeliveryObservation()
		if !ok || !o.Converged {
			return false
		}
		for stream, origin := range w.streams {
			if m == origin || m == roleB {
				continue
			}
			if p := w.svc[roleB].transport.table.checkpoint(w.w.nodes[m].launch, stream); p == nil || durableOf(w.w.t, p) < trimFrames {
				return false
			}
		}
	}
	r := w.svc[roleB].current().receiver
	return r.Status(w.own(roleC).Stream()).CheckpointThrough >= trimFrames && r.Status(w.own(roleA).Stream()).CheckpointThrough >= trimFrames
}

func durableOf(t *testing.T, frame []byte) uint64 {
	t.Helper()
	r, err := record.DecodeNormal(frame)
	if err != nil {
		t.Fatal(err)
	}
	return r.Payload.(record.NormalFrontier).Durable
}

// Acquire implements RetentionLeaser: a checkpoint that covers and archives all
// that every origin had written when it was published.
func (w *trimWorld) Acquire(ctx context.Context, _ record.UUID) (RetentionLease, error) {
	var lease record.UUID
	sum := sha256.Sum256(binary.BigEndian.AppendUint64(nil, uint64(w.leases.Add(1))))
	copy(lease[:], sum[:])
	lease[6], lease[8] = lease[6]&0x0f|0x40, lease[8]&0x3f|0x80
	if w.published == nil {
		m, err := w.manifest(ctx)
		if err != nil {
			return nil, err
		}
		w.published = &m
	}
	m := *w.published
	raw, err := record.EncodeClosureCheckpoint(m)
	if err != nil {
		return nil, err
	}
	d, err := record.ClosureCheckpointDigest(m)
	return trimLease{RetentionEvidence{Lease: lease, Checkpoint: d, Manifest: raw, Surveyed: allSurveyed(), Holds: gcNoHolds{}}}, err
}

type trimLease struct{ ev RetentionEvidence }

func (l trimLease) Evidence() RetentionEvidence { return l.ev }
func (l trimLease) VerifyArchive(_ context.Context, _ record.OriginStream, from, through uint64) error {
	if from == 0 || from > through {
		return fmt.Errorf("archive of %d to %d", from, through)
	}
	return nil
}
func (l trimLease) Release(context.Context) error { return nil }

func (w *trimWorld) manifest(ctx context.Context) (record.ClosureCheckpoint, error) {
	a := w.w.authority
	h, err := record.NormalAuthorityHash(a)
	if err != nil {
		return record.ClosureCheckpoint{}, err
	}
	artifact := func(name string) record.ArtifactRef {
		return record.ArtifactRef{Name: name, Length: 1, SHA256: record.Hash{1}, ChunkSize: record.ClosureChunkSize, ChunkRoot: record.Hash{2}}
	}
	sequencer := w.own(roleA).Stream()
	ref := func(seq uint64, kind uint16) record.NormalRef {
		return record.NormalRef{Stream: sequencer, Sequence: seq, Creator: a.Sequencer, Kind: kind, SHA256: sha256.Sum256([]byte{byte(seq)})}
	}
	k := record.SelectedRef{Slot: record.OrderedSlot{Authority: h, Sequencer: a.Sequencer, Serial: 1}, Certificate: ref(4, record.NormalSelectionKind)}
	m := record.ClosureCheckpoint{Checkpoint: id(200), Cluster: a.Cluster, Closure: a.Closure, Authority: h, Cut: k,
		Volumes: []record.VolumeCut{{Volume: a.Volumes[0].Volume, Generation: a.Volumes[0].Generation, Cut: k}},
		Slots: []record.SlotMapping{{Serial: 1, Selection: ref(4, record.NormalSelectionKind), Grant: ref(1, record.NormalGrantKind),
			Fragment: ref(2, record.NormalFragmentKind), Choice: ref(3, record.NormalChoiceKind)}},
		IssuedThrough: 1, Baseline: artifact("baseline"), Catalog: record.Hash{3}, Payload: record.Hash{4}, Ledgers: record.Hash{5}}
	var streams []record.OriginStream
	for s := range w.streams {
		streams = append(streams, s)
	}
	slices.SortFunc(streams, compareStreams)
	for i, s := range streams {
		last, err := w.lastOf(ctx, s)
		if err != nil {
			return m, err
		}
		if last == nil {
			m.Sources = append(m.Sources, record.SourceCut{Stream: s, Anchor: 1})
			continue
		}
		m.Sources = append(m.Sources, record.SourceCut{Stream: s, Anchor: 1, Through: last.Sequence, Last: last})
		m.Archive = append(m.Archive, record.ArchiveRef{Stream: s, First: 1, Last: last.Sequence, Artifact: artifact(fmt.Sprintf("archive-%d", i))})
	}
	return m, nil
}

// lastOf is the last frame on the disk of the node that wrote s.
func (w *trimWorld) lastOf(ctx context.Context, s record.OriginStream) (last *record.NormalRef, err error) {
	disk := w.disks[w.streams[s]].Simulator // past the hook of the trim's steps
	err = segment.ScanOriginSource(ctx, disk, s, trimLimits, func(ref record.NormalRef, _ []byte) error {
		last = &ref
		return nil
	})
	return last, err
}

// Kinds of streams that B holds.
const (
	kindOwn = iota
	kindEarlier
	kindCopy
	trimKinds
)

func (w *trimWorld) kind(k int) record.OriginStream {
	return []record.OriginStream{w.own(roleB).Stream(), w.earlier, w.own(roleC).Stream()}[k]
}

// pass runs one pass of B on s.
func (w *trimWorld) pass(s record.OriginStream) gcPass {
	svc := w.svc[roleB]
	target := gcTarget{stream: s}
	if s.Origin != svc.self.Node {
		target.copies = svc.current().receiver
	}
	p := svc.current().trims.passOn(w.w.t.Context(), target)
	svc.recordTrim(s, p)
	return p
}

// layout is what a fresh read-only look at B's files of s finds.
func (w *trimWorld) layout(s record.OriginStream) (anchors, frames int, lowest uint64) {
	w.w.t.Helper()
	dir := segment.OriginDirectory(s)
	if w.streams[s] != roleB {
		dir = "replica-v3" + dir[len("origin-v3"):]
	}
	names, err := journalFiles(w.w.t.Context(), w.disks[roleB].Simulator, dir)
	if err != nil {
		w.w.t.Fatal(err)
	}
	for _, name := range names {
		var n uint64
		switch name[0] {
		case 'a':
			anchors++
		case 's':
			if _, err := fmt.Sscanf(name, "s%d.hfsn", &n); err != nil {
				w.w.t.Fatal(err)
			}
			frames++
			if lowest == 0 || n < lowest {
				lowest = n
			}
		}
	}
	return anchors, frames, lowest
}

func journalFiles(ctx context.Context, b segment.Backend, dir string) (names []string, err error) {
	d, err := b.OpenDir(ctx, dir)
	if err != nil {
		return nil, err
	}
	for {
		entries, rerr := d.ReadDir(ctx, 64)
		for _, e := range entries {
			names = append(names, e.Name)
		}
		if rerr != nil {
			return names, d.Close()
		}
	}
}

func (w *trimWorld) trimmed(s record.OriginStream) bool {
	anchors, _, lowest := w.layout(s)
	return anchors > 0 && lowest > uint64(trimLimits.Instance.Segments)
}

// finish runs passes until s is trimmed, and lets the others write their
// checkpoints in between.
func (w *trimWorld) finish(s record.OriginStream) {
	w.w.t.Helper()
	var p gcPass
	deadline := time.Now().Add(gcWait)
	for !w.trimmed(s) {
		if p = w.pass(s); p.stop != nil || time.Now().After(deadline) {
			for m, s := range w.svc {
				if m != roleB {
					w.w.t.Logf("node %d on B's stream: %+v", m, s.current().receiver.Status(w.own(roleB).Stream()))
				}
			}
			w.w.t.Fatalf("never trimmed: err %v, stop %v, blocked %v, undischarged %d; reports %v", p.err, p.stop, p.blocked, len(p.trim.Undischarged), w.reports[roleB])
		}
		w.tick()
	}
}

// relaunch ends B's service as the end of its process does, with or without a
// power loss, and starts one that writes a new journal.
func (w *trimWorld) relaunch(crash bool) {
	w.w.t.Helper()
	w.relaunchAs(id(211), crash)
}

func (w *trimWorld) relaunchAs(journal record.UUID, crash bool) {
	t := w.w.t
	t.Helper()
	if err := w.svc[roleB].Close(); err != nil {
		t.Fatal(err)
	}
	if crash {
		w.disks[roleB].Crash()
	}
	n := w.w.nodes[roleB]
	n.r.roles.cfg.Journal = journal
	n.r.roles.cfg.Journals = NewSharedJournals(w.disks[roleB], trimLimits)
	w.w.install()
	w.startService(roleB)
	for _, s := range w.svc {
		s.step(t.Context())
	}
	w.streams[w.own(roleB).Stream()] = roleB
	w.published = nil
	w.openAll()
}

// B trims a stream of each kind: the first pass only writes the release frame,
// and nothing is unlinked while C has not made it durable. Afterwards all
// streams go on.
func TestTrimEachKind(t *testing.T) {
	for kind := range trimKinds {
		t.Run(fmt.Sprint(kind), func(t *testing.T) {
			t.Parallel()
			w := newTrimWorld(t, uint64(300+kind))
			s := w.kind(kind)
			_, before, _ := w.layout(s)
			for i := range 20 {
				if p := w.pass(s); !errors.Is(p.err, retention.ErrNotDischarged) {
					t.Fatalf("pass %d: %+v", i, p)
				}
				w.svc[roleA].step(t.Context()) // C writes no checkpoint
				w.svc[roleB].step(t.Context())
				time.Sleep(time.Millisecond)
			}
			if !slices.ContainsFunc(w.svc[roleB].journals.frames.kept(), func(f sentFrame) bool { return isReleaseOf(w.svc[roleB].self, f.frame) }) {
				t.Error("the release is not among what goes before a DURABLE (own_frames.go)")
			}
			if anchors, frames, _ := w.layout(s); anchors != 0 || frames < before {
				t.Fatalf("%d anchors, %d of %d frames before C has the release", anchors, frames, before)
			}
			w.finish(s)
			for m := range w.svc {
				w.write(m, 1)
			}
			w.until("the next frames", func() bool {
				return w.through(roleC, roleB) > trimFrames && w.through(roleB, roleC) > trimFrames && w.through(roleA, roleB) > trimFrames
			})
			o := w.svc[roleB].RetentionObservation()
			if len(o) != 1 || o[0].Stream != s || o[0].Trims != 1 || o[0].Stopped != nil {
				t.Fatalf("observation %+v", o)
			}
			w.relaunch(true)
			w.until("everything in the next lifetime", func() bool {
				return w.through(roleC, roleB) > trimFrames && w.through(roleA, roleB) > trimFrames
			})
		})
	}
}

// logTrims shows the state of B's trims and of every copy after a failure.
func (w *trimWorld) logTrims() {
	t := w.w.t
	if !t.Failed() {
		return
	}
	for _, o := range w.svc[roleB].RetentionObservation() {
		anchors, frames, lowest := w.layout(o.Stream)
		t.Logf("stream %s of node %d: %d anchors, %d frames from %d; passes %d, trims %d, through %d, undischarged %d, blocked %d, err %v", o.Stream.Journal, w.streams[o.Stream],
			anchors, frames, lowest, o.Passes, o.Trims, o.Through, len(o.Undischarged), len(o.Blocked), o.Err)
	}
	for m := range w.svc {
		for s := range w.streams {
			t.Logf("copy at %d of node %d's %s: %+v", m, w.streams[s], s.Journal, w.svc[m].current().receiver.Status(s))
		}
	}
}

// The service's own loop trims every stream of B beside delivery, checkpoints
// and appends.
func TestTrimLoop(t *testing.T) {
	w := newTrimWorld(t, 330)
	svc := w.svc[roleB]
	svc.o.Retention.Interval = 5 * time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	var loop sync.WaitGroup
	loop.Go(func() { svc.runTrims(ctx) })
	defer loop.Wait()
	defer cancel()
	defer w.logTrims()
	writes := 0
	w.until("the trims of all streams", func() bool {
		if writes++; writes <= 5 { // each may cost the others a checkpoint
			w.write(roleB, 1)
		}
		done := 0
		for _, o := range svc.RetentionObservation() {
			if o.Stopped != nil {
				t.Fatal(o.Stopped)
			}
			if o.Trims > 0 {
				done++
			}
		}
		return done == len(w.streams)
	})
	cancel()
	loop.Wait()
	if got := adminRefusals(t, svc); len(got) != 0 {
		t.Fatalf("the admin's refusals: %q", got)
	}
	for s := range w.streams {
		if !w.trimmed(s) {
			t.Fatalf("journal %s is counted but not trimmed", s.Journal)
		}
	}
}

// One failed step anywhere in a trim of each kind. The trim is finished in this
// process, or, after the failure of an own stream or a crash, by the next
// lifetime, which writes another journal.
func TestTrimFailedStepEachKind(t *testing.T) {
	const steps, least = 45, 25
	for kind := range trimKinds {
		for _, crash := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d/%v", kind, crash), func(t *testing.T) {
				t.Parallel()
				var reached atomic.Int64
				t.Run("steps", func(t *testing.T) {
					for k := range int64(steps) {
						t.Run(fmt.Sprint(k), func(t *testing.T) {
							t.Parallel()
							if trimAfterFault(t, kind, k, crash) {
								reached.Add(1)
							}
						})
					}
				})
				if n := reached.Load(); !t.Failed() && (n < least || n >= steps) {
					t.Fatalf("%d of %d steps reached", n, steps)
				}
			})
		}
	}
}

func trimAfterFault(t *testing.T, kind int, k int64, crash bool) (reached bool) {
	w := newTrimWorld(t, uint64(1000+200*kind)+uint64(k))
	s := w.kind(kind)
	var seen atomic.Int64
	step := func(op string) error {
		var n uint64
		if _, err := fmt.Sscanf(path.Base(op), "s%d.hfsn", &n); err == nil && strings.HasPrefix(op, "unlink ") && n%32 != 1 {
			return nil // one unlink of a frame is like the next
		}
		if seen.Add(1) == k+1 {
			return errInjected
		}
		return nil
	}
	stopped, deadline := false, time.Now().Add(gcWait)
	for !w.trimmed(s) && !stopped && seen.Load() <= k {
		if time.Now().After(deadline) {
			t.Fatal("the trim never reached the step or its end")
		}
		w.disks[roleB].step.Store(&step)
		stopped = w.pass(s).stop != nil
		w.disks[roleB].step.Store(nil)
		w.tick()
	}
	reached = seen.Load() > k
	_, failed := w.svc[roleB].current().receiver.CopyEvidence(w.own(roleC).Stream())
	if crash || stopped || kind == kindCopy && failed != nil {
		w.relaunch(crash)
		w.until("the checkpoints of the next lifetime", func() bool {
			_, err := w.svc[roleB].current().receiver.CopyEvidence(w.own(roleC).Stream())
			return err == nil
		})
	}
	w.finish(s)
	w.write(roleC, 1)
	w.write(roleB, 1)
	t.Cleanup(func() {
		if t.Failed() {
			for m, svc := range w.svc {
				o, _ := svc.DeliveryObservation()
				t.Logf("node %d: reports %q, delivery %+v", m, w.reports[m], o)
			}
			t.Logf("B's copy: %+v", w.svc[roleB].current().receiver.Status(w.own(roleC).Stream()))
		}
	})
	w.until("the streams to go on", func() bool { return w.through(roleC, roleB) > trimFrames && w.through(roleB, roleC) >= 1 })
	return reached
}

// The archive and the other replica are far ahead of B's own checkpoint of the
// copy: B keeps the frame that this checkpoint names and all after it.
func TestTrimCopyKeepsOwnCheckpoint(t *testing.T) {
	w := newTrimWorld(t, 350)
	s, others := w.kind(kindCopy), []int{roleA, roleC}
	w.write(roleC, trimFrames)                     // B's copy now has two sealed instances
	w.await("the frames at A and B", func() bool { // one checkpoint for all of them
		for _, m := range []int{roleA, roleB} {
			if w.svc[m].current().receiver.Status(s).Through <= 2*trimFrames {
				return false
			}
		}
		return true
	})
	w.await("A's checkpoint", func() bool {
		for _, m := range others {
			w.svc[m].step(t.Context())
		}
		p := w.svc[roleB].transport.table.checkpoint(w.w.nodes[roleA].launch, s)
		return durableOf(t, p) > 2*trimFrames
	})
	r := w.svc[roleB].current().receiver
	if st := r.Status(s); st.CheckpointThrough != trimFrames {
		t.Fatalf("B's checkpoint moved: %+v", st)
	}
	w.await("the trim", func() bool {
		if p := w.pass(s); p.stop != nil {
			t.Fatal(p.stop)
		}
		for _, m := range others {
			w.svc[m].step(t.Context())
		}
		return w.trimmed(s)
	})
	for range 5 {
		w.pass(s)
	}
	if anchors, _, lowest := w.layout(s); anchors != 1 || lowest != uint64(trimLimits.Instance.Segments)+1 {
		t.Fatalf("%d anchors, first frame %d with the checkpoint at %d", anchors, lowest, trimFrames)
	}
}

// What B must know before it trims anything.
func TestTrimRefusals(t *testing.T) {
	w := newTrimWorld(t, 340)
	svc, ctx := w.svc[roleB], t.Context()
	round := svc.current()
	round.unknown = errUnknownJournal
	svc.trimAll(ctx)
	if got := adminRefusals(t, svc); len(got) != 1 || !strings.Contains(got[0], errUnknownJournal.Error()) {
		t.Fatalf("the admin's refusals: %q", got)
	}
	if lag, err := svc.AdminReplicationLag(ctx); err != nil || !strings.Contains(lag.EarlierUnknown, errUnknownJournal.Error()) {
		t.Fatalf("the status does not say so: %+v, %v", lag, err)
	}
	o := svc.RetentionObservation()
	if len(o) != 1 || !errors.Is(o[0].Err, errUnknownJournal) || w.leases.Load() != 0 {
		t.Fatalf("an unknown earlier journal: %+v, %d leases", o, w.leases.Load())
	}
	round.unknown = nil
	if lag, err := svc.AdminReplicationLag(ctx); err != nil || lag.EarlierUnknown != "" {
		t.Fatalf("every earlier journal is known: %+v, %v", lag, err)
	}
	round.trims.generation++
	if p := w.pass(w.earlier); !errors.Is(p.err, errRetentionReinstalled) {
		t.Fatalf("a pass of another install: %+v", p)
	}
	round.trims.generation--
	round.trims.checkpoints = func(record.Launch, record.OriginStream) []byte { return nil }
	if p := w.pass(w.kind(kindCopy)); p.err != nil || p.trim.Through != 0 || len(p.blocked) == 0 {
		t.Fatalf("a copy without the other replica's checkpoint: %+v", p)
	}
	unseen := w.earlier
	unseen.Origin = w.w.nodes[roleC].launch.Node
	if _, err := round.receiver.CopyEvidence(unseen); !errors.Is(err, receiver.ErrCopyKept) {
		t.Fatalf("a copy that is not there: %v", err)
	}
	for kind := range trimKinds {
		if anchors, _, lowest := w.layout(w.kind(kind)); anchors != 0 || lowest != 1 {
			t.Fatalf("kind %d: %d anchors, first frame %d", kind, anchors, lowest)
		}
	}
	if n, err := newCatchUp(w.w.nodes[roleB].r, w.carriers[roleB], CatchUpOptions{Dial: svc.o.Dial, Report: svc.o.Report, Retention: &CatchUpRetention{}}); err == nil {
		t.Fatalf("retention without a lease holder: %v", n)
	}
}

var errUnknownJournal = errors.New("an earlier journal does not open")
