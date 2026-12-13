package promise

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

var gen2 = id(0xe9)

// lossFrame builds a kind-19 frame of generation next that names preds as
// its predecessor authorities; salt varies the bytes. The codec requires the
// preserved stream to be of another generation than next.
func lossFrame(t testing.TB, next record.UUID, salt string, preds ...record.NormalAuthority) []byte {
	t.Helper()
	oldGen := gen1
	if next == gen1 {
		oldGen = id(0xeb)
	}
	old := record.OriginStream{Cluster: cluster1, Volume: vol1, Generation: oldGen, Configuration: id(0x30), Epoch: 6, Origin: id(0x44), Journal: id(0x46)}
	a := record.Launch{Node: id(0x44), Incarnation: id(0x45)}
	cert := record.NormalRef{Stream: old, Sequence: 5, Creator: a, Kind: record.NormalSelectionKind, SHA256: sha256.Sum256([]byte("certificate"))}
	p := record.NormalLossRecovery{Transition: id(0xe1), Closure: id(4), NewGeneration: next,
		Baselines: []record.Hash{}, Excluded: []record.LossSuffix{}, Uncertain: []record.NormalRef{}, UnknownOutcomes: 1,
		Namespace:  record.NormalNamespace{Registry: id(2), Generation: next, Serial: 1},
		Preserved:  []record.PreservedCopy{{Holder: a, Stream: old, Through: 5, Last: &cert, Manifest: sha256.Sum256([]byte("manifest"))}},
		Exclusions: []record.Hash{sha256.Sum256([]byte("exclusion"))},
		Evidence:   sha256.Sum256([]byte("evidence" + salt)), Plan: sha256.Sum256([]byte("plan")),
		Approval: sha256.Sum256([]byte("approval")), Reservation: sha256.Sum256([]byte("reservation"))}
	for _, pred := range preds {
		p.Predecessors = append(p.Predecessors, hashOf(t, pred))
	}
	p.Cuts = []record.NormalCut{{Volume: vol1, Selected: record.SelectedRef{Slot: record.OrderedSlot{Authority: p.Predecessors[0], Sequencer: a, Serial: 2}, Certificate: cert}}}
	stream := record.OriginStream{Cluster: cluster1, Volume: vol1, Generation: next, Configuration: id(0x30), Epoch: 8, Origin: id(0x44), Journal: id(0x47)}
	b, err := record.EncodeNormal(record.NormalRecord{Stream: stream, Sequence: 2, Operation: id(0xe2), Creator: record.Launch{Node: id(0x44), Incarnation: id(0x56)}, Payload: p})
	if err != nil {
		t.Fatalf("kind 19 frame: %v", err)
	}
	return b
}

// floored returns a ready store whose vol1 floor is the promise (6, 6).
func floored(t testing.TB, root Root) *Store {
	t.Helper()
	s := openReady(t, root, noGrants(), vol1)
	pred := authority(4, vol1)
	mustPromise(t, s, pred, promiseFor(t, pred, 7, 6, 6, 1), nil, Accepted)
	return s
}

// TestRetireRefusesEveryEpoch is the S02 gap: before an installed kind 19
// retires the generation, an authority at or above the floor is admitted;
// after it, every authority of the generation is refused whatever its epoch,
// no promise for it is accepted, and both survive a restart.
func TestRetireRefusesEveryEpoch(t *testing.T) {
	root := newSim(t, 0, 1)
	s := floored(t, root)
	if err := s.Closed(authority(5, vol1)); !errors.Is(err, ErrClosed) {
		t.Fatalf("below the floor before retirement: %v", err)
	}
	for _, e := range []uint64{6, 7} {
		if err := s.Closed(authority(e, vol1)); err != nil {
			t.Fatalf("epoch %d before retirement: %v", e, err)
		}
	}
	if _, ok := s.Retired(); ok {
		t.Fatal("retired before any kind 19")
	}
	pred := authority(6, vol1)
	frame := lossFrame(t, gen2, "", pred)
	if err := s.Retire(context.Background(), pred, frame); err != nil {
		t.Fatalf("retire: %v", err)
	}
	check := func(s *Store) { t.Helper(); retiredEverywhere(t, s, frame) }
	check(s)
	if e, term := effective(t, s, vol1); e != 6 || term != 6 {
		t.Fatalf("floor moved to (%d,%d)", e, term)
	}
	re, err := Open(context.Background(), root, cfg)
	if err != nil {
		t.Fatal(err)
	}
	check(re) // before the startup floor: retirement needs no grant read
	if st, err := re.Startup(context.Background(), l1, nil, noGrants()); err != nil || st != StartupReady {
		t.Fatalf("startup of a retired generation: %v %v", st, err)
	}
	check(re)
}

