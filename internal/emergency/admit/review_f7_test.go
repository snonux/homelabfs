package admit

import (
	"context"
	"errors"
	"testing"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/vfs"
)

type f7Disk struct {
	*vfs.Simulator
	path    string
	failure error
}

func (d *f7Disk) SyncDir(ctx context.Context, path string) error {
	if path == d.path && d.failure != nil {
		return d.failure
	}
	return d.Simulator.SyncDir(ctx, path)
}

// The frame name exists after Rename even if the directory sync failed.
// Reopening must not credit that frame until its name is durable.
func TestReviewF7SuffixNeedsSyncedName(t *testing.T) {
	p, _ := openPeer(t, newWorld(t))
	data, ref := pin(2)
	want := []em.RecordRef{ref}
	d := &f7Disk{Simulator: newDisk(t, 900)}
	ctx := t.Context()
	s, err := p.OpenSuffix(ctx, d, want)
	if err != nil {
		t.Fatal(err)
	}
	d.path, d.failure = s.dir, errors.New("suffix name sync refused")
	if err := s.Accept(ctx, 0, data); !errors.Is(err, d.failure) || s.Complete() {
		t.Fatalf("publish: %v", err)
	}
	again, err := p.OpenSuffix(ctx, d, want)
	if !errors.Is(err, d.failure) || again != nil {
		t.Fatalf("reopened unsynced frame: stage %v, error %v", again != nil, err)
	}
	d.failure = nil
	again, err = p.OpenSuffix(ctx, d, want)
	if err != nil || !again.Complete() {
		t.Fatalf("after successful sync: %v", err)
	}
}

// A partial prefix also requires a synced name before returning coverage.
func TestConfirmF7PartialCoverage(t *testing.T) {
	p, _ := openPeer(t, newWorld(t))
	data, first := pin(2)
	_, second := pin(3)
	want := []em.RecordRef{first, second}
	d := &f7Disk{Simulator: newDisk(t, 901)}
	ctx := t.Context()
	s, err := p.OpenSuffix(ctx, d, want)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Accept(ctx, 0, data); err != nil {
		t.Fatal(err)
	}
	d.path, d.failure = s.dir, errors.New("prefix sync unavailable")
	if again, err := p.OpenSuffix(ctx, d, want); again != nil || !errors.Is(err, d.failure) {
		t.Fatalf("prefix returned while sync unavailable: %v", err)
	}
	d.failure = nil
	again, err := p.OpenSuffix(ctx, d, want)
	if err != nil || again.Coverage() != 1 || again.Complete() {
		t.Fatalf("expected one verified frame: %v", err)
	}
}
