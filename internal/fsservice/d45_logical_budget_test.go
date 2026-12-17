package fsservice

import (
	"encoding/json"
	"os"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// n45 (D45-1): the d45 diagnostic step's ftruncate of its 4 MiB file got
// ENOSPC after T1-T4. These tests rehearse that off-lab at the exact zq3
// Service limits (internal/runtimeprep/testdata/zq3-spec.json), with the
// files T1-T4 leave (tools/lab/retained9p/guest.py, fd_attr on as in the
// d45 fill) present, released, and released after a size-zeroing release.
//
// The accounting under test is admitPlan (mutation.go): the sum of
// Attr.Size over EVERY object in the image, linked or not, must stay
// <= Limits.LogicalBytes. Unlinked objects leave the image only by a
// Reclaim, which needs a ReclamationPolicy; the controlled runtime refuses
// one (Controlled requires Reclamation == nil) and daemoncli never sets it,
// so a release's unlink/rmdir returns no logical bytes.
//
// The fixture dispatches through Service.Dispatch, not Service.Controlled.
// Both reach the same check with the same Limits.LogicalBytes: Dispatch via
// prepareMutation (mutation.go:338), the controlled path via planningConfig
// at controlled.go:270 and :329, which call prepareMutation and admitPlan.

// d45Payload is one file T1-T4 leave, with the exact logical size guest.py
// gives it. Directories have logical size 0 and are listed separately.
type d45Payload struct {
	dir, name string
	size      int64
	data      string // written first; then truncated to size when different
}

// d45Cases lists T1-T4's payloads in CASES order, each under its own leaf.
// Sizes (guest.py): credentials group "group-secret" 12, group-tail
// "full-group-tail" 15, setgid/created 0, sticky/owned 0; sync ordinary 16,
// sync 12, dsync 13 (name + "-receipt"), mapped ftruncate 4096; metadata
// renamed/linked (one object) 16 then ftruncate 8, peer-renamed
// "peer-rename-receipt" 19 (fd_attr), plus the open-unlinked orphan
// "retained" 8 that no release names; namespace 0. Total 4,199 bytes.
//
// The metadata model is simplified: it creates `renamed` directly (guest.py
// creates `original` and renames it), and it creates `peer-renamed`
// directly in one session (guest.py creates `peer-original` and renames it
// through m1). Neither changes an object's count or size, so the image
// matches the record's 21 objects. Release unlinks files and links (guest.py
// PAYLOAD_FILES), then rmdirs the payload directories and the leaf.
var d45Cases = []struct {
	leaf   string
	dirs   []string
	files  []d45Payload
	orphan int64 // metadata's open-unlinked file, already unlinked in the case
	links  []string
}{
	{leaf: "zq3-credentials", dirs: []string{"setgid", "sticky"}, files: []d45Payload{
		{"setgid", "created", 0, ""}, {"", "group", 12, "group-secret"},
		{"", "group-tail", 15, "full-group-tail"}, {"sticky", "owned", 0, ""}}},
	{leaf: "zq3-sync", files: []d45Payload{
		{"", "ordinary", 16, "ordinary-receipt"}, {"", "sync", 12, "sync-receipt"},
		{"", "dsync", 13, "dsync-receipt"}, {"", "mapped", 4096, "mmap-receipt-0001"}}},
	{leaf: "zq3-metadata", files: []d45Payload{
		{"", "renamed", 8, "metadata-receipt"}, {"", "peer-renamed", 19, "peer-rename-receipt"}},
		orphan: 8, links: []string{"linked"}},
	{leaf: "zq3-namespace", files: []d45Payload{{"", "namespace", 0, ""}}},
}

const d45PayloadBytes = 12 + 15 + 16 + 12 + 13 + 4096 + 8 + 19 + 8

// zq3ServiceLimits reads the Service limits of the committed zq3 spec; the
// runtime pins LogicalBytes to exactly 4 MiB (runtime_config.go, controlled.go).
func zq3ServiceLimits(t *testing.T) Limits {
	t.Helper()
	raw, err := os.ReadFile("../runtimeprep/testdata/zq3-spec.json")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct{ Service Limits }
	if err = json.Unmarshal(raw, &spec); err != nil {
		t.Fatal(err)
	}
	if spec.Service.LogicalBytes != 4<<20 {
		t.Fatalf("zq3 spec LogicalBytes %d, want 4194304", spec.Service.LogicalBytes)
	}
	return spec.Service
}

func d45Fixture(t *testing.T) *fixture {
	f := unixFixture(t)
	f.c.Limits = zq3ServiceLimits(t)
	f.start()
	return f
}

// usedBytes is what Statfs reports as admitted logical bytes in use.
func (f *fixture) usedBytes() int64 {
	c := f.ok(fsapi.Command{Operation: fsapi.Statfs}).Capacity
	return int64(c.Bytes - c.BytesFree)
}

func (f *fixture) mkdir(parent fsapi.ObjectID, name string) fsapi.ObjectID {
	return f.ok(fsapi.Command{Operation: fsapi.Mkdir, Parent: parent, Name: name, Mode: 0o777, Umask: 0o022}).Attr.Object
}

func (f *fixture) release(h fsapi.OpenHandle) {
	f.ok(fsapi.Command{Operation: fsapi.Release, Handle: h})
}

// runT1T4 leaves T1-T4's payloads as guest.py does. With release, it then
// unlinks and rmdirs exactly guest.py's payload entries and the leaf, as
// the controller's per-case release does; zeroSizes first truncates each
// payload file to 0 (a hypothetical release variant).
func runT1T4(f *fixture, release, zeroSizes bool) {
	root := f.c.Storage.Root
	for _, c := range d45Cases {
		leaf := f.mkdir(root, c.leaf)
		dirs := map[string]fsapi.ObjectID{"": leaf}
		for _, d := range c.dirs {
			dirs[d] = f.mkdir(leaf, d)
		}
		for _, p := range c.files {
			h := f.create(dirs[p.dir], p.name)
			if p.data != "" {
				f.ok(fsapi.Command{Operation: fsapi.Write, Handle: h.Handle, Data: []byte(p.data)})
			}
			if int64(len(p.data)) != p.size {
				f.ok(fsapi.Command{Operation: fsapi.Truncate, Handle: h.Handle, Size: p.size})
			}
			f.release(h.Handle)
		}
		for _, l := range c.links {
			id := f.ok(fsapi.Command{Operation: fsapi.Lookup, Parent: leaf, Name: c.files[0].name}).Attr.Object
			f.ok(fsapi.Command{Operation: fsapi.LinkOp, Object: id, Destination: leaf, NewName: l})
		}
		if c.orphan > 0 { // metadata: create, unlink while open, write, close
			h := f.create(leaf, "unlinked")
			f.ok(fsapi.Command{Operation: fsapi.Unlink, Parent: leaf, Name: "unlinked"})
			f.ok(fsapi.Command{Operation: fsapi.Write, Handle: h.Handle, Data: []byte("retained")})
			f.release(h.Handle)
		}
		if !release {
			continue
		}
		for _, p := range c.files {
			if zeroSizes {
				id := f.ok(fsapi.Command{Operation: fsapi.Lookup, Parent: dirs[p.dir], Name: p.name}).Attr.Object
				h := f.ok(fsapi.Command{Operation: fsapi.Open, Object: id, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite}})
				f.ok(fsapi.Command{Operation: fsapi.Truncate, Handle: h.Handle, Size: 0})
				f.release(h.Handle)
			}
			f.ok(fsapi.Command{Operation: fsapi.Unlink, Parent: dirs[p.dir], Name: p.name})
		}
		for _, l := range c.links {
			f.ok(fsapi.Command{Operation: fsapi.Unlink, Parent: leaf, Name: l})
		}
		for _, d := range c.dirs {
			f.ok(fsapi.Command{Operation: fsapi.Rmdir, Parent: leaf, Name: d})
		}
		f.ok(fsapi.Command{Operation: fsapi.Rmdir, Parent: root, Name: c.leaf})
	}
}

