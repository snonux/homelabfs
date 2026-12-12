package retention

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/delivery"
	"git.buetow.org/homelabfs/internal/vfs"
)

const trimIntentDir = "reclaim-v3/node"

var (
	trimStream  = record.OriginStream{Cluster: uid(1), Volume: uid(2), Generation: uid(3), Configuration: uid(4), Epoch: 1, Origin: uid(5), Journal: uid(6)}
	trimSelf    = record.Launch{Node: uid(5), Incarnation: uid(8)}
	trimReplica = record.Launch{Node: uid(0x31), Incarnation: uid(0x41)}
	trimCP      = record.Hash(sha256.Sum256([]byte("closure checkpoint D")))
)

// fakeLeases hands out fresh leases with one configurable grant and counts
// the leases still held.
type fakeLeases struct {
	next   byte
	held   int
	floors []record.CategoryFloor
	cover  uint64
	stream *record.OriginStream // nil: the trim stream
}

type fakeLease struct {
	l     *fakeLeases
	g     Grant
	freed bool
}

func (f *fakeLeases) Acquire(context.Context, record.UUID) (Lease, error) {
	f.next++
	f.held++
	s := trimStream
	if f.stream != nil {
		s = *f.stream
	}
	g := Grant{Lease: uid(0x90 + f.next), Authority: sha256.Sum256([]byte("authority")), Checkpoint: trimCP,
		Streams: []StreamGrant{{Stream: s, Checkpoint: f.cover, Floors: slices.Clone(f.floors)}}}
	return &fakeLease{l: f, g: g}, nil
}

func (l *fakeLease) Grant() Grant { return l.g }

func (l *fakeLease) Release() error {
	if l.freed {
		return errors.New("lease released twice")
	}
	l.freed = true
	l.l.held--
	return nil
}

// floors returns all eleven floors NONE except the given category floors.
func floors(at map[uint16]uint64) []record.CategoryFloor {
	out := make([]record.CategoryFloor, record.RetentionCategories)
	for i := range out {
		out[i] = record.CategoryFloor{Category: uint16(i + 1), State: record.FloorNone}
		if f, ok := at[uint16(i+1)]; ok {
			out[i] = record.CategoryFloor{Category: uint16(i + 1), State: record.FloorAt, Floor: f}
		}
	}
	return out
}

// trimFixture is H's own origin stream of three-frame instances on a crashable
// simulator: frames 1..8 give instances 0:[1-3], 1:[4-6] and open 2:[7-8].
type trimFixture struct {
	t        *testing.T
	ctx      context.Context
	sim      *vfs.Simulator
	limit    segment.OriginLimits
	src      *segment.OriginSource
	leases   *fakeLeases
	blockers []record.Launch
}

func newTrimFixture(t *testing.T, mode vfs.LossMode) *trimFixture {
	return newTrimFixtureNS(t, mode, vfs.Lose)
}

