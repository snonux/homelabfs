package segment

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// tornFrame returns exact creator bytes for sequence n of the fixture stream.
func tornFrame(t *testing.T, n uint64) []byte {
	t.Helper()
	r := originFixture()
	if n > 1 {
		r.Sequence = n
		r.Payload = record.NormalFrontier{Stream: r.Stream, Received: n - 1, Durable: n - 1}
	}
	b, err := record.EncodeNormal(r)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// tornFixture appends complete frames 1..complete and then crashes during the
// append of frame complete+1 after half of its bytes reached the file.
func tornFixture(t *testing.T, complete uint64) (*vfs.Simulator, record.OriginStream, []byte) {
	t.Helper()
	ctx := context.Background()
	sim, err := vfs.NewSimulator(vfs.Config{DataLoss: vfs.Keep, NamespaceLoss: vfs.Keep})
	if err != nil {
		t.Fatal(err)
	}
	stream := originFixture().Stream
	mkdirOrigin(t, sim, stream)
	b := &shortBackend{Backend: sim}
	s, err := OpenOriginSource(ctx, b, stream, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	for n := uint64(1); n <= complete; n++ {
		if _, err := s.Append(ctx, tornFrame(t, n)); err != nil {
			t.Fatal(err)
		}
	}
	full := tornFrame(t, complete+1)
	b.armed = true
	if _, err := s.Append(ctx, full); !errors.Is(err, io.ErrShortWrite) {
		t.Fatal(err)
	}
	sim.Crash()
	return sim, stream, full[:len(full)/2]
}

func sealedTorn(stream record.OriginStream, n uint64, partial []byte) record.TornTail {
	return record.TornTail{Stream: stream, Sequence: n, Length: uint64(len(partial)), SHA256: sha256.Sum256(partial)}
}

func allowRelease(context.Context, record.TornTail) error { return nil }

func TestOriginInspectClassifiesShortWriteAsTornAndKeepsBytes(t *testing.T) {
	ctx := context.Background()
	sim, stream, partial := tornFixture(t, 2)
	got, err := InspectOriginSource(ctx, sim, stream, OriginLimits{})
	if err != nil {
		t.Fatal(err)
	}
	want := sealedTorn(stream, 3, partial)
	if got.VerifiedThrough != 2 || got.Torn == nil || *got.Torn != want {
		t.Fatalf("inspection = %+v torn %+v, want through 2 torn %+v", got, got.Torn, want)
	}
	last, err := record.NormalReference(tornFrame(t, 2))
	if err != nil {
		t.Fatal(err)
	}
	if got.Last == nil || *got.Last != last {
		t.Fatalf("last = %+v, want %+v", got.Last, last)
	}
	if got.FinalCommit != nil {
		t.Fatal("frontier frame reported as COMMIT")
	}
	assertFrameBytes(t, sim, OriginDirectory(stream)+"/"+originName(3), partial)
	if _, err := OpenOriginSource(ctx, sim, stream, Limits{}); err == nil {
		t.Fatal("inspection repaired the torn tail; reopen must still fail closed")
	}
}

func TestOriginInspectTinyAndEmptyPartialFrames(t *testing.T) {
	ctx := context.Background()
	for _, size := range []int{0, 5, 23, 24, 199} {
		sim, stream, _ := tornFixture(t, 1)
		full := tornFrame(t, 2)
		writeRaw(t, sim, OriginDirectory(stream)+"/"+originName(2), full[:size])
		got, err := InspectOriginSource(ctx, sim, stream, OriginLimits{})
		if err != nil {
			t.Fatalf("size %d: %v", size, err)
		}
		if got.Torn == nil || got.Torn.Length != uint64(size) || got.VerifiedThrough != 1 {
			t.Fatalf("size %d: %+v", size, got)
		}
	}
}

func TestOriginInspectCompleteCorruptFinalFrameIsNotTorn(t *testing.T) {
	ctx := context.Background()
	for name, mutate := range map[string]func([]byte) []byte{
		"crc":      func(b []byte) []byte { b[len(b)-1] ^= 1; return b },
		"magic":    func(b []byte) []byte { b[0] = 'X'; return b[:len(b)/2] },
		"trailing": func(b []byte) []byte { return append(b, 0) },
	} {
		t.Run(name, func(t *testing.T) {
			sim, stream, _ := tornFixture(t, 1)
			writeRaw(t, sim, OriginDirectory(stream)+"/"+originName(2), mutate(tornFrame(t, 2)))
			if got, err := InspectOriginSource(ctx, sim, stream, OriginLimits{}); !errors.Is(err, ErrCorrupt) {
				t.Fatalf("corrupt final frame classified %+v, %v", got, err)
			}
		})
	}
}

func TestOriginInspectPartialInteriorFrameIsCorrupt(t *testing.T) {
	ctx := context.Background()
	sim, stream, _ := tornFixture(t, 1)
	writeRaw(t, sim, OriginDirectory(stream)+"/"+originName(2), tornFrame(t, 2)[:40])
	writeRaw(t, sim, OriginDirectory(stream)+"/"+originName(3), tornFrame(t, 3))
	if _, err := InspectOriginSource(ctx, sim, stream, OriginLimits{}); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("interior partial frame admitted: %v", err)
	}
}

// A COMMIT whose append failed after all bytes reached the file is uncertain
// (Replication-protocol.md:178): it counts as present and is adopted, never
// torn and never released.
func TestOriginInspectAdoptsCompleteUncertainCommit(t *testing.T) {
	ctx := context.Background()
	sim, err := vfs.NewSimulator(vfs.Config{DataLoss: vfs.Keep, NamespaceLoss: vfs.Keep})
	if err != nil {
		t.Fatal(err)
	}
	stream := originFixture().Stream
	mkdirOrigin(t, sim, stream)
	b := &failDirSync{Backend: sim}
	s, err := OpenOriginSource(ctx, b, stream, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append(ctx, tornFrame(t, 1)); err != nil {
		t.Fatal(err)
	}
	commit := commitFrame(t, stream, 2)
	b.armed = true
	if _, err := s.Append(ctx, commit); err == nil {
		t.Fatal("uncertain sync reported success")
	}
	sim.Crash()
	got, err := InspectOriginSource(ctx, sim, stream, OriginLimits{})
	if err != nil {
		t.Fatal(err)
	}
	ref, err := record.NormalReference(commit)
	if err != nil {
		t.Fatal(err)
	}
	if got.Torn != nil || got.VerifiedThrough != 2 || got.FinalCommit == nil || *got.FinalCommit != ref {
		t.Fatalf("uncertain COMMIT not adopted: %+v", got)
	}
	if _, err := ReleaseOriginTornTail(ctx, sim, stream, TornRelease{Sealed: sealedTorn(stream, 2, commit), Authorize: allowRelease}); !errors.Is(err, ErrTornRefused) {
		t.Fatalf("complete COMMIT released: %v", err)
	}
	assertFrameBytes(t, sim, OriginDirectory(stream)+"/"+originName(2), commit)
}

func TestOriginTornReleaseRequiresExplicitCallback(t *testing.T) {
	ctx := context.Background()
	sim, stream, partial := tornFixture(t, 1)
	sealed := sealedTorn(stream, 2, partial)
	if _, err := ReleaseOriginTornTail(ctx, sim, stream, TornRelease{Sealed: sealed}); !errors.Is(err, ErrTornRefused) {
		t.Fatalf("release without callback: %v", err)
	}
	denied := errors.New("no durable seal")
	var seen record.TornTail
	deny := func(_ context.Context, tt record.TornTail) error { seen = tt; return denied }
	if _, err := ReleaseOriginTornTail(ctx, sim, stream, TornRelease{Sealed: sealed, Authorize: deny}); !errors.Is(err, denied) {
		t.Fatalf("callback refusal ignored: %v", err)
	}
	if seen != sealed {
		t.Fatalf("callback saw %+v, want verified %+v", seen, sealed)
	}
	assertFrameBytes(t, sim, OriginDirectory(stream)+"/"+originName(2), partial)
	if _, err := sim.Stat(ctx, "origin-v3/torn-evidence"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("refused release created evidence tree: %v", err)
	}
}

func TestOriginTornReleaseRefusesMismatchedSeal(t *testing.T) {
	ctx := context.Background()
	sim, stream, partial := tornFixture(t, 1)
	good := sealedTorn(stream, 2, partial)
	other := originFixture().Stream
	other.Journal = id(99)
	for name, mutate := range map[string]func(*record.TornTail){
		"length":   func(tt *record.TornTail) { tt.Length++ },
		"hash":     func(tt *record.TornTail) { tt.SHA256[0] ^= 1 },
		"sequence": func(tt *record.TornTail) { tt.Sequence = 1 },
		"later":    func(tt *record.TornTail) { tt.Sequence = 3 },
		"stream":   func(tt *record.TornTail) { tt.Stream = other },
	} {
		sealed := good
		mutate(&sealed)
		called := false
		authorize := func(context.Context, record.TornTail) error { called = true; return nil }
		if _, err := ReleaseOriginTornTail(ctx, sim, stream, TornRelease{Sealed: sealed, Authorize: authorize}); !errors.Is(err, ErrTornRefused) {
			t.Fatalf("%s: mismatched seal released: %v", name, err)
		}
		if called {
			t.Fatalf("%s: callback consulted before evidence matched", name)
		}
	}
	assertFrameBytes(t, sim, OriginDirectory(stream)+"/"+originName(2), partial)
	assertFrameBytes(t, sim, OriginDirectory(stream)+"/"+originName(1), tornFrame(t, 1))
}

func TestOriginTornReleaseMovesEvidenceAndContinuesStream(t *testing.T) {
	ctx := context.Background()
	sim, stream, partial := tornFixture(t, 2)
	sealed := sealedTorn(stream, 3, partial)
	s, err := ReleaseOriginTornTail(ctx, sim, stream, TornRelease{Sealed: sealed, Authorize: allowRelease})
	if err != nil {
		t.Fatal(err)
	}
	evidence := TornEvidencePath(sealed)
	if !strings.HasPrefix(evidence, "origin-v3/torn-evidence/") || !strings.HasSuffix(evidence, ".partial") {
		t.Fatalf("evidence path %q", evidence)
	}
	sim.Crash()
	assertFrameBytes(t, sim, evidence, partial)
	if _, err := sim.Stat(ctx, OriginDirectory(stream)+"/"+originName(3)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("stream file still present: %v", err)
	}
	if _, err := s.Append(ctx, tornFrame(t, 3)); err != nil {
		t.Fatal("stream did not continue at the released sequence", err)
	}
	if _, err := OpenOriginSource(ctx, sim, stream, Limits{}); err != nil {
		t.Fatal(err)
	}
	// Once the stream has continued past n, a repeated release is refused (frame
	// n is now complete) and the evidence stays unchanged.
	if _, err := ReleaseOriginTornTail(ctx, sim, stream, TornRelease{Sealed: sealed, Authorize: allowRelease}); err == nil {
		t.Fatal("release after the stream continued past n accepted")
	}
	assertFrameBytes(t, sim, evidence, partial)
}

func TestOriginTornReleaseCrashAfterRenameRetries(t *testing.T) {
	ctx := context.Background()
	sim, stream, partial := tornFixture(t, 1)
	sealed := sealedTorn(stream, 2, partial)
	b := &failDirSync{Backend: sim, after: TornEvidenceDirectory(stream)}
	b.armed = true
	if _, err := ReleaseOriginTornTail(ctx, b, stream, TornRelease{Sealed: sealed, Authorize: allowRelease}); err == nil {
		t.Fatal("failed evidence directory sync reported success")
	}
	sim.Crash()
	s, err := ReleaseOriginTornTail(ctx, sim, stream, TornRelease{Sealed: sealed, Authorize: allowRelease})
	if err != nil {
		t.Fatal("retry after crash failed:", err)
	}
	assertFrameBytes(t, sim, TornEvidencePath(sealed), partial)
	if _, err := s.Append(ctx, tornFrame(t, 2)); err != nil {
		t.Fatal(err)
	}
}

func TestOriginTornReleaseRefusesForeignEvidenceTarget(t *testing.T) {
	ctx := context.Background()
	sim, stream, partial := tornFixture(t, 1)
	sealed := sealedTorn(stream, 2, partial)
	mkdirAll(t, sim, TornEvidenceDirectory(stream))
	writeRaw(t, sim, TornEvidencePath(sealed), []byte("other"))
	if _, err := ReleaseOriginTornTail(ctx, sim, stream, TornRelease{Sealed: sealed, Authorize: allowRelease}); !errors.Is(err, ErrTornRefused) {
		t.Fatalf("occupied evidence target overwritten: %v", err)
	}
	assertFrameBytes(t, sim, OriginDirectory(stream)+"/"+originName(2), partial)
	assertFrameBytes(t, sim, TornEvidencePath(sealed), []byte("other"))
}

func TestClassifyTornTailUsesAnyDurableAssertion(t *testing.T) {
	stream := originFixture().Stream
	other := stream
	other.Journal = id(42)
	torn := record.TornTail{Stream: stream, Sequence: 5, Length: 9}
	acceptance := func(s record.OriginStream, target, durable uint64) DurableAssertion {
		return AcceptanceAssertion(record.MemoryAcceptance{Origin: s, Phase: 2, Target: record.NormalRef{Stream: s, Sequence: target}, DurableThrough: durable})
	}
	cases := []struct {
		name string
		in   []DurableAssertion
		want TornClass
	}{
		{"none", nil, TornReleasable},
		{"below", []DurableAssertion{acceptance(stream, 4, 4), {Stream: stream, Through: 3}}, TornReleasable},
		{"earlier target durable past n", []DurableAssertion{acceptance(stream, 2, 5)}, TornQuarantine},
		{"frontier beyond n", []DurableAssertion{{Stream: stream, Through: 9}}, TornQuarantine},
		{"other stream ignored", []DurableAssertion{acceptance(other, 9, 9)}, TornReleasable},
	}
	for _, c := range cases {
		if got := ClassifyTornTail(torn, c.in); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}

func commitFrame(t *testing.T, stream record.OriginStream, n uint64) []byte {
	t.Helper()
	return choiceFrame(t, stream, n, originChoiceCommit)
}

// choiceFrame is a validly encoded OriginChoice; its refs need not resolve.
func choiceFrame(t *testing.T, stream record.OriginStream, n uint64, choice uint8) []byte {
	t.Helper()
	r := originFixture()
	r.Sequence = n
	grant := record.NormalRef{Stream: stream, Sequence: 1, Kind: record.NormalGrantKind, Creator: r.Creator}
	sequencer := record.Launch{Node: id(20), Incarnation: id(21)}
	other := stream
	other.Origin, other.Journal = sequencer.Node, id(22)
	fragment := record.NormalRef{Stream: stream, Sequence: 1, Kind: record.NormalFragmentKind, Creator: r.Creator}
	c := record.OriginChoice{Grant: grant, Slot: record.OrderedSlot{Sequencer: r.Creator, Serial: 1}, Choice: choice, Fragment: []record.NormalRef{fragment}}
	if choice == originChoiceCommit {
		c.Prepared = &record.NormalRef{Stream: other, Sequence: 1, Kind: record.NormalAcceptanceKind, Creator: sequencer}
	}
	r.Payload = c
	b, err := record.EncodeNormal(r)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// failDirSync fails the next directory sync, optionally only of one directory,
// after the preceding operation already reached the namespace.
type failDirSync struct {
	Backend
	armed bool
	after string
}

func (b *failDirSync) SyncDir(ctx context.Context, name string) error {
	if b.armed && (b.after == "" || name == b.after) {
		b.armed = false
		return errors.New("injected uncertain directory sync")
	}
	return b.Backend.SyncDir(ctx, name)
}

func writeRaw(t *testing.T, b Backend, name string, data []byte) {
	t.Helper()
	ctx := context.Background()
	f, err := b.Open(ctx, name, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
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
	dir := name[:strings.LastIndex(name, "/")]
	if err := b.SyncDir(ctx, dir); err != nil {
		t.Fatal(err)
	}
}

func mkdirAll(t *testing.T, b Backend, dir string) {
	t.Helper()
	parent := "."
	for _, part := range strings.Split(dir, "/") {
		next := part
		if parent != "." {
			next = parent + "/" + part
		}
		if err := b.Mkdir(context.Background(), next, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			t.Fatal(err)
		}
		if err := b.SyncDir(context.Background(), parent); err != nil {
			t.Fatal(err)
		}
		parent = next
	}
}

func assertFrameBytes(t *testing.T, b Backend, name string, want []byte) {
	t.Helper()
	ctx := context.Background()
	st, err := b.Stat(ctx, name)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if st.Mode.Perm() != 0o600 || st.Links != 1 || st.Size != int64(len(want)) {
		t.Fatalf("%s metadata %+v", name, st)
	}
	f, err := b.Open(ctx, name, os.O_RDONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	got := make([]byte, len(want))
	if len(want) > 0 {
		if _, err := f.ReadAt(ctx, got, 0); err != nil && !errors.Is(err, io.EOF) {
			t.Fatal(err)
		}
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s bytes changed", name)
	}
}

// readOnlyBackend fails the test on any call that could change storage.
type readOnlyBackend struct {
	Backend
	t *testing.T
}

func (b readOnlyBackend) Open(ctx context.Context, name string, flags int, mode fs.FileMode) (vfs.File, error) {
	if flags&(os.O_WRONLY|os.O_RDWR|os.O_CREATE|os.O_TRUNC) != 0 {
		b.t.Fatalf("inspection opened %s for writing", name)
	}
	return b.Backend.Open(ctx, name, flags, mode)
}
func (b readOnlyBackend) SyncDir(_ context.Context, name string) error {
	b.t.Fatalf("inspection synced %s", name)
	return nil
}
func (b readOnlyBackend) Rename(_ context.Context, from, _ string) error {
	b.t.Fatalf("inspection renamed %s", from)
	return nil
}
func (b readOnlyBackend) Mkdir(_ context.Context, name string, _ fs.FileMode) error {
	b.t.Fatalf("inspection created %s", name)
	return nil
}
func (b readOnlyBackend) Unlink(_ context.Context, name string) error {
	b.t.Fatalf("inspection removed %s", name)
	return nil
}

func TestOriginInspectIsReadOnly(t *testing.T) {
	sim, stream, _ := tornFixture(t, 2)
	if _, err := InspectOriginSource(context.Background(), readOnlyBackend{sim, t}, stream, OriginLimits{}); err != nil {
		t.Fatal(err)
	}
}

// releasedFixture releases the torn frame 2 and crashes, so a retry takes the
// already-released path.
func releasedFixture(t *testing.T) (*vfs.Simulator, record.OriginStream, record.TornTail, []byte) {
	t.Helper()
	sim, stream, partial := tornFixture(t, 1)
	sealed := sealedTorn(stream, 2, partial)
	if _, err := ReleaseOriginTornTail(context.Background(), sim, stream, TornRelease{Sealed: sealed, Authorize: allowRelease}); err != nil {
		t.Fatal(err)
	}
	sim.Crash()
	return sim, stream, sealed, partial
}

func TestOriginTornReleaseRetryVerifiesReleasedEvidence(t *testing.T) {
	ctx := context.Background()
	flipped := func(b []byte) []byte { c := append([]byte(nil), b...); c[len(c)-1] ^= 1; return c }
	cases := map[string]func(*testing.T, Backend, string, []byte){
		"same length other bytes": func(t *testing.T, b Backend, name string, p []byte) { writeRaw(t, b, name, flipped(p)) },
		"other length":            func(t *testing.T, b Backend, name string, p []byte) { writeRaw(t, b, name, append(p, 0)) },
		"public mode": func(t *testing.T, b Backend, name string, p []byte) {
			if err := b.Unlink(ctx, name); err != nil {
				t.Fatal(err)
			}
			writeRawMode(t, b, name, p, 0o644)
		},
	}
	for name, tamper := range cases {
		t.Run(name, func(t *testing.T) {
			sim, stream, sealed, partial := releasedFixture(t)
			tamper(t, sim, TornEvidencePath(sealed), partial)
			called := false
			authorize := func(context.Context, record.TornTail) error { called = true; return nil }
			if _, err := ReleaseOriginTornTail(ctx, sim, stream, TornRelease{Sealed: sealed, Authorize: authorize}); !errors.Is(err, ErrTornRefused) {
				t.Fatalf("tampered evidence accepted on retry: %v", err)
			}
			if called {
				t.Fatal("callback consulted before released evidence matched")
			}
		})
	}
	sim, stream, sealed, partial := releasedFixture(t)
	if _, err := ReleaseOriginTornTail(ctx, sim, stream, TornRelease{Sealed: sealed, Authorize: allowRelease}); err != nil {
		t.Fatal("untampered retry refused:", err)
	}
	assertFrameBytes(t, sim, TornEvidencePath(sealed), partial)
}

func TestOriginInspectShortFinalFileWithoutMagicIsCorrupt(t *testing.T) {
	ctx := context.Background()
	for _, data := range [][]byte{[]byte("X"), []byte("HFSNREX"), []byte("HFSNOBJ\x00\x00\x03"), bytes.Repeat([]byte{0}, 23)} {
		sim, stream, _ := tornFixture(t, 1)
		writeRaw(t, sim, OriginDirectory(stream)+"/"+originName(2), data)
		if got, err := InspectOriginSource(ctx, sim, stream, OriginLimits{}); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("%q classified %+v, %v", data, got, err)
		}
	}
}

func TestOriginInspectFinalDeclineIsNotCommit(t *testing.T) {
	ctx := context.Background()
	sim, stream, _ := tornFixture(t, 1)
	decline := choiceFrame(t, stream, 2, originChoiceDecline)
	writeRaw(t, sim, OriginDirectory(stream)+"/"+originName(2), decline)
	got, err := InspectOriginSource(ctx, sim, stream, OriginLimits{})
	if err != nil {
		t.Fatal(err)
	}
	ref, err := record.NormalReference(decline)
	if err != nil {
		t.Fatal(err)
	}
	if got.Torn != nil || got.VerifiedThrough != 2 || got.Last == nil || *got.Last != ref || got.FinalCommit != nil {
		t.Fatalf("final DECLINE: %+v", got)
	}
}

// rollingTornFixture appends frames 1..4 into two-frame instances; frame 5
// then rolls instance 1 into a seal before its append fails as fail directs.
func rollingTornFixture(t *testing.T, fail Backend) (*vfs.Simulator, record.OriginStream, OriginLimits) {
	t.Helper()
	ctx := context.Background()
	sim, err := vfs.NewSimulator(vfs.Config{DataLoss: vfs.Keep, NamespaceLoss: vfs.Keep})
	if err != nil {
		t.Fatal(err)
	}
	stream := originFixture().Stream
	mkdirOrigin(t, sim, stream)
	limits := OriginLimits{Instance: Limits{Segments: 2}}
	var b Backend = sim
	arm := func() {}
	switch f := fail.(type) {
	case *shortNamed:
		f.Backend, b, arm = sim, f, func() { f.name = originName(5) }
	case *failExclusive:
		f.Backend, b, arm = sim, f, func() { f.name = originName(5) }
	}
	s, err := OpenRollingOriginSource(ctx, b, stream, limits)
	if err != nil {
		t.Fatal(err)
	}
	for n := uint64(1); n <= 4; n++ {
		if _, err := s.Append(ctx, tornFrame(t, n)); err != nil {
			t.Fatal(err)
		}
	}
	arm()
	if _, err := s.Append(ctx, tornFrame(t, 5)); err == nil {
		t.Fatal("armed append succeeded")
	}
	sim.Crash()
	return sim, stream, limits
}

func TestOriginTornRollingInstances(t *testing.T) {
	ctx := context.Background()
	sim, stream, limits := rollingTornFixture(t, &shortNamed{})
	got, err := InspectOriginSource(ctx, sim, stream, limits)
	if err != nil {
		t.Fatal(err)
	}
	full := tornFrame(t, 5)
	want := sealedTorn(stream, 5, full[:len(full)/2])
	if got.VerifiedThrough != 4 || got.Torn == nil || *got.Torn != want {
		t.Fatalf("rolling inspection %+v", got)
	}
	s, err := ReleaseOriginTornTail(ctx, sim, stream, TornRelease{Limits: limits, Sealed: want, Authorize: allowRelease})
	if err != nil {
		t.Fatal(err)
	}
	if inst := s.Instances(); len(inst) != 2 || !inst[0].Sealed || !inst[1].Sealed || inst[1].Last != 4 {
		t.Fatalf("instances after release %+v", inst)
	}
	if _, err := s.Append(ctx, full); err != nil {
		t.Fatal(err)
	}
}

func TestOriginTornPartialFrameInsideSealedInstanceIsCorrupt(t *testing.T) {
	ctx := context.Background()
	sim, stream, limits := rollingTornFixture(t, &failExclusive{})
	if got, err := InspectOriginSource(ctx, sim, stream, limits); err != nil || got.Torn != nil || got.VerifiedThrough != 4 {
		t.Fatalf("sealed prefix without frame 5: %+v %v", got, err)
	}
	full := tornFrame(t, 4)
	writeRaw(t, sim, OriginDirectory(stream)+"/"+originName(4), full[:len(full)/2])
	if got, err := InspectOriginSource(ctx, sim, stream, limits); !errors.Is(err, ErrCorrupt) || !strings.Contains(err.Error(), "inside a sealed instance") {
		t.Fatalf("partial sealed frame classified %+v, %v", got, err)
	}
}

// failExclusive refuses the exclusive creation of one named file.
type failExclusive struct {
	Backend
	name string
}

func (b *failExclusive) Open(ctx context.Context, name string, flags int, mode fs.FileMode) (vfs.File, error) {
	if b.name != "" && strings.HasSuffix(name, "/"+b.name) && flags&os.O_EXCL != 0 {
		return nil, errors.New("injected create failure")
	}
	return b.Backend.Open(ctx, name, flags, mode)
}

// shortNamed writes only half of the bytes of one named file.
type shortNamed struct {
	Backend
	name string
}

type shortNamedFile struct{ vfs.File }

func (b *shortNamed) Open(ctx context.Context, name string, flags int, mode fs.FileMode) (vfs.File, error) {
	f, err := b.Backend.Open(ctx, name, flags, mode)
	if err != nil || b.name == "" || !strings.HasSuffix(name, "/"+b.name) {
		return f, err
	}
	return shortNamedFile{f}, nil
}

func (f shortNamedFile) WriteAt(ctx context.Context, data []byte, offset int64) (int, error) {
	return f.File.WriteAt(ctx, data[:len(data)/2], offset)
}

// recordingBackend logs every storage-changing call and file sync in order.
type recordingBackend struct {
	Backend
	log *[]string
}

type recordingFile struct {
	vfs.File
	name string
	log  *[]string
}

func (b recordingBackend) Open(ctx context.Context, name string, flags int, mode fs.FileMode) (vfs.File, error) {
	f, err := b.Backend.Open(ctx, name, flags, mode)
	if err != nil || flags&(os.O_WRONLY|os.O_RDWR) == 0 {
		return f, err
	}
	return recordingFile{File: f, name: name, log: b.log}, nil
}
func (f recordingFile) Sync(ctx context.Context) error {
	*f.log = append(*f.log, "fsync "+f.name)
	return f.File.Sync(ctx)
}
func (b recordingBackend) Mkdir(ctx context.Context, name string, mode fs.FileMode) error {
	*b.log = append(*b.log, fmt.Sprintf("mkdir %s %04o", name, mode))
	return b.Backend.Mkdir(ctx, name, mode)
}
func (b recordingBackend) SyncDir(ctx context.Context, name string) error {
	*b.log = append(*b.log, "syncdir "+name)
	return b.Backend.SyncDir(ctx, name)
}
func (b recordingBackend) Rename(ctx context.Context, from, to string) error {
	*b.log = append(*b.log, "rename "+from+" "+to)
	return b.Backend.Rename(ctx, from, to)
}

// The R17 release order: each missing evidence directory 0700 then its parent
// fsync, the partial file fsync, the rename, then evidence and stream dirs.
func TestOriginTornReleaseDurabilityOrder(t *testing.T) {
	ctx := context.Background()
	sim, stream, partial := tornFixture(t, 1)
	sealed := sealedTorn(stream, 2, partial)
	var log []string
	if _, err := ReleaseOriginTornTail(ctx, recordingBackend{sim, &log}, stream, TornRelease{Sealed: sealed, Authorize: allowRelease}); err != nil {
		t.Fatal(err)
	}
	var want []string
	parent := "origin-v3"
	for _, part := range strings.Split(strings.TrimPrefix(TornEvidenceDirectory(stream), "origin-v3/"), "/") {
		next := parent + "/" + part
		want = append(want, "mkdir "+next+" 0700", "syncdir "+parent)
		parent = next
	}
	source := OriginDirectory(stream) + "/" + originName(2)
	want = append(want, "fsync "+source, "rename "+source+" "+TornEvidencePath(sealed),
		"syncdir "+TornEvidenceDirectory(stream), "syncdir "+OriginDirectory(stream))
	if len(log) < len(want) || strings.Join(log[:len(want)], "\n") != strings.Join(want, "\n") {
		t.Fatalf("release order:\n%s\nwant prefix:\n%s", strings.Join(log, "\n"), strings.Join(want, "\n"))
	}
	for _, op := range log[len(want):] {
		if strings.HasPrefix(op, "mkdir ") || strings.HasPrefix(op, "rename ") {
			t.Fatalf("change after the release steps: %s", op)
		}
	}
}

func TestOriginTornReleaseRefusesPublicEvidenceDirectory(t *testing.T) {
	ctx := context.Background()
	sim, stream, partial := tornFixture(t, 1)
	dir := TornEvidenceDirectory(stream)
	mkdirAll(t, sim, dir[:strings.LastIndex(dir, "/")])
	if err := sim.Mkdir(ctx, dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := ReleaseOriginTornTail(ctx, sim, stream, TornRelease{Sealed: sealedTorn(stream, 2, partial), Authorize: allowRelease}); !errors.Is(err, ErrTornRefused) {
		t.Fatalf("public evidence directory used: %v", err)
	}
	assertFrameBytes(t, sim, OriginDirectory(stream)+"/"+originName(2), partial)
}

func writeRawMode(t *testing.T, b Backend, name string, data []byte, mode fs.FileMode) {
	t.Helper()
	ctx := context.Background()
	f, err := b.Open(ctx, name, os.O_RDWR|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(ctx, data, 0); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(f.Sync(ctx), f.Close(), b.SyncDir(ctx, name[:strings.LastIndex(name, "/")])); err != nil {
		t.Fatal(err)
	}
}