// retiredEverywhere requires that s refuses every epoch and every promise of
// its generation, and reports the retirement by frame.
func retiredEverywhere(t *testing.T, s *Store, frame []byte) {
	t.Helper()
	for _, e := range []uint64{5, 6, 7, 1 << 40} {
		if err := s.Closed(authority(e, vol1)); !errors.Is(err, ErrRetired) {
			t.Fatalf("epoch %d after retirement: %v", e, err)
		}
	}
	above := authority(7, vol1)
	if r, err := s.Promise(context.Background(), above, promiseFor(t, above, 8, 9, 9, 2), noGrants()); !errors.Is(err, ErrRetired) {
		t.Fatalf("promise after retirement: %v %v", r.Outcome, err)
	}
	r, ok := s.Retired()
	if !ok || r.Cluster != cluster1 || r.Generation != gen1 || r.Successor != gen2 || r.Loss != sha256.Sum256(frame) {
		t.Fatalf("retirement %+v %v", r, ok)
	}
}

// TestRetireIdempotent: the same kind 19 again is a no-op; another kind 19
// for the same generation is refused and the first one stays.
func TestRetireIdempotent(t *testing.T) {
	s := floored(t, newSim(t, 0, 1))
	pred := authority(6, vol1)
	frame := lossFrame(t, gen2, "", pred)
	for range 2 {
		if err := s.Retire(context.Background(), pred, frame); err != nil {
			t.Fatalf("retire: %v", err)
		}
	}
	if err := s.Retire(context.Background(), pred, lossFrame(t, gen2, "other", pred)); !errors.Is(err, ErrRetired) {
		t.Fatalf("second kind 19: %v", err)
	}
	if r, ok := s.Retired(); !ok || r.Loss != sha256.Sum256(frame) {
		t.Fatalf("retirement replaced: %+v %v", r, ok)
	}
}

// TestRetireRefusesUnboundLoss: a frame that is not a kind 19 superseding
// exactly this predecessor retires nothing.
func TestRetireRefusesUnboundLoss(t *testing.T) {
	pred := authority(6, vol1)
	other := authority(6, vol1)
	other.ManifestVersion = 9
	foreign := authority(6, vol1)
	foreign.RecoveryGeneration = gen2
	otherCluster := lossFrame(t, gen2, "", pred)
	promiseBody, err := record.EncodeTransitionPromise(promiseFor(t, pred, 9, 8, 8, 2))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name  string
		pred  record.NormalAuthority
		frame []byte
		want  error
	}{
		{"not a frame", pred, promiseBody, ErrInvalid},
		{"truncated frame", pred, otherCluster[:len(otherCluster)-1], ErrInvalid},
		{"predecessor not named", pred, lossFrame(t, gen2, "", other), ErrInvalid},
		{"new generation is the retired one", pred, lossFrame(t, gen1, "", pred), ErrInvalid},
		{"predecessor of another generation", foreign, lossFrame(t, id(0xea), "", foreign), ErrForeignGeneration},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := floored(t, newSim(t, 0, 1))
			if err := s.Retire(context.Background(), c.pred, c.frame); !errors.Is(err, c.want) {
				t.Fatalf("retire: %v, want %v", err, c.want)
			}
			if _, ok := s.Retired(); ok {
				t.Fatal("retired by an unbound frame")
			}
			if err := s.Closed(pred); err != nil {
				t.Fatalf("store unusable after a refused retirement: %v", err)
			}
		})
	}
}

