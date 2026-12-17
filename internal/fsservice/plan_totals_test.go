package fsservice

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// TestStorePlanMatchesFullImagePlan (task 7z4): the lazy plan over the
// applied store and its running totals decides exactly as the former plan
// over a full exported image: the same error or the same journal mutation
// for every command, at the default budgets and at budgets set to the exact
// current counts, and the same observed results for reads.
func TestStorePlanMatchesFullImagePlan(t *testing.T) {
	f := setup(t, "sim")
	f.start()
	root := f.c.Storage.Root
	a := f.create(root, "a")
	f.ok(fsapi.Command{Operation: fsapi.Write, Handle: a.Handle, Data: make([]byte, 100)})
	d := f.mkdir(root, "d")
	f.create(d, "x")
	e := f.mkdir(root, "e")
	f.create(root, "gone")
	f.ok(fsapi.Command{Operation: fsapi.Unlink, Parent: root, Name: "gone"})
	f.ok(fsapi.Command{Operation: fsapi.SymlinkOp, Parent: root, Name: "s", Data: []byte("a")})
	store := f.service.applied.Store
	ctx := t.Context()
	totals, err := store.Totals(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cred := fsapi.Cred{UID: 1000, GID: 1001}
	newID := fsapi.ObjectID{Home: root.Home, Allocation: uid(778)}
	identities := func(_ context.Context, creation bool) (fsapi.UUID, fsapi.ObjectID, error) {
		if creation {
			return uid(777), newID, nil
		}
		return uid(777), fsapi.ObjectID{}, nil
	}
	file := fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}
	mode := uint16(0o600)
	commands := map[string]fsapi.Command{
		"create":            {Operation: fsapi.Create, Parent: root, Name: "n", Mode: 0o644, Flags: file},
		"create exists":     {Operation: fsapi.Create, Parent: root, Name: "a", Mode: 0o644, Flags: file},
		"create tombstone":  {Operation: fsapi.Create, Parent: root, Name: "gone", Mode: 0o644, Flags: file},
		"create in file":    {Operation: fsapi.Create, Parent: a.Attr.Object, Name: "n", Mode: 0o644, Flags: file},
		"mkdir":             {Operation: fsapi.Mkdir, Parent: d, Name: "m", Mode: 0o755},
		"symlink":           {Operation: fsapi.SymlinkOp, Parent: root, Name: "t", Data: []byte("x")},
		"overwrite":         {Operation: fsapi.Write, Object: a.Attr.Object, Handle: 1, Data: make([]byte, 10)},
		"extend":            {Operation: fsapi.Write, Object: a.Attr.Object, Handle: 1, Offset: 100, Data: make([]byte, 1)},
		"truncate down":     {Operation: fsapi.Truncate, Object: a.Attr.Object, Size: 5},
		"truncate up":       {Operation: fsapi.Truncate, Object: a.Attr.Object, Size: 1 << 20},
		"setattr":           {Operation: fsapi.Setattr, Object: a.Attr.Object, Attributes: fsapi.Attributes{Mode: &mode}},
		"link":              {Operation: fsapi.LinkOp, Object: a.Attr.Object, Destination: d, NewName: "a2"},
		"link exists":       {Operation: fsapi.LinkOp, Object: a.Attr.Object, Destination: d, NewName: "x"},
		"unlink":            {Operation: fsapi.Unlink, Parent: root, Name: "a"},
		"unlink tombstone":  {Operation: fsapi.Unlink, Parent: root, Name: "gone"},
		"rmdir nonempty":    {Operation: fsapi.Rmdir, Parent: root, Name: "d"},
		"rmdir empty":       {Operation: fsapi.Rmdir, Parent: root, Name: "e"},
		"rename file":       {Operation: fsapi.RenameOp, Parent: root, Name: "a", Destination: d, NewName: "x"},
		"rename noop":       {Operation: fsapi.RenameOp, Parent: root, Name: "a", Destination: root, NewName: "a"},
		"rename noreplace":  {Operation: fsapi.RenameOp, Parent: root, Name: "a", Destination: root, NewName: "s", NoReplace: true},
		"rename over full":  {Operation: fsapi.RenameOp, Parent: root, Name: "e", Destination: root, NewName: "d"},
		"rename over empty": {Operation: fsapi.RenameOp, Parent: root, Name: "d", Destination: root, NewName: "e"},
		"rename into self":  {Operation: fsapi.RenameOp, Parent: root, Name: "d", Destination: d, NewName: "z"},
		"rename kind":       {Operation: fsapi.RenameOp, Parent: root, Name: "a", Destination: root, NewName: "e"},
	}
	logical := f.service.config.Limits.LogicalBytes
	budgets := map[string]planningConfig{
		"default":    {root: root, logicalBytes: logical},
		"objects":    {root: root, logicalBytes: logical, storageLimits: storage.Limits{Objects: totals.Objects + totals.Retired}},
		"entries":    {root: root, logicalBytes: logical, storageLimits: storage.Limits{Entries: totals.Entries}},
		"operations": {root: root, logicalBytes: logical, storageLimits: storage.Limits{Operations: totals.Receipts}},
		"bytes":      {root: root, logicalBytes: int64(totals.Bytes.Lo)},
	}
	refused := 0
	for budget, config := range budgets {
		config.identities = identities
		for name, c := range commands {
			image, err := store.Export(ctx)
			if err != nil {
				t.Fatal(err)
			}
			full := newPlan(image, fixedClock{}.Now())
			lazy, err := storePlan(ctx, store, fixedClock{}.Now())
			if err != nil {
				t.Fatal(err)
			}
			want, wantErr := prepareMutation(ctx, cred, c, full, config)
			got, gotErr := prepareMutation(ctx, cred, c, lazy, config)
			if fmt.Sprint(gotErr) != fmt.Sprint(wantErr) || !reflect.DeepEqual(got, want) {
				t.Errorf("%s/%s: lazy plan %+v, %v; full plan %+v, %v", budget, name, got.Mutation, gotErr, want.Mutation, wantErr)
			}
			// The budget formula itself against the former sum over every
			// object: plan without budgets, then admit both ways.
			open := config
			open.storageLimits, open.logicalBytes = storage.Limits{Objects: 1 << 20, Entries: 1 << 20, Operations: 1 << 20}, 1<<62
			planned, err := storePlan(ctx, store, fixedClock{}.Now())
			if err != nil {
				t.Fatal(err)
			}
			if _, err = prepareMutation(ctx, cred, c, planned, open); err == nil {
				formerErr := formerAdmitPlan(image, planned, config.storageLimits, config.logicalBytes)
				if newErr := admitPlan(planned, config.storageLimits, config.logicalBytes); newErr != formerErr {
					t.Errorf("%s/%s: running totals admit %v, the former full sum %v", budget, name, newErr, formerErr)
				}
				if errors.Is(formerErr, fsapi.NoSpace) {
					refused++
				}
			}
		}
	}
	if refused < 8 {
		t.Fatalf("only %d budget refusals: the tight budgets do not bite", refused)
	}
	for name, c := range map[string]fsapi.Command{
		"getattr":    {Operation: fsapi.Getattr, Object: a.Attr.Object},
		"readlink":   {Operation: fsapi.Readlink, Object: a.Attr.Object},
		"readdir":    {Operation: fsapi.Readdir, Object: root, Limit: 2},
		"readdir 2":  {Operation: fsapi.Readdir, Object: root, After: "d", DirectoryRevision: 1, Limit: 10},
		"readdir d":  {Operation: fsapi.Readdir, Object: d, Limit: 10},
		"readdir e":  {Operation: fsapi.Readdir, Object: e, Limit: 10},
		"statfs":     {Operation: fsapi.Statfs, Object: root},
		"getattr no": {Operation: fsapi.Getattr, Object: newID},
	} {
		c.Mount = root.Home
		image, err := store.Export(ctx)
		if err != nil {
			t.Fatal(err)
		}
		full := newPlan(image, fixedClock{}.Now())
		lazy, err := storePlan(ctx, store, fixedClock{}.Now())
		if err != nil {
			t.Fatal(err)
		}
		if c.DirectoryRevision != 0 {
			o, _ := full.object(c.Object)
			c.DirectoryRevision = o.Attr.Revision
		}
		want, _, wantErr := observeCommitted(ctx, c, full, countImage(image), store, f.c.Limits, f.c.Storage.Limits)
		got, _, gotErr := observeCommitted(ctx, c, lazy, lazy.totals, store, f.c.Limits, f.c.Storage.Limits)
		if fmt.Sprint(gotErr) != fmt.Sprint(wantErr) || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: lazy %+v %v, full %+v %v", name, got, gotErr, want, wantErr)
		}
	}
}

