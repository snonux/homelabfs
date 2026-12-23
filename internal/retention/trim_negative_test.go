package retention

import (
	"context"
	"crypto/sha256"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/delivery"
	"git.buetow.org/homelabfs/internal/vfs"
)

// abortOnce runs one trim that writes release frame 9 and aborts on an
// undischarged replica, then reopens the stream.
func (f *trimFixture) abortOnce() record.NormalRef {
	f.t.Helper()
	f.blockers = []record.Launch{trimReplica}
	res, err := f.trim()
	if !errors.Is(err, ErrNotDischarged) {
		f.t.Fatalf("want ErrNotDischarged, got %v", err)
	}
	f.blockers = nil
	f.src = f.open(f.sim)
	return res.Release
}

// A release frame under another checkpoint is never reused.
func TestTrimDoesNotReuseReleaseOfAnotherCheckpoint(t *testing.T) {
	f := newTrimFixture(t, vfs.Lose)
	old := f.abortOnce()
	other := record.Hash(sha256.Sum256([]byte("closure checkpoint D'")))
	f.leases.checkpoint = &other
	res, err := f.trim()
	if err != nil || res.Reused || res.Release == old || res.Anchor == nil || res.Anchor.Ref != res.Release || res.Anchor.Checkpoint != other {
		t.Fatalf("release of another checkpoint reused: %+v %v (old %+v)", res, err, old)
	}
}

// A release frame whose seal hash differs from the instance is never reused.
func TestTrimDoesNotReuseReleaseWithWrongSeal(t *testing.T) {
	f := newTrimFixture(t, vfs.Lose)
	b := readSim(t, f.sim, segment.OriginDirectory(trimStream)+"/"+segmentFrameName(6))
	last, err := record.NormalReference(b)
	if err != nil {
		t.Fatal(err)
	}
	forged := record.NormalRecord{Stream: trimStream, Sequence: 9, Operation: uid(0x77), Creator: trimSelf,
		Payload: record.SourceRelease{Authority: sha256.Sum256([]byte("authority")), Stream: trimStream, Through: 6, Last: last, Index: 1,
			Seal: sha256.Sum256([]byte("not the seal")), Checkpoint: trimCP, Lease: uid(0x70), Floors: floors(nil)}}
	fb, err := record.EncodeNormal(forged)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := f.src.Append(f.ctx, fb)
	if err != nil {
		t.Fatal(err)
	}
	res, err := f.trim()
	if err != nil || res.Reused || res.Release == ref || res.Release.Sequence != 10 {
		t.Fatalf("release with a wrong seal reused: %+v %v", res, err)
	}
}

