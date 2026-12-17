package fsservice

import (
	"context"
	"fmt"
	"io/fs"
	"math/rand"
	"os"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// faultFS fails the next open for writing once armed: the store's apply then
// fails with IO after the command was protected (an injected store error).
type faultFS struct {
	storage.Filesystem
	armed *atomic.Bool
}

func (f faultFS) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	if flag&(os.O_WRONLY|os.O_RDWR) != 0 && f.armed.CompareAndSwap(true, false) {
		return nil, fmt.Errorf("%w: injected store write failure", fsapi.IO)
	}
	return f.Filesystem.Open(ctx, name, flag, perm)
}

// TestLazyPlanPropertyRandomSequences (task 7z4, review round 1): random
// command sequences are applied in order through the service, over several
// seeds, with tight budgets, one injected store failure and one plain
// restart in the middle. Before every command the lazy plan must decide
// exactly as the full-image plan (same mutation or error; same observed
// result for reads and sync) and the running-totals budget check must agree
// with the former full sum. After every command the running totals and
// the name order must equal a full recount, the totals must equal the
// export's count, and every directory's READDIR pages must equal its sorted
// live names.
func TestLazyPlanPropertyRandomSequences(t *testing.T) {
	var refused, ok, faults, restarts int
	for seed := int64(1); seed <= 8; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			s := runProperty(t, seed, 150)
			refused += s.refused
			ok += s.ok
			faults += s.faults
			restarts += s.restarts
		})
	}
	t.Logf("ok=%d refused=%d faults=%d restarts=%d", ok, refused, faults, restarts)
	if ok < 300 || refused < 20 || faults < 8 || restarts < 16 {
		t.Fatalf("the sequences do not exercise enough: ok=%d refused=%d faults=%d restarts=%d", ok, refused, faults, restarts)
	}
}

type propertyStats struct{ ok, refused, faults, restarts int }

