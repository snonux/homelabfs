package retain

import (
	"context"
	"errors"
	"fmt"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/retention"
)

// Trimmer runs one trim; retention.Trim is the default.
type Trimmer func(ctx context.Context, cfg retention.TrimConfig) (retention.TrimResult, error)

// Gate admits a trim of emergency history only behind a verified archive.
// Its zero value uses retention.Trim unchanged.
type Gate struct {
	Trimmer Trimmer
}

// TrimRequest names how to verify the recovery set (VerifyArchive with the
// plan's profile, set and need) and the closure's offline and barred
// replicas (Unserved), each of which the archive must pin.
type TrimRequest struct {
	Verify  func(ctx context.Context) (Verified, error)
	Offline []em.UUID
}

// Trim verifies the recovery set, caps cfg.Through at the verified cut of
// cfg.TargetStream and runs the trimmer with a Leaser that verifies the
// same archive again once the executor holds its retention lease (the
// lease serializes GC with closure transitions). A failed or partial
// verification at either point never reaches the executor's unlink steps.
func (g Gate) Trim(ctx context.Context, cfg retention.TrimConfig, req TrimRequest) (retention.TrimResult, error) {
	trimmer := g.Trimmer
	if trimmer == nil {
		trimmer = retention.Trim
	}
	if req.Verify == nil || cfg.Leases == nil {
		return retention.TrimResult{}, refuse("trim without a verifier or leaser")
	}
	v, err := verify(ctx, req)
	if err != nil {
		return retention.TrimResult{}, err
	}
	cut := v.Through[cfg.TargetStream]
	if cut == 0 {
		return retention.TrimResult{}, fmt.Errorf("%w: stream %x/%x", ErrNoCoverage, cfg.TargetStream.Volume[:4], cfg.TargetStream.Origin[:4])
	}
	if cfg.Through == 0 || cfg.Through > cut {
		cfg.Through = cut
	}
	cfg.Leases = verifyingLeaser{inner: cfg.Leases, req: req, want: v.Archive, stream: cfg.TargetStream, cut: cut}
	return trimmer(ctx, cfg)
}

// verify runs req.Verify and requires every offline replica pinned.
func verify(ctx context.Context, req TrimRequest) (Verified, error) {
	v, err := req.Verify(ctx)
	if err != nil {
		if !errors.Is(err, ErrArchive) {
			err = refuse("%w", err)
		}
		return Verified{}, err
	}
	for _, r := range req.Offline {
		if !contains(v.Obligations, r) {
			return Verified{}, fmt.Errorf("%w: offline replica %x not pinned by the archive", ErrObligation, r)
		}
	}
	return v, nil
}

// verifyingLeaser re-verifies the archive under the acquired lease and
// drops the lease when verification fails or names another archive or cut.
type verifyingLeaser struct {
	inner  retention.Leaser
	req    TrimRequest
	want   em.ObjectRef
	stream record.OriginStream
	cut    uint64
}

func (l verifyingLeaser) Acquire(ctx context.Context, volume record.UUID) (retention.Lease, error) {
	lease, err := l.inner.Acquire(ctx, volume)
	if err != nil {
		return nil, err
	}
	v, err := verify(ctx, l.req)
	if err == nil && (v.Archive != l.want || v.Through[l.stream] != l.cut) {
		err = refuse("archive changed between verification and lease")
	}
	if err != nil {
		return nil, errors.Join(err, lease.Release())
	}
	return lease, nil
}