func newTrimFixtureNS(t *testing.T, mode, namespace vfs.LossMode) *trimFixture {
	t.Helper()
	sim, err := vfs.NewSimulator(vfs.Config{DataLoss: mode, NamespaceLoss: namespace})
	if err != nil {
		t.Fatal(err)
	}
	f := &trimFixture{t: t, ctx: context.Background(), sim: sim, limit: segment.OriginLimits{Instance: segment.Limits{Segments: 3, Bytes: 64 << 10}, Instances: 16},
		leases: &fakeLeases{floors: floors(map[uint16]uint64{2: 7}), cover: 8}}
	for _, dir := range []string{segment.OriginDirectory(trimStream), trimIntentDir} {
		mkdirAll(t, sim, dir)
	}
	f.src = f.open(sim)
	for n := uint64(1); n <= 8; n++ {
		if _, err := f.src.Append(f.ctx, trimFrame(t, n)); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func mkdirAll(t *testing.T, b segment.Backend, dir string) {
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

func trimFrame(t *testing.T, n uint64) []byte {
	t.Helper()
	r := record.NormalRecord{Stream: trimStream, Sequence: n, Operation: uid(7), Creator: trimSelf, Payload: record.OriginOpen{Segment: uid(9), MaximumBytes: 1024}}
	if n > 1 {
		r.Payload = record.NormalFrontier{Stream: trimStream, Received: n - 1, Durable: n - 1}
	}
	b, err := record.EncodeNormal(r)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (f *trimFixture) open(b segment.Backend) *segment.OriginSource {
	f.t.Helper()
	s, err := segment.OpenRollingOriginSource(f.ctx, b, trimStream, f.limit)
	if err != nil {
		f.t.Fatalf("open: %v", err)
	}
	return s
}

func (f *trimFixture) config(b segment.Backend) TrimConfig {
	return TrimConfig{
		Self: trimSelf, Own: f.src, OwnStream: trimStream, Target: f.src, TargetStream: trimStream,
		Backend: b, Intents: b, IntentDir: trimIntentDir, Leases: f.leases,
		Discharge: DischargeFunc(func(context.Context, record.NormalRef) ([]record.Launch, error) { return f.blockers, nil }),
	}
}

func (f *trimFixture) trim() (TrimResult, error) { return Trim(f.ctx, f.config(f.sim)) }

// releases returns every SourceRelease frame in the retained own stream.
func (f *trimFixture) releases(s *segment.OriginSource) []record.NormalRef {
	f.t.Helper()
	cur, err := s.Cursor(f.ctx, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	var out []record.NormalRef
	for {
		b, ref, err := cur.Next(f.ctx)
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			f.t.Fatal(err)
		}
		if r, err := record.DecodeNormal(b); err == nil {
			if _, ok := r.Payload.(record.SourceRelease); ok {
				out = append(out, ref)
			}
		}
	}
}

func (f *trimFixture) exists(name string) bool {
	_, err := f.sim.Stat(f.ctx, segment.OriginDirectory(trimStream)+"/"+name)
	return err == nil
}

func (f *trimFixture) intents() []string {
	f.t.Helper()
	d, err := f.sim.OpenDir(f.ctx, trimIntentDir)
	if err != nil {
		f.t.Fatal(err)
	}
	defer d.Close()
	var out []string
	for {
		es, err := d.ReadDir(f.ctx, 64)
		for _, e := range es {
			out = append(out, e.Name)
		}
		if err != nil {
			return out
		}
	}
}

// wantTrimmed checks the final state of a trim through 6: anchor at index 2
// and first 7, nothing below it, one release frame naming the anchor.
func (f *trimFixture) wantTrimmed() {
	f.t.Helper()
	s := f.open(f.sim)
	as := s.Anchors()
	if len(as) != 1 || as[0].Index != 2 || as[0].First != 7 || as[0].Basis != segment.AnchorRelease || as[0].Checkpoint != trimCP {
		f.t.Fatalf("anchors %+v", as)
	}
	if lower := s.LowerInstances(); len(lower) != 0 {
		f.t.Fatalf("lower instances left: %+v", lower)
	}
	if ins := s.Instances(); len(ins) == 0 || ins[0].Index != 2 || ins[0].First != 7 {
		f.t.Fatalf("suffix %+v", ins)
	}
	rels := f.releases(s)
	if len(rels) != 1 || rels[0] != as[0].Ref {
		f.t.Fatalf("release frames %+v, anchor basis %+v", rels, as[0].Ref)
	}
	for n := uint64(1); n <= 6; n++ {
		if f.exists(segmentFrameName(n)) {
			f.t.Fatalf("frame %d survived", n)
		}
	}
	for i := uint64(0); i < 2; i++ {
		if f.exists(segmentSealName(i)) {
			f.t.Fatalf("seal %d survived", i)
		}
	}
	if f.leases.held != 0 {
		f.t.Fatalf("%d leases still held", f.leases.held)
	}
}

func TestTrimReleasesWholeSealedInstances(t *testing.T) {
	f := newTrimFixture(t, vfs.Lose)
	res, err := f.trim()
	if err != nil {
		t.Fatal(err)
	}
	if res.Through != 6 || res.Reused || res.Anchor == nil || res.Release.Sequence != 9 || !slices.Equal(res.Reclaimed, []uint64{0, 1}) {
		t.Fatalf("result %+v", res)
	}
	f.sim.Crash()
	f.wantTrimmed()
	is := f.intents()
	if len(is) != 1 || is[0] != "reclaim-"+uid(0x91).String() {
		t.Fatalf("intents %v", is)
	}
	b := readSim(t, f.sim, trimIntentDir+"/"+is[0])
	in, err := DecodeReclaimIntent(b)
	if err != nil {
		t.Fatal(err)
	}
	if in.Lease != uid(0x91) || in.Release != res.Release || in.Anchor == nil || *in.Anchor != *res.Anchor || len(in.Instances) != 2 || in.Instances[1].Last != 6 {
		t.Fatalf("intent %+v", in)
	}
}

func readSim(t *testing.T, sim *vfs.Simulator, name string) []byte {
	t.Helper()
	file, err := sim.Open(context.Background(), name, os.O_RDONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	b := make([]byte, 1<<16)
	n, err := file.ReadAt(context.Background(), b, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	return b[:n]
}

// TestOfflineAsyncReplicaBlocksDeletion is the first half of 8r3 Verify: the
// release frame is durable, but an INCREMENTAL replica that has not
// discharged it keeps every file, and the lease is dropped at once.
func TestOfflineAsyncReplicaBlocksDeletion(t *testing.T) {
	f := newTrimFixture(t, vfs.Lose)
	f.blockers = []record.Launch{trimReplica}
	res, err := f.trim()
	if !errors.Is(err, ErrNotDischarged) || !slices.Equal(res.Undischarged, []record.Launch{trimReplica}) || res.Release.Sequence != 9 {
		t.Fatalf("want ErrNotDischarged naming the replica, got %+v %v", res, err)
	}
	if f.leases.held != 0 {
		t.Fatal("aborted trim kept its lease")
	}
	if len(f.intents()) != 0 {
		t.Fatal("aborted trim wrote a reclaim intent")
	}
	f.sim.Crash()
	s := f.open(f.sim)
	if len(s.Anchors()) != 0 || len(s.Instances()) != 3 || s.Instances()[0].First != 1 {
		t.Fatalf("aborted trim changed the stream: anchors %+v instances %+v", s.Anchors(), s.Instances())
	}
	// The replica catches up: the retry reuses the same release frame.
	f.src, f.blockers = s, nil
	res, err = f.trim()
	if err != nil || !res.Reused || res.Release.Sequence != 9 {
		t.Fatalf("retry %+v %v", res, err)
	}
	f.wantTrimmed()
}

func TestTrimBoundsAndGrant(t *testing.T) {
	other := trimStream
	other.Journal = uid(0x66)
	unknown := floors(nil)
	unknown[4] = record.CategoryFloor{Category: 5, State: record.FloorUnknown}
	for _, test := range []struct {
		name    string
		floors  []record.CategoryFloor
		cover   uint64
		stream  *record.OriginStream
		err     error
		through uint64
	}{
		{"open instance is never trimmed", floors(nil), 8, nil, nil, 6},
		{"floor inside instance 1", floors(map[uint16]uint64{9: 6}), 8, nil, nil, 3},
		{"checkpoint covers only 5", floors(nil), 5, nil, nil, 3},
		{"floor at 3 keeps everything", floors(map[uint16]uint64{4: 3}), 8, nil, nil, 0},
		{"UNKNOWN floor blocks", unknown, 8, nil, ErrGrant, 0},
		{"ten floors block", floors(nil)[:10], 8, nil, ErrGrant, 0},
		{"no entry for the stream blocks", floors(nil), 8, &other, ErrGrant, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newTrimFixture(t, vfs.Lose)
			f.leases.floors, f.leases.cover, f.leases.stream = test.floors, test.cover, test.stream
			res, err := f.trim()
			if !errors.Is(err, test.err) || res.Through != test.through {
				t.Fatalf("got %+v %v, want through %d err %v", res, err, test.through, test.err)
			}
			if f.leases.held != 0 {
				t.Fatal("lease kept")
			}
			s := f.open(f.sim)
			if test.through == 0 && (len(f.releases(s)) != 0 || len(s.Anchors()) != 0) {
				t.Fatal("a refused or empty trim wrote a release or an anchor")
			}
			if test.through == 3 && (len(s.Anchors()) != 1 || s.Anchors()[0].Index != 1 || s.Anchors()[0].First != 4 || f.exists(segmentFrameName(3)) || !f.exists(segmentFrameName(4))) {
				t.Fatalf("trim through 3: anchors %+v", s.Anchors())
			}
		})
	}
}

func TestTrimRefusesStaleTargetView(t *testing.T) {
	f := newTrimFixture(t, vfs.Lose)
	if _, err := f.trim(); err != nil {
		t.Fatal(err)
	}
	// The same Target object still lists the reclaimed instances.
	f.leases.floors = floors(nil)
	if _, err := f.trim(); !errors.Is(err, ErrStale) {
		t.Fatalf("want ErrStale, got %v", err)
	}
	if f.leases.held != 0 {
		t.Fatal("lease kept")
	}
}

func TestTrimSecondReleaseWritesHigherAnchor(t *testing.T) {
	f := newTrimFixture(t, vfs.Lose)
	if _, err := f.trim(); err != nil {
		t.Fatal(err)
	}
	f.src = f.open(f.sim)
	for n := uint64(10); n <= 13; n++ { // instance 2 is 7..9; 3 is 10..12
		if _, err := f.src.Append(f.ctx, trimFrame(t, n)); err != nil {
			t.Fatal(err)
		}
	}
	f.leases.floors, f.leases.cover = floors(nil), 13
	res, err := f.trim()
	if err != nil || res.Through != 12 || res.Anchor == nil || res.Anchor.Index != 4 || res.Anchor.First != 13 || !slices.Equal(res.Reclaimed, []uint64{2, 3}) {
		t.Fatalf("second trim %+v %v", res, err)
	}
	f.sim.Crash()
	s := f.open(f.sim)
	if as := s.Anchors(); len(as) != 2 || as[1].First != 13 || len(s.LowerInstances()) != 0 {
		t.Fatalf("anchors %+v lower %+v", as, s.LowerInstances())
	}
}

// faultFS fails every mutating step once left reaches zero: exclusive
// creates, file syncs, unlinks and directory syncs. left < 0 never fails.
type faultFS struct {
	segment.Backend
	left *int
}

type faultFile struct {
	vfs.File
	left *int
}

var errInjected = errors.New("injected crash")

func step(left *int) error {
	if *left < 0 {
		return nil
	}
	if *left == 0 {
		return errInjected
	}
	*left--
	return nil
}

func (b faultFS) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	if flag&os.O_CREATE != 0 {
		if err := step(b.left); err != nil {
			return nil, err
		}
	}
	f, err := b.Backend.Open(ctx, name, flag, perm)
	if err != nil {
		return nil, err
	}
	return faultFile{File: f, left: b.left}, nil
}

func (f faultFile) Stat(ctx context.Context) (vfs.Info, error) { return f.File.(vfs.Statter).Stat(ctx) }

func (f faultFile) Sync(ctx context.Context) error {
	if err := step(f.left); err != nil {
		return err
	}
	return f.File.Sync(ctx)
}

func (b faultFS) Unlink(ctx context.Context, name string) error {
	if err := step(b.left); err != nil {
		return err
	}
	return b.Backend.Unlink(ctx, name)
}

func (b faultFS) SyncDir(ctx context.Context, name string) error {
	if err := step(b.left); err != nil {
		return err
	}
	return b.Backend.SyncDir(ctx, name)
}

// TestTrimCrashAtEveryBoundary crashes the trim before every mutating step
// (release frame create and syncs, intent, anchor, each unlink and directory
// sync) under each data-loss mode, and with unsynced namespace changes kept
// (so any subset of an instance's unsynced unlinks survives). After every
// crash the stream reopens, and a retry under a fresh lease converges on one
// release frame and one anchor.
func TestTrimCrashAtEveryBoundary(t *testing.T) {
	type loss struct{ data, namespace vfs.LossMode }
	for _, mode := range []loss{{vfs.Lose, vfs.Lose}, {vfs.Keep, vfs.Lose}, {vfs.Tear, vfs.Lose}, {vfs.Keep, vfs.Keep}} {
		boundaries := 0
		for k := 0; ; k++ {
			f := newTrimFixtureNS(t, mode.data, mode.namespace)
			left := -1
			faulty := faultFS{Backend: f.sim, left: &left}
			f.src = f.open(faulty)
			left = k
			_, err := Trim(f.ctx, f.config(faulty))
			if err == nil {
				f.wantTrimmed()
				break
			}
			if !errors.Is(err, errInjected) {
				t.Fatalf("mode %v step %d: %v", mode, k, err)
			}
			boundaries++
			f.sim.Crash()
			f.src = f.open(f.sim) // every crash point must reopen
			if f.leases.held != 0 {
				t.Fatalf("mode %v step %d: crashed trim kept its lease", mode, k)
			}
			if _, err := f.trim(); err != nil {
				t.Fatalf("mode %v step %d: retry: %v", mode, k, err)
			}
			f.sim.Crash()
			f.wantTrimmed()
		}
		if boundaries < 14 {
			t.Fatalf("mode %v: only %d crash boundaries exercised", mode, boundaries)
		}
	}
}

func TestUndischargedFromLag(t *testing.T) {
	rel := record.NormalRef{Stream: trimStream, Sequence: 9, Creator: trimSelf, Kind: record.NormalSourceReleaseKind}
	r2 := record.Launch{Node: uid(0x32), Incarnation: uid(0x42)}
	lag := []delivery.Lag{
		{Replica: trimReplica, Stream: trimStream, Through: 9, State: delivery.StateCurrent},
		{Replica: r2, Stream: trimStream, Through: 8, State: delivery.StateBehind},
	}
	if got := Undischarged(lag, []record.Launch{trimReplica, r2, trimSelf}, rel); !slices.Equal(got, []record.Launch{r2}) {
		t.Fatalf("undischarged %v", got)
	}
	r3 := record.Launch{Node: uid(0x33), Incarnation: uid(0x43)}
	if got := Undischarged(lag, []record.Launch{r3}, rel); !slices.Equal(got, []record.Launch{r3}) {
		t.Fatalf("a replica without lag must block: %v", got)
	}
	lag[0].State = delivery.StateConflict
	if got := Undischarged(lag[:1], []record.Launch{trimReplica}, rel); len(got) != 1 {
		t.Fatalf("a CONFLICT replica must block: %v", got)
	}
}
