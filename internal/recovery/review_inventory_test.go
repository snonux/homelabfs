package recovery_test

import (
	"context"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery"
)

// The daemon enumerates directories using the candidate. A discovered
// authority can contain more volumes even though all scans individually
// match it. A directory for the added volume was never in the listing.
func TestReviewInventoryAddedVolume(t *testing.T) {
	w := newWorld(t)
	w.crash()
	candidate := w.authority
	actual := candidate
	actual.ManifestVersion++
	extra := candidate.Volumes[0]
	extra.Volume = uid(0x12)
	actual.Volumes = append(slices.Clone(candidate.Volumes), extra)
	overlooked := w.stream
	overlooked.Volume, overlooked.Journal = extra.Volume, uid(0xac)
	mkdirAll(t, w.disk, segment.OriginDirectory(overlooked))
	lookup := func(ctx context.Context, a record.NormalAuthority) ([]record.OriginStream, error) {
		return normalnode.EarlierStreams(ctx, w.disk, a, w.stream.Origin, uid(0xba))
	}
	for _, a := range []record.NormalAuthority{candidate, actual} {
		if streams, err := lookup(w.ctx, a); err != nil || len(streams) != len(a.Volumes) {
			t.Fatalf("fixture %v %v", streams, err)
		}
	}
	m := reviewInventoryMachine(t, w, candidate, actual, func(ctx context.Context) ([]record.OriginStream, error) { return lookup(ctx, candidate) })
	for range 4 {
		if _, err := m.Step(w.ctx); err != nil {
			t.Fatal(err)
		}
	}
	s := m.Status()
	if s.Phase != recovery.Discovering || s.Hold != recovery.Quarantined || s.Reason != "inventory-authority" {
		t.Fatalf("unscanned directory %s, status %+v, steps %v", segment.OriginDirectory(overlooked), s, w.log)
	}
}

func reviewInventoryMachine(t *testing.T, w *world, candidate, actual record.NormalAuthority, list func(context.Context) ([]record.OriginStream, error)) *recovery.Machine {
	t.Helper()
	ptr := w.pointer()
	hash, err := record.NormalAuthorityHash(actual)
	if err != nil {
		t.Fatal(err)
	}
	ptr.Authority = hash
	hints := recovery.Hints{Candidate: &candidate, Pointer: ptr}
	h := w.harness(hints)
	h.disc.authority = actual
	cfg := inventoryConfig(w, h, hints)
	cfg.ListStreams = list
	m, err := recovery.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

type reviewWrongScan struct{ recovery.Disk }

func (d reviewWrongScan) Scan(ctx context.Context, s record.OriginStream) (recovery.Scan, error) {
	x, err := d.Disk.Scan(ctx, s)
	x.Stream.Journal = uid(0xba)
	return x, err
}

func TestReviewInventorySubstitutedScan(t *testing.T) {
	w := newWorld(t)
	w.crash()
	hints := recovery.Hints{Candidate: &w.authority, Pointer: w.pointer()}
	h := w.harness(hints)
	cfg := inventoryConfig(w, h, hints)
	cfg.ListStreams = func(context.Context) ([]record.OriginStream, error) { return []record.OriginStream{w.stream}, nil }
	cfg.Disk = reviewWrongScan{cfg.Disk}
	m, err := recovery.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	s, err := m.Run(w.ctx)
	if err == nil || s.Phase != recovery.LocalVerify || s.RecoveryReady || contains(w.log, "discover") || !contains(w.log, "scan") {
		t.Fatalf("wrong journal in scan: %v %v %v", s, err, w.log)
	}
}

// A count alone cannot show whether a volume with no old directory
// retained the identity under which the daemon looked for its journals.
func TestReviewInventoryUnlistedEpoch(t *testing.T) {
	for _, change := range []bool{false, true} {
		w := newWorld(t)
		w.crash()
		candidate := w.authority
		other := candidate.Volumes[0]
		other.Volume = uid(0x12)
		candidate.Volumes = append(slices.Clone(candidate.Volumes), other)
		actual := candidate
		actual.Volumes = slices.Clone(candidate.Volumes)
		if change {
			actual.ManifestVersion++
			actual.Volumes[1].Epoch++
		}
		m := reviewInventoryMachine(t, w, candidate, actual, func(ctx context.Context) ([]record.OriginStream, error) {
			return normalnode.EarlierStreams(ctx, w.disk, candidate, w.stream.Origin, uid(0xba))
		})
		for range 4 {
			if _, err := m.Step(w.ctx); err != nil {
				t.Fatal(err)
			}
		}
		s := m.Status()
		if change && (s.Phase != recovery.Discovering || s.Hold != recovery.Quarantined) {
			t.Fatalf("unlisted volume changed: %+v", s)
		}
		if !change && s.Phase != recovery.Reconciling {
			t.Fatalf("unlisted volume unchanged: %+v", s)
		}
	}
}
