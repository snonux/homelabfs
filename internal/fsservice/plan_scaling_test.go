package fsservice

import (
	"fmt"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// TestPlanWorkBoundedByCatalogSize (task 7z4, storage design step S2): the
// planning work of one command (objects and names read, copied or summed by
// the plan and its budget check, counted by planVisits) must not grow with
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
		count := func(name string, c fsapi.Command) fsapi.Result {
			t.Helper()
			before := planVisits.Load()
			r := f.ok(c)
			out[name] = planVisits.Load() - before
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
