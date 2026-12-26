package receiver

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// StageArtifacts includes the claim ranges named by the baseline itself.
// Only verified bytes can introduce a new artifact name. Older opaque
// baselines have no indirect files.
func StageArtifacts(m record.ClosureCheckpoint, data []byte) ([]record.ArtifactRef, error) {
	a := m.Baseline
	if uint64(len(data)) != a.Length || sha256.Sum256(data) != a.SHA256 {
		return nil, fmt.Errorf("%w: baseline differs from manifest", ErrStagingBlocked)
	}
	refs, err := stageArtifacts(m)
	if err != nil || !baseline.IsBaseline(data) {
		return refs, err
	}
	if a.Length > maxStagePart {
		return nil, fmt.Errorf("receiver: baseline exceeds the claim discovery bound")
	}
	b, err := baseline.Decode(m, data)
	if err != nil {
		return nil, errors.Join(ErrStagingBlocked, err)
	}
	names := make(map[string]bool, len(refs))
	for _, ref := range refs {
		names[ref.Name] = true
	}
	for _, span := range b.Ranges {
		if names[span.Artifact.Name] {
			return nil, fmt.Errorf("%w: duplicate claim artifact %s", ErrStagingBlocked, span.Artifact.Name)
		}
		names[span.Artifact.Name] = true
		refs = append(refs, span.Artifact)
	}
	if _, err := stageBytes(0, refs); err != nil {
		return nil, err
	}
	return refs, nil
}

// discoverClaims borrows chunks already checked against a verified table.
// A large opaque baseline needs only its first chunk for this decision.
func discoverClaims(m record.ClosureCheckpoint, chunk func(uint64) ([]byte, error)) ([]record.ArtifactRef, error) {
	a := m.Baseline
	if a.Length == 0 {
		return stageArtifacts(m)
	}
	data, err := chunk(0)
	if err != nil {
		return nil, err
	}
	if !baseline.IsBaseline(data) {
		return stageArtifacts(m)
	}
	if a.Length > maxStagePart {
		return nil, fmt.Errorf("receiver: baseline exceeds the claim discovery bound")
	}
	for i := uint64(1); i < chunkCount(a); i++ {
		part, err := chunk(i)
		if err != nil {
			return nil, err
		}
		data = append(data, part...)
	}
	return StageArtifacts(m, data)
}

func (r *Receiver) stagedRefs(ctx context.Context, p *stagePlan) ([]record.ArtifactRef, error) {
	return discoverClaims(p.m, func(i uint64) ([]byte, error) {
		return r.readChunk(ctx, p, p.m.Baseline, i)
	})
}

func installedRefs(ctx context.Context, b segment.Backend, dir string, m record.ClosureCheckpoint) (_ []record.ArtifactRef, retErr error) {
	a := m.Baseline
	f, err := b.Open(ctx, dir+"/"+a.Name, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	return discoverClaims(m, func(i uint64) ([]byte, error) {
		buf := make([]byte, min(stagePiece, a.Length-i*stagePiece))
		n, err := f.ReadAt(ctx, buf, int64(i*stagePiece))
		if err != nil && err != io.EOF {
			return nil, err
		}
		if n != len(buf) {
			return nil, fmt.Errorf("receiver: installed baseline truncated: %w", ErrStagingBlocked)
		}
		return buf, nil
	})
}

// Before INTENT there are no local chunks. Count the indirect files in
// both copies before agreeing to any disk use.
func offeredRefs(ctx context.Context, p *stagePlan, holders []StageSource) ([]record.ArtifactRef, error) {
	a := p.m.Baseline
	if _, err := stageBytes(0, p.refs); err != nil {
		return nil, err
	}
	want := int64(chunkCount(a) * sha256.Size)
	req := StageRequest{Checkpoint: p.d, Part: PartTable, Artifact: a.Name}
	table, err := fetchPart(ctx, holders, req, want, func(raw []byte) bool { return validTable(a, raw) })
	if err != nil {
		return nil, err
	}
	return discoverClaims(p.m, func(i uint64) ([]byte, error) {
		return fetchChunk(ctx, holders, p.d, a, i, tableHash(table, i))
	})
}