func runProperty(t *testing.T, seed int64, steps int) propertyStats {
	rng := rand.New(rand.NewSource(seed))
	f := setup(t, "sim")
	f.c.Segment.MaximumBytes = 1 << 20
	f.c.Storage.Limits = storage.Limits{Objects: 14, Entries: 24, Operations: 500}
	f.c.Limits.LogicalBytes = 6000
	f.c.Limits.Handles = 1 << 12
	f.c.Limits.Lookups = 1 << 12
	armed := &atomic.Bool{}
	wrap := func() { f.c.Workspace.Data = faultFS{f.c.Workspace.Data, armed} }
	wrap()
	f.start()
	ctx := t.Context()
	root := f.c.Storage.Root
	names := []string{"a", "b", "c", "d", "e"}
	handles := map[fsapi.OpenHandle]fsapi.ObjectID{}
	var stats propertyStats
	restart := func() {
		t.Helper()
		armed.Store(false)
		if err := f.service.Close(); err != nil {
			t.Fatal(err)
		}
		f.service = nil
		for _, r := range f.roots {
			r.(*vfs.Simulator).Crash()
		}
		f.workspace()
		wrap()
		f.start()
		clear(handles)
		stats.restarts++
	}
	faultAt, restartAt := steps/3+rng.Intn(steps/6), 2*steps/3
	for step := range steps {
		if step == restartAt {
			restart()
		}
		store := f.service.applied.Store
		image, err := store.Export(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var objects, dirs []fsapi.ObjectID
		for _, o := range image.Objects {
			objects = append(objects, o.Attr.Object)
			if o.Attr.Kind == fsapi.Directory && o.Attr.Nlink > 0 {
				dirs = append(dirs, o.Attr.Object)
			}
		}
		dir := func() fsapi.ObjectID { return dirs[rng.Intn(len(dirs))] }
		name := func() string { return names[rng.Intn(len(names))] }
		object := func() fsapi.ObjectID { return objects[rng.Intn(len(objects))] }
		var open []fsapi.OpenHandle
		for h := range handles {
			open = append(open, h)
		}
		slices.Sort(open)
		c, planned := randomCommand(rng, dir, name, object, open, handles, step == faultAt)
		c.Mount = root.Home
		checkPlans(t, step, c, planned, image, store, f)
		if step == faultAt {
			armed.Store(true)
		}
		r := f.request(c)
		switch {
		case step == faultAt && f.service.State() == Serving:
			// Refused before any payload was written (a budget, a missing
			// name): no store write happened. Try again at the next step.
			if !armed.CompareAndSwap(true, false) {
				t.Fatalf("step %d: the store failed but the service still serves (%v)", step, r.Code)
			}
			faultAt++
			if r.Code == fsapi.NoSpace {
				stats.refused++
			}
		case step == faultAt:
			if r.Code != fsapi.IO || f.service.State() != Blocked {
				t.Fatalf("step %d: injected store failure gave %v, state %v", step, r.Code, f.service.State())
			}
			stats.faults++
			restart()
		case f.service.State() != Serving:
			t.Fatalf("step %d %+v: service %v after %v", step, c, f.service.State(), r.Code)
		case r.Code == fsapi.OK:
			stats.ok++
			if c.Operation == fsapi.Create && r.Handle != 0 {
				handles[r.Handle] = r.Attr.Object
			}
		case r.Code == fsapi.NoSpace:
			stats.refused++
		}
		checkCatalog(t, step, f)
	}
	return stats
}

// randomCommand draws one command of any kind. planned reports whether it
// goes through prepareMutation (the others are compared as observations).
// fault draws a write with data, which applies a payload.
func randomCommand(rng *rand.Rand, dir func() fsapi.ObjectID, name func() string, object func() fsapi.ObjectID, open []fsapi.OpenHandle, handles map[fsapi.OpenHandle]fsapi.ObjectID, fault bool) (fsapi.Command, bool) {
	handle := func() (fsapi.OpenHandle, fsapi.ObjectID) {
		h := open[rng.Intn(len(open))]
		return h, handles[h]
	}
	kind := rng.Intn(15)
	if fault {
		kind = 11
	}
	if (kind == 11 || kind == 12 || kind == 13) && len(open) == 0 {
		kind = 0
	}
	mode := uint16(0o600 + rng.Intn(0o100))
	switch kind {
	case 0:
		return fsapi.Command{Operation: fsapi.Create, Parent: dir(), Name: name(), Mode: 0o644, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}}, true
	case 1:
		return fsapi.Command{Operation: fsapi.Mkdir, Parent: dir(), Name: name(), Mode: 0o755}, true
	case 2:
		return fsapi.Command{Operation: fsapi.Unlink, Parent: dir(), Name: name()}, true
	case 3:
		return fsapi.Command{Operation: fsapi.Rmdir, Parent: dir(), Name: name()}, true
	case 4:
		return fsapi.Command{Operation: fsapi.RenameOp, Parent: dir(), Name: name(), Destination: dir(), NewName: name(), NoReplace: rng.Intn(4) == 0}, true
	case 5:
		return fsapi.Command{Operation: fsapi.LinkOp, Object: object(), Destination: dir(), NewName: name()}, true
	case 6:
		return fsapi.Command{Operation: fsapi.Truncate, Object: object(), Size: int64(rng.Intn(3000))}, true
	case 7:
		return fsapi.Command{Operation: fsapi.SymlinkOp, Parent: dir(), Name: name(), Data: []byte("target")}, true
	case 8:
		return fsapi.Command{Operation: fsapi.Setattr, Object: object(), Attributes: fsapi.Attributes{Mode: &mode}}, true
	case 9:
		return fsapi.Command{Operation: fsapi.Getattr, Object: object()}, false
	case 10:
		return fsapi.Command{Operation: fsapi.Readdir, Object: dir(), Limit: 1 + rng.Intn(3)}, false
	case 11:
		h, id := handle()
		data := make([]byte, 1+rng.Intn(1500))
		rng.Read(data)
		offset := int64(rng.Intn(3000))
		if fault {
			offset, data = 0, data[:1]
		}
		return fsapi.Command{Operation: fsapi.Write, Handle: h, Object: id, Offset: offset, Data: data}, true
	case 12:
		h, id := handle()
		return fsapi.Command{Operation: fsapi.Sync, Handle: h, Object: id, Durability: fsapi.FileDurability}, false
	case 13:
		h, id := handle()
		return fsapi.Command{Operation: fsapi.Read, Handle: h, Object: id, Offset: int64(rng.Intn(2000)), Size: int64(rng.Intn(1000))}, false
	default:
		return fsapi.Command{Operation: fsapi.Statfs, Object: dir()}, false
	}
}