// An existing reclaim-<lease> means the lease is not fresh.
func TestTrimRefusesExistingIntent(t *testing.T) {
	f := newTrimFixture(t, vfs.Lose)
	if err := writeExclusive(f.ctx, f.sim, trimIntentDir, "reclaim-"+uid(0x91).String(), []byte("stale")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.trim(); !errors.Is(err, ErrGrant) {
		t.Fatalf("want ErrGrant, got %v", err)
	}
	s := f.open(f.sim)
	if len(s.Anchors()) != 0 || len(s.Instances()) != 3 || f.leases.held != 0 {
		t.Fatalf("refused trim changed the stream: %+v", s.Instances())
	}
}

// An anchor file the Target view does not know makes the view stale.
func TestTrimRefusesUnknownAnchorFile(t *testing.T) {
	f := newTrimFixture(t, vfs.Lose)
	if err := writeExclusive(f.ctx, f.sim, segment.OriginDirectory(trimStream), segment.OriginAnchorName(5), []byte("x")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.trim(); !errors.Is(err, ErrStale) {
		t.Fatalf("want ErrStale, got %v", err)
	}
}

// TrimConfig.Through caps the released prefix.
func TestTrimThroughCap(t *testing.T) {
	f := newTrimFixture(t, vfs.Lose)
	cfg := f.config(f.sim)
	cfg.Through = 5
	res, err := Trim(f.ctx, cfg)
	if err != nil || res.Through != 3 || !slices.Equal(res.Reclaimed, []uint64{0}) {
		t.Fatalf("cap 5: %+v %v", res, err)
	}
}

func TestUndischargedBlocksLost(t *testing.T) {
	rel := record.NormalRef{Stream: trimStream, Sequence: 9}
	lag := []delivery.Lag{{Replica: trimReplica, Stream: trimStream, Through: 9, State: delivery.StateLost}}
	if got := Undischarged(lag, []record.Launch{trimReplica}, rel); !slices.Equal(got, []record.Launch{trimReplica}) {
		t.Fatalf("a LOST replica must block: %v", got)
	}
}

// copyStream is a foreign origin whose frames H holds as a copy.
var copyStream = record.OriginStream{Cluster: uid(1), Volume: uid(2), Generation: uid(3), Configuration: uid(4), Epoch: 1, Origin: uid(0x55), Journal: uid(0x56)}

// TestTrimOfCopy trims a stream H does not create: the release frame goes in
// H's own stream, the anchor and unlinks in the copy, whose foreign basis
// verifies with VerifyOriginAnchorBasis.
func TestTrimOfCopy(t *testing.T) {
	f := newTrimFixture(t, vfs.Lose)
	mkdirAll(t, f.sim, segment.OriginDirectory(copyStream))
	cp, err := segment.OpenRollingOriginSource(f.ctx, f.sim, copyStream, f.limit)
	if err != nil {
		t.Fatal(err)
	}
	creator := record.Launch{Node: copyStream.Origin, Incarnation: uid(0x57)}
	for n := uint64(1); n <= 7; n++ {
		r := record.NormalRecord{Stream: copyStream, Sequence: n, Operation: uid(0x58), Creator: creator, Payload: record.OriginOpen{Segment: uid(0x59), MaximumBytes: 1024}}
		if n > 1 {
			r.Payload = record.NormalFrontier{Stream: copyStream, Received: n - 1, Durable: n - 1}
		}
		b, err := record.EncodeNormal(r)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := cp.Append(f.ctx, b); err != nil {
			t.Fatal(err)
		}
	}
	// A release of H's own stream that a replica misses does not hold up the
	// copy's (review ib5, N1).
	f.blockers = []record.Launch{trimReplica}
	if res, err := f.trim(); !errors.Is(err, ErrNotDischarged) || res.Release.Sequence != 9 {
		t.Fatalf("own trim %+v %v", res, err)
	}
	f.leases.stream = &copyStream
	cfg := f.config(f.sim)
	cfg.Discharge = DischargeFunc(func(_ context.Context, release record.NormalRef) ([]record.Launch, error) {
		if release.Sequence == 9 {
			return f.blockers, nil
		}
		return nil, nil
	})
	cfg.Target, cfg.TargetStream = cp, copyStream
	res, err := Trim(f.ctx, cfg)
	if err != nil || res.Through != 6 || res.Release.Stream != trimStream || res.Anchor == nil || res.Anchor.Index != 2 {
		t.Fatalf("copy trim %+v %v", res, err)
	}
	f.sim.Crash()
	reopened, err := segment.OpenRollingOriginSource(f.ctx, f.sim, copyStream, f.limit)
	if err != nil {
		t.Fatal(err)
	}
	if ins := reopened.Instances(); len(ins) != 1 || ins[0].First != 7 || len(reopened.LowerInstances()) != 0 {
		t.Fatalf("copy after trim: %+v", ins)
	}
	basis, err := f.open(f.sim).Read(f.ctx, res.Release)
	if err != nil {
		t.Fatal(err)
	}
	if err := segment.VerifyOriginAnchorBasis(reopened.Anchors()[0], copyStream, basis); err != nil {
		t.Fatalf("foreign basis: %v", err)
	}
}