// diagnose is mapped_dirty_small's first effect: exclusive create of
// `dirty` in its own leaf, then ftruncate to PAYLOAD (4 MiB).
func diagnose(f *fixture, size int64) fsapi.Errno {
	leaf := f.mkdir(f.c.Storage.Root, "diagnostic-mapped-dirty-16")
	h := f.create(leaf, "dirty")
	return f.request(fsapi.Command{Operation: fsapi.Truncate, Handle: h.Handle, Size: size}).Code
}

func TestD45DiagnosticTruncateOnEmptyVolume(t *testing.T) {
	f := d45Fixture(t)
	if used := f.usedBytes(); used != 0 {
		t.Fatalf("fresh volume uses %d logical bytes", used)
	}
	if code := diagnose(f, 4<<20); code != fsapi.OK {
		t.Fatalf("(a) empty volume: 4 MiB ftruncate got %v, want OK", code)
	}
	if used := f.usedBytes(); used != 4<<20 {
		t.Fatalf("after the 4 MiB file: %d logical bytes used", used)
	}
}

// Negative boundaries: the budget is exact, one byte over refuses.
func TestD45DiagnosticTruncateBudgetIsExact(t *testing.T) {
	f := d45Fixture(t)
	if code := diagnose(f, 4<<20+1); code != fsapi.NoSpace {
		t.Fatalf("4 MiB + 1 on an empty volume got %v, want NoSpace", code)
	}
	g := d45Fixture(t)
	h := g.create(g.c.Storage.Root, "one-byte")
	g.ok(fsapi.Command{Operation: fsapi.Write, Handle: h.Handle, Data: []byte("x")})
	if code := diagnose(g, 4<<20); code != fsapi.NoSpace {
		t.Fatalf("4 MiB beside one byte got %v, want NoSpace", code)
	}
}