// checkPlans compares the lazy plan with the full-image plan for c before
// it runs: the mutation or error, the budget decision against the former
// full sum, and for the other commands the observed result.
func checkPlans(t *testing.T, step int, c fsapi.Command, planned bool, image storage.Image, store *storage.Store, f *fixture) {
	t.Helper()
	ctx := t.Context()
	root := f.c.Storage.Root
	cred := fsapi.Cred{UID: 1000, GID: 1001}
	fresh := func() (*plan, *plan) {
		lazy, err := storePlan(ctx, store, fixedClock{}.Now())
		if err != nil {
			t.Fatal(err)
		}
		return newPlan(image, fixedClock{}.Now()), lazy
	}
	if !planned {
		full, lazy := fresh()
		if c.Operation == fsapi.Sync {
			_, wantErr := full.object(c.Object)
			_, gotErr := lazy.object(c.Object)
			if gotErr != wantErr {
				t.Fatalf("step %d sync: lazy %v, full %v", step, gotErr, wantErr)
			}
			return
		}
		want, _, wantErr := observeCommitted(ctx, c, full, countImage(image), store, f.service.config.Limits, f.service.config.Storage.Limits)
		got, _, gotErr := observeCommitted(ctx, c, lazy, lazy.totals, store, f.service.config.Limits, f.service.config.Storage.Limits)
		if fmt.Sprint(gotErr) != fmt.Sprint(wantErr) || !reflect.DeepEqual(got, want) {
			t.Fatalf("step %d %+v: lazy %+v %v, full %+v %v", step, c, got, gotErr, want, wantErr)
		}
		return
	}
	config := planningConfig{root: root, storageLimits: f.service.config.Storage.Limits, logicalBytes: f.service.config.Limits.LogicalBytes,
		identities: func(context.Context, bool) (fsapi.UUID, fsapi.ObjectID, error) {
			return uid(777), fsapi.ObjectID{Home: root.Home, Allocation: uid(9000)}, nil
		}}
	full, lazy := fresh()
	want, wantErr := prepareMutation(ctx, cred, c, full, config)
	got, gotErr := prepareMutation(ctx, cred, c, lazy, config)
	if fmt.Sprint(gotErr) != fmt.Sprint(wantErr) || !reflect.DeepEqual(got, want) {
		t.Fatalf("step %d %+v: lazy %+v %v, full %+v %v", step, c, got.Mutation, gotErr, want.Mutation, wantErr)
	}
	open := config
	open.storageLimits, open.logicalBytes = storage.Limits{Objects: 1 << 20, Entries: 1 << 20, Operations: 1 << 20}, 1<<62
	_, unbounded := fresh()
	if _, err := prepareMutation(ctx, cred, c, unbounded, open); err != nil {
		return
	}
	// The configured budgets, and budgets at the exact current counts, so
	// every limit's boundary is decided at every step.
	t0 := unbounded.totals
	exact := int64(t0.Bytes.Lo)
	for _, b := range []struct {
		limits storage.Limits
		bytes  int64
	}{
		{config.storageLimits, config.logicalBytes},
		{storage.Limits{Objects: t0.Objects + t0.Retired}, 1 << 40},
		{storage.Limits{Objects: t0.Objects + t0.Retired + 1}, 1 << 40},
		{storage.Limits{Entries: t0.Entries}, 1 << 40},
		{storage.Limits{Entries: t0.Entries + 1}, 1 << 40},
		{storage.Limits{Operations: t0.Receipts}, 1 << 40},
		{storage.Limits{Operations: t0.Receipts + 1}, 1 << 40},
		{storage.Limits{}, exact},
		{storage.Limits{}, exact + 1},
	} {
		former := formerAdmitPlan(image, unbounded, b.limits, b.bytes)
		if now := admitPlan(unbounded, b.limits, b.bytes); now != former {
			t.Fatalf("step %d %+v budget %+v/%d: running totals admit %v, the former full sum %v", step, c, b.limits, b.bytes, now, former)
		}
	}
}

// checkCatalog compares the running totals and name order with full counts,
// and every live directory's READDIR pages (store and service) with its
// sorted live names in the export.
func checkCatalog(t *testing.T, step int, f *fixture) {
	t.Helper()
	ctx := t.Context()
	store := f.service.applied.Store
	totals, err := store.VerifyIndex(ctx)
	if err != nil {
		t.Fatalf("step %d: %v", step, err)
	}
	image, err := store.Export(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if counted := countImage(image); counted != totals {
		t.Fatalf("step %d: running totals %+v, export counts %+v", step, totals, counted)
	}
	live := map[fsapi.ObjectID][]string{}
	for _, e := range image.Entries {
		if e.Target != nil {
			live[e.Parent] = append(live[e.Parent], e.Name)
		}
	}
	for _, o := range image.Objects {
		if o.Attr.Kind != fsapi.Directory || o.Attr.Nlink == 0 {
			continue
		}
		d := o.Attr.Object
		want := live[d]
		slices.Sort(want)
		var got, served []string
		for after := ""; ; {
			page, err := store.ReadDir(ctx, d, after, 2)
			if err != nil {
				t.Fatalf("step %d readdir %v: %v", step, d, err)
			}
			for _, e := range page {
				got = append(got, e.Name)
			}
			if len(page) < 2 {
				break
			}
			after = page[len(page)-1].Name
		}
		var revision uint64
		for after := ""; ; {
			r := f.ok(fsapi.Command{Operation: fsapi.Readdir, Object: d, After: after, DirectoryRevision: revision, Limit: 2})
			revision = r.DirectoryRevision
			for _, e := range r.Entries {
				served = append(served, e.Name)
			}
			if len(r.Entries) < 2 {
				break
			}
			after = r.Entries[len(r.Entries)-1].Name
		}
		if !slices.Equal(got, want) || !slices.Equal(served, want) {
			t.Fatalf("step %d dir %v: store pages %v, served pages %v, want %v", step, d, got, served, want)
		}
	}
}