// TestRetireAnotherCluster: a kind 19 of another cluster is refused.
func TestRetireAnotherCluster(t *testing.T) {
	pred := authority(6, vol1)
	s, err := Open(context.Background(), newSim(t, 0, 1), Config{Cluster: id(9), Generation: gen1})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Retire(context.Background(), pred, lossFrame(t, gen2, "", pred)); !errors.Is(err, ErrForeignGeneration) {
		t.Fatalf("retire across clusters: %v", err)
	}
}

// TestRetirementDamageFailsClosed: a damaged retirement entry keeps the
// generation retired.
func TestRetirementDamageFailsClosed(t *testing.T) {
	ctx := context.Background()
	root := newSim(t, 0, 1)
	s := floored(t, root)
	pred := authority(6, vol1)
	if err := s.Retire(ctx, pred, lossFrame(t, gen2, "", pred)); err != nil {
		t.Fatal(err)
	}
	name := generationDir(cluster1, gen1) + "/" + retiredName
	f, err := root.Open(ctx, name, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(ctx, []byte{0xff}, 30); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	re, err := Open(ctx, root, cfg)
	if err != nil {
		t.Fatalf("open with a damaged retirement: %v", err)
	}
	if err := re.Closed(pred); !errors.Is(err, ErrRetired) {
		t.Fatalf("damaged retirement admits: %v", err)
	}
	if _, ok := re.Retired(); ok {
		t.Fatal("damaged retirement reported as readable")
	}
	if err := re.Retire(ctx, pred, lossFrame(t, gen2, "", pred)); !errors.Is(err, ErrRetired) {
		t.Fatalf("retire over a damaged entry: %v", err)
	}
}

// TestStrayGenerationEntryFailsLoad: anything in a generation directory that
// is neither a volume directory nor the retirement entry fails the load.
func TestStrayGenerationEntryFailsLoad(t *testing.T) {
	ctx := context.Background()
	stray := newSim(t, 0, 2)
	floored(t, stray)
	g, err := stray.Open(ctx, generationDir(cluster1, gen1)+"/stray", os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(ctx, stray, cfg); err == nil {
		t.Fatal("stray generation-level entry accepted")
	}
}

// TestCrashRetire: after a crash at any sync boundary the generation is
// retired or not, never damaged; an acknowledged retirement is durable; the
// retry is idempotent and the floor is never lost.
func TestCrashRetire(t *testing.T) {
	pred := authority(6, vol1)
	frame := lossFrame(t, gen2, "", pred)
	setup := func(t *testing.T, c *crashFS) *Store { return floored(t, c) }
	op := func(s *Store) (bool, error) {
		err := s.Retire(context.Background(), pred, frame)
		return err == nil, err
	}
	check := func(t *testing.T, s *Store, acked bool) {
		if _, ok := s.Retired(); acked && !ok {
			t.Fatal("acknowledged retirement lost")
		}
		if st, err := s.Startup(context.Background(), l1, nil, noGrants()); err != nil || st != StartupReady {
			t.Fatalf("startup %v %v", st, err)
		}
		if e, term := effective(t, s, vol1); e != 6 || term != 6 {
			t.Fatalf("floor (%d,%d)", e, term)
		}
		if err := s.Retire(context.Background(), pred, frame); err != nil {
			t.Fatalf("retry: %v", err)
		}
		if err := s.Closed(pred); !errors.Is(err, ErrRetired) {
			t.Fatalf("after the retry: %v", err)
		}
	}
	crashEvery(t, setup, op, check)
}