func TestD45DiagnosticTruncateAfterRetainedT1T4(t *testing.T) {
	f := d45Fixture(t)
	runT1T4(f, false, false)
	if used := f.usedBytes(); used != d45PayloadBytes {
		t.Fatalf("T1-T4 retained use %d logical bytes, want %d", used, d45PayloadBytes)
	}
	if code := diagnose(f, 4<<20); code != fsapi.NoSpace {
		t.Fatalf("(b) T1-T4 retained: 4 MiB ftruncate got %v, want NoSpace", code)
	}
}

// The lab order: each case is released before the next and before diagnose.
// Release unlinks every payload name, but the objects stay in the image as
// orphans (no ReclamationPolicy in the controlled runtime), so their sizes
// still count and the ftruncate still fails. Reap is a no-op without policy.
func TestD45DiagnosticTruncateAfterReleasedT1T4(t *testing.T) {
	f := d45Fixture(t)
	runT1T4(f, true, false)
	f.ok(fsapi.Command{Operation: fsapi.Reap})
	if used := f.usedBytes(); used != d45PayloadBytes {
		t.Fatalf("T1-T4 released still use %d logical bytes, want %d", used, d45PayloadBytes)
	}
	if code := diagnose(f, 4<<20); code != fsapi.NoSpace {
		t.Fatalf("(c) T1-T4 released: 4 MiB ftruncate got %v, want NoSpace (bytes do not come back)", code)
	}
}

// Even a release that zeroes each payload file before unlinking it leaves
// metadata's open-unlinked orphan ("retained", 8 bytes): no release names
// it, so nothing can zero it, and one byte is enough to refuse 4 MiB.
func TestD45DiagnosticTruncateAfterZeroingRelease(t *testing.T) {
	f := d45Fixture(t)
	runT1T4(f, true, true)
	if used := f.usedBytes(); used != 8 {
		t.Fatalf("zeroing release leaves %d logical bytes, want 8 (the orphan)", used)
	}
	if code := diagnose(f, 4<<20); code != fsapi.NoSpace {
		t.Fatalf("zeroing release: 4 MiB ftruncate got %v, want NoSpace", code)
	}
}

// d45Object is one object of the exported image, as admitPlan sees it.
type d45Object struct {
	kind   fsapi.Kind
	nlink  uint64
	size   int64
	pinned bool // holds an active pin
}

func (f *fixture) imageObjects() (root d45Object, others []d45Object) {
	f.t.Helper()
	image, err := f.service.applied.Store.Export(f.t.Context())
	if err != nil {
		f.t.Fatal(err)
	}
	active := map[fsapi.ObjectID]bool{}
	for _, p := range image.Pins {
		if p.Active {
			active[p.Object] = true
		}
	}
	for _, o := range image.Objects {
		v := d45Object{o.Attr.Kind, o.Attr.Nlink, o.Attr.Size, active[o.Attr.Object]}
		if o.Attr.Object == f.c.Storage.Root {
			root = v
		} else {
			others = append(others, v)
		}
	}
	return root, others
}