// TestRestartRecountsCatalogTotals (task 7z4): a restart (with a simulated
// crash of every root) rebuilds the store and recounts the totals; they
// equal the running totals before the restart. A recount that differs from
// the running totals refuses to open with IO.
func TestRestartRecountsCatalogTotals(t *testing.T) {
	f := setup(t, "sim")
	f.start()
	root := f.c.Storage.Root
	a := f.create(root, "a")
	f.ok(fsapi.Command{Operation: fsapi.Write, Handle: a.Handle, Data: make([]byte, 300)})
	f.mkdir(root, "d")
	f.create(root, "gone")
	f.ok(fsapi.Command{Operation: fsapi.Unlink, Parent: root, Name: "gone"})
	before, err := f.service.applied.Store.Totals(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	restart := func() error {
		if f.service != nil {
			if err := f.service.Close(); err != nil {
				t.Fatal(err)
			}
			f.service = nil
		}
		for _, r := range f.roots {
			r.(*vfs.Simulator).Crash()
		}
		f.workspace()
		s, err := New(t.Context(), f.c)
		f.service = s
		return err
	}
	if err = restart(); err != nil {
		t.Fatal(err)
	}
	after, err := f.service.applied.Store.Totals(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if after.Objects != before.Objects || after.Retired != before.Retired || after.Entries != before.Entries || after.Bytes != before.Bytes || after.Receipts == 0 {
		t.Fatalf("restart counted %+v, before %+v", after, before)
	}
	statfs := f.ok(fsapi.Command{Operation: fsapi.Statfs, Object: root}).Capacity
	if used := statfs.Bytes - statfs.BytesFree; used != 300 {
		t.Fatalf("statfs after restart uses %d bytes, want 300", used)
	}
	real := verifyCatalogIndex
	t.Cleanup(func() { verifyCatalogIndex = real })
	verifyCatalogIndex = func(s *storage.Store, ctx context.Context) (storage.Totals, error) {
		t, err := real(s, ctx)
		t.Objects++
		return t, err
	}
	if err = restart(); !errors.Is(err, fsapi.IO) {
		t.Fatalf("a recount that differs from the export opened: %v", err)
	}
}

// formerAdmitPlan is the budget check before task 7z4, verbatim in its
// arithmetic: counts of a plan holding every object and name of the image
// plus the plan's own, and a sum over every object.
func formerAdmitPlan(image storage.Image, p *plan, l storage.Limits, logicalBytes int64) error {
	objects := map[fsapi.ObjectID]storage.Object{}
	for _, o := range image.Objects {
		objects[o.Attr.Object] = o
	}
	for id, o := range p.objects {
		objects[id] = o
	}
	entries := map[nameKey]bool{}
	for _, e := range image.Entries {
		entries[nameKey{e.Parent, e.Name}] = true
	}
	for _, e := range p.edits { // every name the plan wrote, independent of newNames
		entries[nameKey{e.Parent, e.Name}] = true
	}
	maxObjects, maxEntries, maxOperations := l.Objects, l.Entries, l.Operations
	if maxObjects == 0 {
		maxObjects = 4096
	}
	if maxEntries == 0 {
		maxEntries = 16384
	}
	if maxOperations == 0 {
		maxOperations = 16384
	}
	if len(objects)+len(image.Retired) > maxObjects || len(entries) > maxEntries || len(image.Receipts) >= maxOperations {
		return fsapi.NoSpace
	}
	var size int64
	for _, o := range objects {
		if o.Attr.Size > math.MaxInt64-size || o.Attr.Size > logicalBytes-size {
			return fsapi.NoSpace
		}
		size += o.Attr.Size
	}
	return nil
}

// TestPlanEmptyCountsOwnRemovals (task 7z4): emptiness combines the plan's
// own name changes with the source order, for both sources.
func TestPlanEmptyCountsOwnRemovals(t *testing.T) {
	f := setup(t, "sim")
	f.start()
	root := f.c.Storage.Root
	one := f.mkdir(root, "one")
	f.create(one, "x")
	two := f.mkdir(root, "two")
	f.create(two, "x")
	f.create(two, "y")
	empty := f.mkdir(root, "empty")
	store := f.service.applied.Store
	image, err := store.Export(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	lazy, err := storePlan(t.Context(), store, fixedClock{}.Now())
	if err != nil {
		t.Fatal(err)
	}
	for source, p := range map[string]*plan{"image": newPlan(image, fixedClock{}.Now()), "store": lazy} {
		check := func(dir fsapi.ObjectID, want bool) {
			t.Helper()
			if got, err := p.empty(dir); err != nil || got != want {
				t.Fatalf("%s: empty = %v, %v; want %v", source, got, err, want)
			}
		}
		check(empty, true)
		check(one, false)
		if err := p.alterName(one, "x", nil); err != nil {
			t.Fatal(err)
		}
		check(one, true)
		if err := p.alterName(two, "x", nil); err != nil {
			t.Fatal(err)
		}
		check(two, false)
		if err := p.alterName(two, "y", nil); err != nil {
			t.Fatal(err)
		}
		check(two, true)
		target := root
		if err := p.alterName(empty, "new", &target); err != nil {
			t.Fatal(err)
		}
		check(empty, false)
	}
}

// TestStatfsCountsRetiredObjects (task 7z4, review round 1): a reclaimed
// object stays counted against the object budget as a retired allocation;
// STATFS reports it as used, before and after a restart.
func TestStatfsCountsRetiredObjects(t *testing.T) {
	f := setup(t, "sim")
	proof := &syntheticRetirement{allow: true, retention: f.c.Selection.Through}
	f.c.Reclamation = proof
	f.c.Storage.Limits.Objects = 10
	f.start()
	root := f.c.Storage.Root
	free := func() uint64 {
		t.Helper()
		return f.ok(fsapi.Command{Operation: fsapi.Statfs, Object: root}).Capacity.ObjectsFree
	}
	if got := free(); got != 9 {
		t.Fatalf("fresh volume: %d objects free, want 9", got)
	}
	a := f.create(root, "a")
	f.ok(fsapi.Command{Operation: fsapi.Unlink, Parent: root, Name: "a"})
	f.ok(fsapi.Command{Operation: fsapi.Release, Handle: a.Handle})
	f.ok(fsapi.Command{Operation: fsapi.Forget, Object: a.Attr.Object, Count: 1})
	totals, err := f.service.applied.Store.Totals(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if totals.Retired != 1 || totals.Objects != 1 || proof.calls == 0 {
		t.Fatalf("object not retired: %+v, %d reclaim calls", totals, proof.calls)
	}
	if got := free(); got != 8 {
		t.Fatalf("one live and one retired object: %d objects free, want 8", got)
	}
	crashRestart(f)
	if got := free(); got != 8 {
		t.Fatalf("after restart: %d objects free, want 8", got)
	}
}
