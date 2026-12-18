package fsservice

import (
	"context"
	"fmt"
	"io"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/workstats"
)

// Storage step S4a, commit A4 (docs/design/Storage-core-S4-plan.md 2.1):
// a reap reads only the objects a command hands it, their own pins and the
// release references the service keeps; it neither exports the catalog
// nor scans the journal.

// reapWorkAt measures the forget that lets one unlinked file be reclaimed,
// in a volume with others other files.
func reapWorkAt(t *testing.T, others int) workstats.Snapshot {
	t.Helper()
	f := setup(t, "sim")
	retire := &syntheticRetirement{allow: true, retention: f.c.Selection.Through}
	f.c.Reclamation = retire
	f.c.Segment.MaximumBytes = 16 << 20
	f.c.Apply.MaxFrames, f.c.Apply.MaxBytes = 1<<20, 1<<30
	f.c.Storage.Limits = storage.Limits{Objects: 1 << 16, Entries: 1 << 16, Operations: 1 << 20, Pins: 1 << 16, FileBytes: 16 << 20}
	f.start()
	for i := range others {
		r := f.request(fsapi.Command{Operation: fsapi.Create, Parent: f.c.Storage.Root, Name: fmt.Sprintf("o%05d", i), Mode: 0o666, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}})
		f.request(fsapi.Command{Operation: fsapi.Release, Handle: r.Handle})
	}
	r := f.request(fsapi.Command{Operation: fsapi.Create, Parent: f.c.Storage.Root, Name: "victim", Mode: 0o666, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}})
	f.request(fsapi.Command{Operation: fsapi.Unlink, Parent: f.c.Storage.Root, Name: "victim"})
	if retire.calls != 0 {
		t.Fatalf("an open file was offered for reclaim")
	}
	f.request(fsapi.Command{Operation: fsapi.Release, Handle: r.Handle})
	if retire.calls != 0 {
		t.Fatalf("a looked-up file was offered for reclaim")
	}
	before := workstats.Read()
	f.request(fsapi.Command{Operation: fsapi.Forget, Object: r.Attr.Object, Count: 1})
	work := workstats.Read().Sub(before)
	if retire.calls != 1 {
		t.Fatalf("forget of the last reference of an unlinked file: %d reclaim requests, want 1", retire.calls)
	}
	return work
}

// TestReapWorkBoundedByCatalog: the visited records and journal records
// read by one reap at 16 and 2048 other files.
func TestReapWorkBoundedByCatalog(t *testing.T) {
	small, large := reapWorkAt(t, 16), reapWorkAt(t, 2048)
	t.Logf("visited %d -> %d, journal records read %d -> %d, encoded %d -> %d bytes", small.Visited, large.Visited, small.RecordsRead, large.RecordsRead, small.EncodedBytes, large.EncodedBytes)
	if large.Visited > 2*small.Visited+64 || large.RecordsRead > 2*small.RecordsRead+64 || large.EncodedBytes > 2*small.EncodedBytes+64<<10 {
		t.Fatalf("work of one reap grows with the catalog: visited %d -> %d, journal records %d -> %d, encoded %d -> %d bytes",
			small.Visited, large.Visited, small.RecordsRead, large.RecordsRead, small.EncodedBytes, large.EncodedBytes)
	}
}

// scannedReleases is the full journal scan the releases map replaced: every
// selected HandleRelease frame of object. It is the test oracle.
func scannedReleases(ctx context.Context, s *Service, object fsapi.ObjectID) ([]record.FrameRef, error) {
	reader, err := s.reader(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = reader.Close() }()
	selected := make(map[record.FrameRef]bool, len(s.selection.Effects))
	for _, ref := range s.selection.Effects {
		selected[ref] = true
	}
	var refs []record.FrameRef
	for {
		entry, err := reader.Next(ctx)
		if err == io.EOF {
			return refs, nil
		}
		if err != nil {
			return nil, err
		}
		if release, ok := entry.Record.Payload.(record.HandleRelease); ok && release.Object == object && selected[entry.Reference] {
			refs = append(refs, entry.Reference)
		}
	}
}

// lastReclaim returns the PinsReleased of the last Reclaim frame of object.
func lastReclaim(ctx context.Context, s *Service, object fsapi.ObjectID) ([]record.FrameRef, bool, error) {
	reader, err := s.reader(ctx)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = reader.Close() }()
	var refs []record.FrameRef
	found := false
	for {
		entry, err := reader.Next(ctx)
		if err == io.EOF {
			return refs, found, nil
		}
		if err != nil {
			return nil, false, err
		}
		if r, ok := entry.Record.Payload.(record.Reclaim); ok && r.Object == object {
			refs, found = r.PinsReleased, true
		}
	}
}

// TestReclaimReleasesMatchJournalScan: a reclaim's PinsReleased, taken from
// the releases map, equals the full journal scan, for pins released across
// restarts (discover's part), in this generation (journalProtected's part)
// and by the reap itself (an earlier generation's pin left active).
func TestReclaimReleasesMatchJournalScan(t *testing.T) {
	f := setup(t, "sim")
	retire := &syntheticRetirement{allow: true, fenced: true, retention: f.c.Selection.Through}
	f.c.Reclamation = retire
	f.start()
	create := func(name string) fsapi.ObjectID {
		r := f.request(fsapi.Command{Operation: fsapi.Create, Parent: f.c.Storage.Root, Name: name, Mode: 0o666, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}})
		f.request(fsapi.Command{Operation: fsapi.Release, Handle: r.Handle})
		f.request(fsapi.Command{Operation: fsapi.Forget, Object: r.Attr.Object, Count: 1})
		return r.Attr.Object
	}
	cycle := func(name string) {
		h, code := openFile(f, name)
		if code != fsapi.OK {
			t.Fatalf("open %s: %v", name, code)
		}
		f.request(fsapi.Command{Operation: fsapi.Release, Handle: h})
	}
	restart := func() {
		if err := f.service.Close(); err != nil {
			t.Fatal(err)
		}
		if err := reopen(f); err != nil {
			t.Fatal(err)
		}
	}
	a, b := create("a"), create("b")
	cycle("a")
	cycle("b")
	restart()
	cycle("a")
	// b keeps an active pin of this generation across the next restart:
	// the reclaim must release it (fenced) and cite that release too.
	l := f.request(fsapi.Command{Operation: fsapi.Lookup, Parent: f.c.Storage.Root, Name: "b"})
	if l.Attr == nil || l.Attr.Object != b {
		t.Fatal("lookup b")
	}
	restart()
	cycle("a")
	f.request(fsapi.Command{Operation: fsapi.Unlink, Parent: f.c.Storage.Root, Name: "a"})
	f.request(fsapi.Command{Operation: fsapi.Unlink, Parent: f.c.Storage.Root, Name: "b"})
	for _, id := range []fsapi.ObjectID{a, b} {
		got, found, err := lastReclaim(t.Context(), f.service, id)
		if err != nil {
			t.Fatal(err)
		}
		if !found {
			t.Fatalf("object %v was not reclaimed", id)
		}
		want, err := scannedReleases(t.Context(), f.service, id)
		if err != nil {
			t.Fatal(err)
		}
		if len(want) < 3 || !slices.Equal(got, want) {
			t.Fatalf("object %v: PinsReleased %d refs, the journal scan %d: %v vs %v", id, len(got), len(want), got, want)
		}
		if _, ok := f.service.releases[id]; ok {
			t.Fatalf("object %v: releases entry kept after its reclaim", id)
		}
	}
}
