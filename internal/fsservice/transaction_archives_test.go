package fsservice

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Close and reopen the store. No checkpoint is published or selected
// through CURRENT and no write-time cache can provide the bytes.
func recoveryArchives(t *testing.T, cp record.MixedClosureCheckpoint, data map[record.ArtifactRef][]byte) *closurestore.Store {
	t.Helper()
	ctx := t.Context()
	disk, err := vfs.NewOS(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := disk.Close(); err != nil {
			t.Error(err)
		}
	})
	open := func() *closurestore.Store {
		s, err := closurestore.Open(ctx, disk, cp.Manifest.Cluster, cp.Manifest.Closure)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := s.Close(); err != nil {
				t.Error(err)
			}
		})
		return s
	}
	s := open()
	for ref, raw := range data {
		if got, err := s.Put(ctx, raw); err != nil || got != ref {
			t.Fatalf("put %q: %v", ref.Name, err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	return open()
}

func TestRecoverArchivedTransactions(t *testing.T) {
	in, indexes := archivedOrigins(t)
	full, err := RecoverTransactions(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	s := recoveryArchives(t, *in.Evidence.Checkpoint, in.Evidence.Archives)
	in.Evidence.Archives = nil
	in.Evidence.ReplayArchive = true
	for _, i := range indexes {
		j := &in.Evidence.Journals[i]
		j.Frames = j.Frames[1:]
	}
	got, err := RecoverArchivedTransactions(t.Context(), in, s)
	if err != nil {
		t.Fatal(err)
	}
	if got.Baseline() != full.Baseline() || !reflect.DeepEqual(got.images, full.images) ||
		!reflect.DeepEqual(got.recovered.Effects(), full.recovered.Effects()) {
		t.Fatal("two-origin archive replay diverged from full journals")
	}
	if _, current, err := s.Current(); err != nil || current || in.Evidence.Archives != nil {
		t.Fatalf("unexpected publication or caller mutation: %v", err)
	}
	j := &in.Evidence.Journals[indexes[0]]
	j.Frames = j.Frames[1:]
	if got, err := RecoverArchivedTransactions(t.Context(), in, s); got != nil || !errors.Is(err, fsapi.Stale) {
		t.Fatalf("journal hole was not rejected: %v", err)
	}
}

func TestRecoverArchivedTransactionsRequiresStore(t *testing.T) {
	in, _ := archivedOrigins(t)
	s := recoveryArchives(t, *in.Evidence.Checkpoint, nil)
	want := func(ctx context.Context, store *closurestore.Store, code error) {
		t.Helper()
		if got, err := RecoverArchivedTransactions(ctx, in, store); got != nil || !errors.Is(err, code) {
			t.Fatalf("wanted %v, got %v", code, err)
		}
	}
	ctx := t.Context()
	want(ctx, s, fsapi.Invalid) // archives supplied twice
	in.Evidence.Archives = nil
	in.Evidence.ArchiveThrough = nil
	want(ctx, nil, fsapi.Invalid)
	want(ctx, s, fsapi.Stale) // even full journals must not hide missing files
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	want(cancelled, s, context.Canceled)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	want(ctx, s, fsapi.Unavailable)
	in.Evidence.Checkpoint = nil
	want(ctx, s, fsapi.Invalid)
}
