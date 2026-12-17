package fsservice

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/workstats"
)

// TestPlanWorkBoundedByCatalogSize (task 7z4, storage design step S2): the
// planning work of one command (objects and names read, copied or summed by
// the plan and its budget check, counted by workstats.Visited) must not grow with
// the number of objects in the volume. Each command is measured on a volume
// with 2 and with 64 other files; the counts must be equal.
func TestPlanWorkBoundedByCatalogSize(t *testing.T) {
	measure := func(others int) map[string]int64 {
		f := setup(t, "sim")
		f.c.Segment.MaximumBytes = 16 << 20
		f.c.Limits.Handles = 1 << 12
		f.c.Limits.Lookups = 1 << 12
		f.c.Apply.MaxFrames = 1 << 20
		f.c.Apply.MaxBytes = 1 << 30
		f.c.Apply.MaxProgressBytes = 1 << 40
		f.start()
		root := f.c.Storage.Root
		for i := range others {
			h := f.create(root, fmt.Sprintf("other%03d", i)).Handle
			f.ok(fsapi.Command{Operation: fsapi.Release, Handle: h})
		}
		target := f.create(root, "target")
		dir := f.ok(fsapi.Command{Operation: fsapi.Mkdir, Parent: root, Name: "dir", Mode: 0o755})
		out := map[string]int64{}
		// Read-only commands are counted end to end: nothing else in them
		// visits the catalog. A mutating command also runs the export after
		// its commit (S3/S4 scope), so its planning step is counted on its
		// own: the lazy plan, prepareMutation and the budget check, as the
		// service runs them; then the command is executed.
		count := func(name string, c fsapi.Command) fsapi.Result {
			t.Helper()
			before := workstats.Read()
			if mutating(c.Operation) {
				resolved := c
				resolved.Mount = root.Home
				if c.Handle != 0 {
					resolved.Object = f.service.handles[c.Handle].object
				}
				p, err := storePlan(t.Context(), f.service.applied.Store, fixedClock{}.Now())
				if err != nil {
					t.Fatal(err)
				}
				config := planningConfig{root: root, storageLimits: f.service.config.Storage.Limits, logicalBytes: f.service.config.Limits.LogicalBytes,
					identities: func(context.Context, bool) (fsapi.UUID, fsapi.ObjectID, error) {
						return uid(777), fsapi.ObjectID{Home: root.Home, Allocation: uid(9000)}, nil
					}}
				if _, err = prepareMutation(t.Context(), fsapi.Cred{UID: 1000, GID: 1001}, resolved, p, config); err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				out[name] = workstats.Read().Sub(before).Visited
				return f.ok(c)
			}
			r := f.ok(c)
			out[name] = workstats.Read().Sub(before).Visited
			return r
		}
		count("getattr", fsapi.Command{Operation: fsapi.Getattr, Object: target.Attr.Object})
		count("lookup", fsapi.Command{Operation: fsapi.Lookup, Parent: root, Name: "target"})
		count("write", fsapi.Command{Operation: fsapi.Write, Handle: target.Handle, Data: make([]byte, 4096)})
		count("sync", fsapi.Command{Operation: fsapi.Sync, Handle: target.Handle, Durability: fsapi.FileDurability})
		count("read", fsapi.Command{Operation: fsapi.Read, Handle: target.Handle, Size: 16})
		count("readdir", fsapi.Command{Operation: fsapi.Readdir, Object: root, Limit: 2})
		count("statfs", fsapi.Command{Operation: fsapi.Statfs, Object: root})
		count("setattr", fsapi.Command{Operation: fsapi.Setattr, Object: target.Attr.Object, Attributes: fsapi.Attributes{Mode: ptr(uint16(0o640))}})
		count("truncate", fsapi.Command{Operation: fsapi.Truncate, Object: target.Attr.Object, Handle: target.Handle, Size: 100})
		count("link", fsapi.Command{Operation: fsapi.LinkOp, Object: target.Attr.Object, Destination: dir.Attr.Object, NewName: "alias"})
		count("rename", fsapi.Command{Operation: fsapi.RenameOp, Parent: dir.Attr.Object, Name: "alias", Destination: root, NewName: "alias2"})
		count("unlink", fsapi.Command{Operation: fsapi.Unlink, Parent: root, Name: "alias2"})
		count("create", fsapi.Command{Operation: fsapi.Create, Parent: dir.Attr.Object, Name: "new", Mode: 0o644, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}})
		count("mkdir", fsapi.Command{Operation: fsapi.Mkdir, Parent: root, Name: "sub", Mode: 0o755})
		count("rmdir", fsapi.Command{Operation: fsapi.Rmdir, Parent: root, Name: "sub"})
		return out
	}
	small, large := measure(2), measure(64)
	var over []string
	for name, n := range small {
		// A dead counter must not pass: every command but STATFS (which reads
		// the totals only) reads at least one object or name.
		if n <= 0 && name != "statfs" {
			over = append(over, fmt.Sprintf("%s counted nothing", name))
		}
		if large[name] > n {
			over = append(over, fmt.Sprintf("%s %d -> %d", name, n, large[name]))
		}
	}
	t.Logf("plan visits with 2 other files: %v", small)
	t.Logf("plan visits with 64 other files: %v", large)
	if len(over) > 0 {
		t.Fatalf("plan work per command grows with the number of objects, or is not counted: %s", strings.Join(over, "; "))
	}
}

func ptr[T any](v T) *T { return &v }

func mutating(op fsapi.Operation) bool {
	switch op {
	case fsapi.Create, fsapi.Mkdir, fsapi.SymlinkOp, fsapi.Write, fsapi.Truncate, fsapi.Setattr, fsapi.LinkOp, fsapi.Unlink, fsapi.Rmdir, fsapi.RenameOp:
		return true
	}
	return false
}