// Orchestrator follow-up (a): after T1-T4's release, which objects are
// still in the image and which carry size? (b) A fresh zq3 volume is only
// the root (daemoncli initializeSource appends one VolumeInit), so every
// other object after T1-T4 is the harness's.
func TestD45ReleasedT1T4ObjectsKeepTheirSizes(t *testing.T) {
	f := d45Fixture(t)
	root, others := f.imageObjects()
	if root.kind != fsapi.Directory || root.size != 0 || len(others) != 0 {
		t.Fatalf("(b) fresh volume: root %+v, %d other objects", root, len(others))
	}
	runT1T4(f, true, false)
	root, others = f.imageObjects()
	if root.size != 0 || root.nlink != 2 {
		t.Fatalf("root after release: %+v", root)
	}
	if r := f.ok(fsapi.Command{Operation: fsapi.Readdir, Object: f.c.Storage.Root, Limit: 32}); len(r.Entries) != 0 {
		t.Fatalf("released names remain: %+v", r.Entries)
	}
	var dirs, zero int
	var sized []int64
	var total int64
	for _, o := range others {
		switch {
		case o.kind == fsapi.Symlink:
			t.Fatalf("T1-T4 create no symlink, found %+v", o)
		case o.nlink != 0:
			t.Fatalf("released object still linked: %+v", o)
		case o.kind == fsapi.Directory:
			if o.size != 0 {
				t.Fatalf("unlinked directory with size: %+v", o)
			}
			dirs++
		case o.size == 0:
			zero++
		default:
			sized = append(sized, o.size)
		}
		total += o.size
	}
	slices.Sort(sized)
	// 4 case leaves + setgid + sticky; created, owned, namespace are empty.
	want := []int64{8, 8, 12, 12, 13, 15, 16, 19, 4096}
	if dirs != 6 || zero != 3 || !slices.Equal(sized, want) || total != d45PayloadBytes {
		t.Fatalf("(a) released image: %d dirs, %d empty files, sized %v (total %d), want 6, 3, %v (%d)", dirs, zero, sized, total, want, d45PayloadBytes)
	}
	t.Logf("(a) after release: %d unlinked objects remain, %d of them sized, %d bytes charged", len(others), len(sized), total)
}

// forgetUnlinked drops every kernel lookup reference the run left on the
// unlinked objects (the guest's evict sends FORGET), so no object keeps a
// local obligation. Forget past zero is refused; the loop stops there.
func forgetUnlinked(f *fixture) {
	f.t.Helper()
	image, err := f.service.applied.Store.Export(f.t.Context())
	if err != nil {
		f.t.Fatal(err)
	}
	for _, o := range image.Objects {
		if o.Attr.Object == f.c.Storage.Root || o.Attr.Nlink != 0 {
			continue
		}
		for range 8 {
			if f.request(fsapi.Command{Operation: fsapi.Forget, Object: o.Attr.Object, Count: 1}).Code != fsapi.OK {
				break
			}
		}
	}
}

// pinnedCount counts the image objects that hold an active pin.
func pinnedCount(root d45Object, others []d45Object) (n int) {
	for _, o := range append([]d45Object{root}, others...) {
		if o.pinned {
			n++
		}
	}
	return n
}

// The d45 record (commit 2811e036, docs/lab/results/20261217-d45-recall-
// timing/README.md) at the newest retained cut before the refusal: 21
// catalog objects; the only linked names are the step's leaf and its size-0
// `dirty`; nine unlinked objects with NO ACTIVE PIN keep 8, 8, 19, 12, 13,
// 15, 4096, 16 and 12 bytes (4,199). This rebuilds exactly that image and
// shows admitPlan refuses the 4 MiB truncate because of them.
func TestD45RecordImageUnpinnedOrphansStillCount(t *testing.T) {
	f := d45Fixture(t)
	runT1T4(f, true, false)
	// One lookup pin per released object, so "unpinned" below is not vacuous.
	if n := pinnedCount(f.imageObjects()); n != 18 {
		t.Fatalf("active pins before forget: %d, want 18", n)
	}
	forgetUnlinked(f)
	if n := pinnedCount(f.imageObjects()); n != 0 {
		t.Fatalf("active pins left after release and forget: %d", n)
	}
	leaf := f.mkdir(f.c.Storage.Root, "diagnostic-mapped-dirty-16")
	h := f.create(leaf, "dirty")
	code := f.request(fsapi.Command{Operation: fsapi.Truncate, Handle: h.Handle, Size: 4 << 20}).Code
	_, others := f.imageObjects()
	var linked, unpinnedSized []int64
	for _, o := range others {
		if o.nlink != 0 {
			linked = append(linked, o.size)
		} else if o.size != 0 && !o.pinned {
			unpinnedSized = append(unpinnedSized, o.size)
		}
	}
	slices.Sort(unpinnedSized)
	if len(others)+1 != 21 || !slices.Equal(linked, []int64{0, 0}) ||
		!slices.Equal(unpinnedSized, []int64{8, 8, 12, 12, 13, 15, 16, 19, 4096}) {
		t.Fatalf("image: %d objects, linked sizes %v, unpinned sized orphans %v", len(others)+1, linked, unpinnedSized)
	}
	if code != fsapi.NoSpace {
		t.Fatalf("4 MiB truncate beside 4,199 bytes of unpinned orphans got %v, want NoSpace", code)
	}
	t.Logf("record image reproduced: 21 objects, 2 linked (leaf, dirty), unpinned orphans %v, truncate %v", unpinnedSized, code)
}
