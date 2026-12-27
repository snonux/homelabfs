package fsservice

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Trace opens only after ordinary store initialization and Put. A lookup
// of CURRENT would be visible even when the file is unchanged afterwards.
type reviewArchiveDisk struct {
	*vfs.OS
	trace   bool
	opened  []string
	missing string
}

func (d *reviewArchiveDisk) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	if d.trace {
		d.opened = append(d.opened, name)
		if flag != os.O_RDONLY {
			return nil, fs.ErrPermission
		}
		if name == d.missing {
			return nil, fs.ErrNotExist
		}
	}
	return d.OS.Open(ctx, name, flag, perm)
}

func reviewArchiveStore(t *testing.T, in TransactionRecovery, heal bool) (*closurestore.Store, *reviewArchiveDisk) {
	t.Helper()
	raw, err := vfs.NewOS(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d := &reviewArchiveDisk{OS: raw}
	t.Cleanup(func() {
		if err := d.Close(); err != nil {
			t.Error(err)
		}
	})
	m := in.Evidence.Checkpoint.Manifest
	var store *closurestore.Store
	if heal {
		store, err = closurestore.OpenHealing(t.Context(), d, m.Cluster, m.Closure, closurestore.Known{}, nil)
	} else {
		store, err = closurestore.Open(t.Context(), d, m.Cluster, m.Closure)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	for ref, data := range in.Evidence.Archives {
		if got, err := store.Put(t.Context(), data); err != nil || got != ref {
			t.Fatalf("put %s: %v", ref.Name, err)
		}
	}
	d.trace = true
	return store, d
}

func TestReviewArchiveReaderPreflight(t *testing.T) {
	in, _ := archivedOrigins(t)
	s, d := reviewArchiveStore(t, in, false)
	healing, hd := reviewArchiveStore(t, in, true)
	in.Evidence.Archives = nil
	if got, err := RecoverArchivedTransactions(t.Context(), in, healing); got != nil ||
		!errors.Is(err, fsapi.Unsupported) || !errors.Is(err, closurestore.ErrRefused) || len(hd.opened) != 0 {
		t.Fatalf("healing store: %v, opened %v", err, hd.opened)
	}
	for name, edit := range map[string]func(*record.MixedClosureCheckpoint){
		"other cluster":  func(c *record.MixedClosureCheckpoint) { c.Manifest.Cluster[0] ^= 1 },
		"other closure":  func(c *record.MixedClosureCheckpoint) { c.Manifest.Closure[0] ^= 1 },
		"mismatched cut": func(c *record.MixedClosureCheckpoint) { c.Mixed.Place.Slot.Serial++ },
		"aggregate limit": func(c *record.MixedClosureCheckpoint) {
			c.Manifest.Archive[len(c.Manifest.Archive)-1].Artifact.Length = 64 << 20
		},
		"repeated hash with different metadata": func(c *record.MixedClosureCheckpoint) {
			c.Manifest.Archive[1].Artifact.SHA256 = c.Manifest.Archive[0].Artifact.SHA256
		},
	} {
		cp := *in.Evidence.Checkpoint
		cp.Manifest.Archive = slices.Clone(cp.Manifest.Archive)
		edit(&cp)
		if got, err := s.ReadMixedArchives(t.Context(), cp); got != nil || !errors.Is(err, closurestore.ErrRefused) || len(d.opened) != 0 {
			t.Fatalf("%s: %v, opened %v", name, err, d.opened)
		}
	}
}

// Keep full journals and request a proof for only the first stream.
// Even then a lost artifact of the other stream must fail the whole read.
func TestReviewArchiveReaderEveryOrigin(t *testing.T) {
	in, _ := archivedOrigins(t)
	s, d := reviewArchiveStore(t, in, false)
	cp := *in.Evidence.Checkpoint
	m := cp.Manifest
	dir := closurestore.Root + "/" + m.Cluster.String() + "/" + m.Closure.String()
	var want []string
	for _, a := range m.Archive {
		want = append(want, dir+"/artifact-"+a.Artifact.Name)
	}
	if m.Archive[0].Stream == m.Archive[len(m.Archive)-1].Stream {
		t.Fatal("expected independent origins")
	}
	in.Evidence.Archives = nil
	in.Evidence.ArchiveThrough = map[record.OriginStream]uint64{m.Archive[0].Stream: 1}
	d.missing = want[len(want)-1]
	if got, err := s.ReadMixedArchives(t.Context(), cp); got != nil || !errors.Is(err, closurestore.ErrCorrupt) {
		t.Fatalf("partial map or wrong error: %v", err)
	}
	if h, err := RecoverArchivedTransactions(t.Context(), in, s); h != nil || !errors.Is(err, fsapi.Stale) {
		t.Fatalf("missing archive outside requested proof: %v", err)
	}
	d.opened, d.missing = nil, ""
	if h, err := RecoverArchivedTransactions(t.Context(), in, s); h == nil || err != nil || !slices.Equal(d.opened, want) {
		t.Fatalf("wanted only the complete list of archives, got %v: %v", d.opened, err)
	}
}

// All artifact bytes are available under the right names. The recovery
// layer still needs to bind them to their original streams and mixed facts.
func TestReviewArchiveReaderCrossedEvidence(t *testing.T) {
	in, _ := archivedOrigins(t)
	s, _ := reviewArchiveStore(t, in, false)
	in.Evidence.Archives = nil
	cp := in.Evidence.Checkpoint
	a := cp.Manifest.Archive
	last := len(a) - 1
	a[0].Artifact, a[last].Artifact = a[last].Artifact, a[0].Artifact
	check := func() {
		t.Helper()
		if _, err := s.ReadMixedArchives(t.Context(), *cp); err != nil {
			t.Fatalf("fixture is not a valid set of artifacts: %v", err)
		}
		if h, err := RecoverArchivedTransactions(t.Context(), in, s); h != nil ||
			!errors.Is(err, fsapi.Stale) || !errors.Is(err, origintxn.ErrContradiction) {
			t.Fatalf("wanted a contradiction in recovered evidence: %v", err)
		}
	}
	check()
	a[0].Artifact, a[last].Artifact = a[last].Artifact, a[0].Artifact
	cp.Mixed.History[0] ^= 1
	check()
}
