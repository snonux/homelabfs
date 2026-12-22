package retain

import (
	"context"
	"errors"
	"testing"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/retention"
	"git.buetow.org/homelabfs/internal/vfs"
)

type fakeLease struct {
	released *int
}

func (l fakeLease) Grant() retention.Grant { return retention.Grant{} }
func (l fakeLease) Release() error         { *l.released++; return nil }

type fakeLeaser struct {
	acquired, released int
}

func (f *fakeLeaser) Acquire(context.Context, record.UUID) (retention.Lease, error) {
	f.acquired++
	return fakeLease{released: &f.released}, nil
}

// recorder is a trimmer that records whether it ran and acquires the lease
// through the configured Leaser like retention.Trim does.
type recorder struct {
	calls   int
	through uint64
	leaseOK bool
}

func (r *recorder) trim(ctx context.Context, cfg retention.TrimConfig) (retention.TrimResult, error) {
	r.calls++
	r.through = cfg.Through
	l, err := cfg.Leases.Acquire(ctx, cfg.TargetStream.Volume)
	if err != nil {
		return retention.TrimResult{}, err
	}
	r.leaseOK = true
	return retention.TrimResult{Through: cfg.Through}, l.Release()
}

func trimConfig(l retention.Leaser) retention.TrimConfig {
	self := record.Launch{Node: record.UUID(nodeS), Incarnation: record.UUID(fill(0x46))}
	return retention.TrimConfig{Self: self, Own: &segment.OriginSource{}, OwnStream: stream(volA),
		Target: &segment.OriginSource{}, TargetStream: stream(volA), Backend: struct{ segment.Backend }{},
		Intents: struct{ vfs.FS }{}, IntentDir: "intents", Spool: "spool", Leases: l, Discharge: retention.DischargeFunc(nil)}
}

func verifier(t *testing.T, f *archiveFixture, p Profile) func(context.Context) (Verified, error) {
	set := f.set(t)
	return func(ctx context.Context) (Verified, error) { return VerifyArchive(ctx, p, set, need(), f.dest) }
}

func TestE04TrimAfterVerification(t *testing.T) {
	f := newArchiveFixture(t, 8)
	rec, leaser := &recorder{}, &fakeLeaser{}
	g := Gate{Trimmer: rec.trim}
	res, err := g.Trim(context.Background(), trimConfig(leaser), TrimRequest{Verify: verifier(t, f, profile()), Offline: []em.UUID{nodeO, nodeB}})
	if err != nil {
		t.Fatal(err)
	}
	if rec.calls != 1 || !rec.leaseOK || rec.through != 8 || res.Through != 8 {
		t.Fatalf("trim ran %d times, through %d, lease %v", rec.calls, rec.through, rec.leaseOK)
	}
	if leaser.acquired != 1 || leaser.released != 1 {
		t.Fatalf("lease acquired %d released %d", leaser.acquired, leaser.released)
	}
	if f.dest.opens != 6 {
		t.Fatalf("archive must be verified before and again under the lease, opened %d", f.dest.opens)
	}
}

func TestE04TrimCapsAtArchiveCut(t *testing.T) {
	f := newArchiveFixture(t, 8)
	rec := &recorder{}
	cfg := trimConfig(&fakeLeaser{})
	cfg.Through = 20
	if _, err := (Gate{Trimmer: rec.trim}).Trim(context.Background(), cfg, TrimRequest{Verify: verifier(t, f, profile())}); err != nil {
		t.Fatal(err)
	}
	if rec.through != 8 {
		t.Fatalf("trim through %d past the verified cut 8", rec.through)
	}
	cfg.Through = 5
	if _, err := (Gate{Trimmer: rec.trim}).Trim(context.Background(), cfg, TrimRequest{Verify: verifier(t, f, profile())}); err != nil {
		t.Fatal(err)
	}
	if rec.through != 5 {
		t.Fatalf("caller cap 5 ignored: %d", rec.through)
	}
}

