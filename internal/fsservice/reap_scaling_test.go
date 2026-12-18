package fsservice

import (
	"context"
	"fmt"
	"io"
	"reflect"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/workstats"
)

// TestReapWorkBoundedByCatalog (storage step S4a A4, plan
// docs/design/Storage-core-S4-plan.md 2.1 and 3): the work of reaping one
// unlinked file does not grow with the number of other files, pins and
// released pins in the volume. Before A4 every release, forget and unlink
// exported (and synced) the whole catalog and scanned the whole journal
// for each orphan's releases.
//
// One unit: create a file, write 4 KiB, unlink it, release the handle and
// forget the create's lookup (that drop reaps it: one reclaim). 16 vs 512 other files, each opened
// and released once (a pin and a release each in the journal).
func TestReapWorkBoundedByCatalog(t *testing.T) {
	bounded(t, "reap", reapPoint(t, 16), reapPoint(t, 512))
}

func reapPoint(t *testing.T, files int) work {
	retire := &syntheticRetirement{allow: true}
	s := newScalingWith(t, func(c *Config) {
		retire.retention = c.Selection.Through
		c.Reclamation = retire
	})
	for i := range files {
		h := s.create(s.c.Storage.Root, fmt.Sprintf("o%05d", i)).Handle
		s.ok(fsapi.Command{Operation: fsapi.Release, Handle: h})
		l := s.ok(fsapi.Command{Operation: fsapi.Lookup, Parent: s.c.Storage.Root, Name: fmt.Sprintf("o%05d", i)})
		o := s.ok(fsapi.Command{Operation: fsapi.Open, Object: l.Attr.Object, Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly}})
		s.ok(fsapi.Command{Operation: fsapi.Release, Handle: o.Handle})
		s.ok(fsapi.Command{Operation: fsapi.Forget, Object: l.Attr.Object, Count: 1})
	}
	// The units work in their own directory: the parent's link count is
	// still counted from its names until S4b (TestApplyWorkBoundedByCatalog
	// rows), and that is not reap work.
	dir := s.ok(fsapi.Command{Operation: fsapi.Mkdir, Parent: s.c.Storage.Root, Name: "units", Mode: 0o755}).Attr.Object
	unit := 0
	reapOne := func() {
		unit++
		name := fmt.Sprintf("v%05d", unit)
		r := s.create(dir, name)
		s.ok(fsapi.Command{Operation: fsapi.Write, Handle: r.Handle, Data: make([]byte, 4096)})
		s.ok(fsapi.Command{Operation: fsapi.Unlink, Parent: dir, Name: name})
		s.ok(fsapi.Command{Operation: fsapi.Release, Handle: r.Handle})
		calls := retire.calls
		s.ok(fsapi.Command{Operation: fsapi.Forget, Object: r.Attr.Object, Count: 1})
		if retire.calls == calls {
			t.Fatalf("unit %d: the release reaped nothing", unit)
		}
	}
	reapOne() // warm
	before, io := workstats.Read(), *s.io.snapshot()
	start := time.Now()
	const n = 5
	for range n {
		reapOne()
	}
	elapsed := time.Since(start)
	d, now := workstats.Read().Sub(before), s.io.snapshot()
	return work{d.HashedBytes / n, d.PayloadHashedBytes / n, d.EncodedBytes / n, d.RecordsRead / n, d.RecordBytesRead / n, d.Visited / n, d.IndexRecords / n,
		(now.read - io.read) / n, (now.written - io.written) / n, (now.syncs - io.syncs) / n, (now.opens - io.opens) / n, elapsed / n}
}

// recordingRetirement wraps syntheticRetirement and keeps every request.
type recordingRetirement struct {
	*syntheticRetirement
	requests []RetirementRequest
}

func (r *recordingRetirement) AuthorizeRetirement(ctx context.Context, q RetirementRequest) (RetirementProof, error) {
	r.requests = append(r.requests, q)
	return r.syntheticRetirement.AuthorizeRetirement(ctx, q)
}

// journalReleases is the scan the releases map replaced: every selected
// HandleRelease frame of object, in journal order.
func journalReleases(t *testing.T, s *Service, object fsapi.ObjectID) []record.FrameRef {
	t.Helper()
	reader, err := s.reader(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()
	selected := map[record.FrameRef]bool{}
	for _, ref := range s.selection.Effects {
		selected[ref] = true
	}
	var refs []record.FrameRef
	for {
		e, err := reader.Next(t.Context())
		if err == io.EOF {
			return refs
		}
		if err != nil {
			t.Fatal(err)
		}
		if release, ok := e.Record.Payload.(record.HandleRelease); ok && release.Object == object && selected[e.Reference] {
			refs = append(refs, e.Reference)
		}
	}
}

// TestReleasesMatchJournalScan (S4a A4): the drains a reclaim binds come
// from the releases map, filled at start by discover and online by every
// journaled release. After restarts they equal a full journal scan, both
// for a reap online and for the start sweep.
func TestReleasesMatchJournalScan(t *testing.T) {
	for _, atStart := range []bool{false, true} {
		t.Run(fmt.Sprintf("start-sweep-%t", atStart), func(t *testing.T) {
			f := setup(t, "sim")
			policy := &recordingRetirement{syntheticRetirement: &syntheticRetirement{retention: f.c.Selection.Through}}
			f.c.Reclamation = policy
			f.start()
			r := f.create(f.c.Storage.Root, "x")
			id := r.Attr.Object
			f.ok(fsapi.Command{Operation: fsapi.Release, Handle: r.Handle})
			f.ok(fsapi.Command{Operation: fsapi.Forget, Object: id, Count: 1})
			for gen := range 3 {
				for range 2 + gen {
					l := f.ok(fsapi.Command{Operation: fsapi.Lookup, Parent: f.c.Storage.Root, Name: "x"})
					o := f.ok(fsapi.Command{Operation: fsapi.Open, Object: id, Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly}})
					f.ok(fsapi.Command{Operation: fsapi.Release, Handle: o.Handle})
					f.ok(fsapi.Command{Operation: fsapi.Forget, Object: l.Attr.Object, Count: 1})
				}
				restartClean(t, f)
			}
			f.ok(fsapi.Command{Operation: fsapi.Unlink, Parent: f.c.Storage.Root, Name: "x"})
			want := journalReleases(t, f.service, id)
			if len(want) < 9 {
				t.Fatalf("only %d releases journaled", len(want))
			}
			policy.allow = true
			if atStart {
				restartClean(t, f)
			} else {
				f.ok(fsapi.Command{Operation: fsapi.Reap})
			}
			var got *RetirementRequest
			for i := range policy.requests {
				if policy.requests[i].Object.Attr.Object == id {
					got = &policy.requests[i]
				}
			}
			if got == nil {
				t.Fatal("the orphan was never offered for retirement")
			}
			if !reflect.DeepEqual(got.Releases, want) {
				t.Fatalf("reclaim binds releases %v, the journal scan %v", got.Releases, want)
			}
			assertCode(t, f.request(fsapi.Command{Operation: fsapi.Getattr, Object: id}), fsapi.NotFound)
		})
	}
}

// restartClean closes the service and starts it again in a new workspace.
func restartClean(t *testing.T, f *fixture) {
	t.Helper()
	if err := f.service.Close(); err != nil {
		t.Fatal(err)
	}
	f.service = nil
	if err := reopen(f); err != nil {
		t.Fatal(err)
	}
}