// TestE04FailedVerificationNeverTrims: a failed or partial verification,
// before or under the lease, never reaches the executor's unlink steps.
func TestE04FailedVerificationNeverTrims(t *testing.T) {
	f := newArchiveFixture(t, 8)
	rec := &recorder{}
	f.dest.truncated = true
	_, err := (Gate{Trimmer: rec.trim}).Trim(context.Background(), trimConfig(&fakeLeaser{}), TrimRequest{Verify: verifier(t, f, profile())})
	if !errors.Is(err, ErrArchive) || rec.calls != 0 {
		t.Fatalf("partial archive: err %v, trimmer calls %d", err, rec.calls)
	}

	// The hold is released between the first check and the lease: the
	// re-verification under the lease refuses and drops the lease.
	f = newArchiveFixture(t, 8)
	leaser := &fakeLeaser{}
	verify := verifier(t, f, profile())
	n := 0
	flaky := func(ctx context.Context) (Verified, error) {
		n++
		if n == 2 {
			f.dest.holds[holdH] = false
		}
		return verify(ctx)
	}
	rec = &recorder{}
	_, err = (Gate{Trimmer: rec.trim}).Trim(context.Background(), trimConfig(leaser), TrimRequest{Verify: flaky})
	if !errors.Is(err, ErrArchive) || rec.leaseOK || leaser.released != 1 {
		t.Fatalf("re-verification: err %v, lease ok %v, released %d", err, rec.leaseOK, leaser.released)
	}
}

// TestE04RealExecutorNeverTrimsOnFailedVerification drives the real v3
// executor: the verifying leaser refuses inside Acquire, so retention.Trim
// returns before its survey and unlinks nothing (the zero stream views
// would panic if it went further).
func TestE04RealExecutorNeverTrimsOnFailedVerification(t *testing.T) {
	f := newArchiveFixture(t, 8)
	leaser := &fakeLeaser{}
	verify := verifier(t, f, profile())
	n := 0
	flaky := func(ctx context.Context) (Verified, error) {
		n++
		if n == 2 {
			f.dest.keys[keyK] = false
		}
		return verify(ctx)
	}
	_, err := (Gate{}).Trim(context.Background(), trimConfig(leaser), TrimRequest{Verify: flaky})
	if !errors.Is(err, ErrArchive) || leaser.acquired != 1 || leaser.released != 1 {
		t.Fatalf("real executor: err %v acquired %d released %d", err, leaser.acquired, leaser.released)
	}
}

func TestE04TrimRequiresOfflineObligations(t *testing.T) {
	f := newArchiveFixture(t, 8)
	f.archive.Obligations = nil
	rec := &recorder{}
	p := profile()
	set := f.set(t)
	n := need()
	n.Obligations = nil
	verify := func(ctx context.Context) (Verified, error) { return VerifyArchive(ctx, p, set, n, f.dest) }
	_, err := (Gate{Trimmer: rec.trim}).Trim(context.Background(), trimConfig(&fakeLeaser{}),
		TrimRequest{Verify: verify, Offline: []em.UUID{nodeO}})
	if !errors.Is(err, ErrObligation) || rec.calls != 0 {
		t.Fatalf("offline replica without a pinned archive: err %v calls %d", err, rec.calls)
	}
}

func TestE04TrimRequiresStreamCoverage(t *testing.T) {
	f := newArchiveFixture(t, 8)
	rec := &recorder{}
	cfg := trimConfig(&fakeLeaser{})
	other := stream(volA)
	other.Origin = record.UUID(fill(0x77))
	cfg.TargetStream = other
	_, err := (Gate{Trimmer: rec.trim}).Trim(context.Background(), cfg, TrimRequest{Verify: verifier(t, f, profile())})
	if !errors.Is(err, ErrNoCoverage) || rec.calls != 0 {
		t.Fatalf("uncovered stream: err %v calls %d", err, rec.calls)
	}
}

func TestDiskLoss(t *testing.T) {
	f := newArchiveFixture(t, 8)
	v, err := VerifyArchive(context.Background(), profile(), f.set(t), need(), f.dest)
	if err != nil {
		t.Fatal(err)
	}
	out := AfterDiskLoss(closure(), []Verified{v})
	if out.Unavailable || len(out.Candidates) != 1 || out.Candidates[0].Archive != v.Archive {
		t.Fatalf("verified external cut not offered: %+v", out)
	}
	if out := AfterDiskLoss(closure(), nil); !out.Unavailable || out.Reason == "" {
		t.Fatalf("no external set must leave the closure unavailable: %+v", out)
	}
	partial := v
	partial.Volumes = map[em.UUID]bool{volA: true}
	if out := AfterDiskLoss(closure(), []Verified{partial}); !out.Unavailable {
		t.Fatalf("partial cut recovered the closure: %+v", out)
	}
}
