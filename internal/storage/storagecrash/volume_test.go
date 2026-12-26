package storagecrash

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/apply"
	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The disposable volume of one case: a source (the journal), a reservation
// root and one workspace per start, all under base on the os backend.

type fixedClock struct{}

func (fixedClock) Now() fsapi.Timestamp { return fsapi.Timestamp{Seconds: 123, Nanoseconds: 456} }

func uid(n uint64) fsapi.UUID {
	var id fsapi.UUID
	id[0] = byte(n >> 8)
	id[15] = byte(n)
	id[6] = 0x40
	id[8] = 0x80
	return id
}

// intervalBytes makes the layer cut every few commands, so the committer's
// points are reached many times by a short workload.
const intervalBytes = 2048

var profile = fsservice.ValidationProfile{Disposable: true, Name: "storage crash harness (disposable)"}

// volume is what parent and child share: the base directory and the
// selection of the VOLUME_INIT frame.
type volume struct {
	Base      string
	Selection apply.Selection
	// Reuse: every start reuses the latest workspace (S5, reuse_test.go).
	Reuse bool
	// Trim: storage.Config.Trim on as well, with small segments so the
	// floor rises within a short workload (S6, trim_test.go).
	Trim bool
	// LogicalBytes, when set, raises the service's logical byte limit
	// (long workloads of TestTrimBoundsJournalAndRestart).
	LogicalBytes int64
	// Interval, when set, replaces intervalBytes (a tail case's entry: a
	// floor that lags the kill by many commands; S6b commit 7b).
	Interval int64
	// Operations, when set, raises the store's applied-operation limit
	// (the receipts; S6b's TestRestartBoundedByHistory at N = 64,000).
	Operations int
	// Handles, when set, raises the service's handle limit; it also
	// widens the operation-ID budget (newUUID), which a long trimmed run
	// fills: some IDs are not dropped with the window (finding of S6b
	// commit 8, a gap of S6, not of the redo).
	Handles int
}

// node is one process's view of the volume: its roots and its config.
type node struct {
	t       testing.TB
	v       volume
	c       fsservice.Config
	roots   []*vfs.OS
	service *fsservice.Service
	// prepare runs on a start's fresh workspace directory after its roots
	// exist and before fsservice.New (the progress leftovers, task g65).
	prepare func(ws string) error
	// noFresh gives a Reuse start no workspace to rebuild in.
	noFresh bool
	// reuseOff makes startOnWith start with Reuse off.
	reuseOff bool
	// onFresh, when set, runs when a Reuse start asks for that workspace.
	onFresh func()
	// settle, when set, runs on the client before each command (lockstep).
	settle func() error
	// step, when set, counts the commits (quiet).
	step *lockstep
	// room, when set, stands in for roomIn (blame).
	room func(dir string) error
}

func baseConfig() fsservice.Config {
	vol := uid(1)
	root := fsapi.ObjectID{Home: vol, Allocation: uid(4)}
	c := fsservice.Config{
		Stream:  segment.Stream{Volume: vol, Generation: uid(2), Configuration: uid(3), Epoch: 1, Kind: 1},
		Storage: storage.Config{Volume: vol, Root: root, OwnerUID: uint32(os.Getuid()), IntervalBytes: intervalBytes},
		Clock:   fixedClock{}, Segment: segment.Options{MaximumBytes: 64 << 10},
	}
	p := profile
	c.Validation = &p
	c.Authority = record.Authority{Volume: vol, Generation: uid(2), Configuration: uid(3), Epoch: 1, Owner: uid(6), Partner: uid(8), Members: []fsapi.UUID{uid(6), uid(8), uid(9)}, CoordinatorTerm: 1, OwnerIncarnation: uid(7), PartnerIncarnation: uid(10)}
	return c
}

// mkroot makes a private directory under base and opens it.
func (n *node) mkroot(name string) *vfs.OS {
	n.t.Helper()
	dir := filepath.Join(n.v.Base, name)
	if err := os.Mkdir(dir, 0o700); err != nil {
		n.t.Fatal(err)
	}
	return n.open(dir)
}

func (n *node) open(dir string) *vfs.OS {
	n.t.Helper()
	root, err := vfs.NewOS(context.Background(), dir)
	if err != nil {
		n.t.Fatal(err)
	}
	n.roots = append(n.roots, root)
	return root
}

func (n *node) close() {
	if n.service != nil {
		_ = n.service.Close()
		n.service = nil
	}
	for _, r := range n.roots {
		_ = r.Close()
	}
	n.roots = nil
}

// format makes a new volume under base: source and reservation roots and
// the VOLUME_INIT frame (the fsservice fixture's setupIn, on the os backend).
func format(t testing.TB, base string) volume {
	t.Helper()
	n := &node{t: t, v: volume{Base: base}, c: baseConfig()}
	defer n.close()
	source := n.mkroot("source")
	n.mkroot("reservations")
	ctx := context.Background()
	dir := "."
	for _, part := range strings.Split(n.c.Stream.Directory(), "/") {
		next := path.Join(dir, part)
		if err := source.Mkdir(ctx, next, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := source.SyncDir(ctx, dir); err != nil {
			t.Fatal(err)
		}
		dir = next
	}
	vol, root := n.c.Storage.Volume, n.c.Storage.Root
	h := record.Header{Volume: vol, Generation: uid(2), Configuration: uid(3), Epoch: 1, Operation: uid(90), Incarnation: uid(7)}
	w, err := segment.NewWriter(ctx, source, n.c.Stream, segment.Options{MaximumBytes: 5000, Structural: func(uint64) record.Header { return h }, NewSegment: func() fsapi.UUID { return uid(80) }})
	if err != nil {
		t.Fatal(err)
	}
	init := record.VolumeInit{Root: root, Initial: record.Metadata{Revision: 1, Type: 2, UID: 100, GID: 200, Mode: 0o2775, Nlink: 2}, RootParent: record.ParentState{Revision: 1, Parent: root}, RootLedger: record.LedgerEdit{Object: root, ResultingRevision: 1}, Authority: n.c.Authority, Authorization: record.Artifact{Kind: 6, ID: uid(70), Length: 1}}
	h.Operation = uid(91)
	receipt, err := w.Append(ctx, record.Record{Header: h, Payload: init})
	if err != nil {
		t.Fatal(err)
	}
	if err = receipt.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	return volume{Base: base, Selection: apply.Selection{Through: receipt.Reference, Effects: []record.FrameRef{receipt.Reference}, Proof: []byte("storage-crash-harness-proof")}}
}

// attach opens the volume's source and reservations for one process.
func attach(t testing.TB, v volume, fp *failpoint.Registry) *node {
	t.Helper()
	n := &node{t: t, v: v, c: baseConfig()}
	n.c.Source = n.open(filepath.Join(v.Base, "source"))
	n.c.Reservations = n.open(filepath.Join(v.Base, "reservations"))
	n.c.Selection = v.Selection
	n.c.Storage.Failpoints = fp
	if v.Interval != 0 {
		n.c.Storage.IntervalBytes = v.Interval
	}
	if v.LogicalBytes != 0 {
		n.c.Limits.LogicalBytes = v.LogicalBytes
	}
	if v.Handles != 0 {
		n.c.Limits.Handles = v.Handles
	}
	if v.Operations != 0 {
		n.c.Storage.Limits.Operations = v.Operations
	}
	if v.Trim {
		n.c.Storage.Trim = true
		n.c.Segment.MaximumBytes = trimSegmentBytes
	}
	if fp != nil {
		n.c.Apply.Hook = func(ctx context.Context, b apply.Boundary) error {
			return fp.Hit(ctx, failpoint.Name("apply."+string(b)))
		}
	}
	reclaim, err := fsservice.NewLocalReclamation(profile)
	if err != nil {
		t.Fatal(err)
	}
	n.c.Reclamation = reclaim
	return n
}

// workspaceDir is the directory of workspace number k.
func workspaceDir(base string, k uint64) string { return filepath.Join(base, fmt.Sprintf("ws-%d", k)) }

// start serves the volume from a fresh workspace number k (replay from the
// journal), with a new reclamation policy (one per serving generation).
func (n *node) start(k uint64) error {
	n.t.Helper()
	if n.v.Reuse {
		return n.startReuse()
	}
	if err := os.Mkdir(workspaceDir(n.v.Base, k), 0o700); err != nil {
		n.t.Fatal(err)
	}
	ws := fmt.Sprintf("ws-%d/", k)
	n.c.Workspace = fsservice.Workspace{ID: uid(1000 + k), Data: n.mkroot(ws + "data"), Journal: n.mkroot(ws + "journal"), Progress: n.mkroot(ws + "progress")}
	if n.prepare != nil {
		if err := n.prepare(workspaceDir(n.v.Base, k)); err != nil {
			n.t.Fatal(err)
		}
	}
	reclaim, err := fsservice.NewLocalReclamation(profile)
	if err != nil {
		n.t.Fatal(err)
	}
	n.c.Reclamation = reclaim
	s, err := fsservice.New(context.Background(), n.c)
	n.service = s
	return n.blame(err)
}

// stop closes the service cleanly.
func (n *node) stop() error {
	s := n.service
	n.service = nil
	if s == nil {
		return nil
	}
	return s.Close()
}

// try dispatches one command and waits for its reply; a dispatch refusal
// is the result's code. If the temp folder is full, a failure is an error that says so.
func (n *node) try(c fsapi.Command) (fsapi.Result, error) {
	r, err := n.dispatch(c)
	if err != nil {
		return r, n.blame(err)
	}
	if r.Code == fsapi.IO || r.Code == fsapi.NoSpace {
		if full := n.blame(r.Code); full != error(r.Code) {
			return r, fmt.Errorf("operation %d on %q: %w", c.Operation, c.Name, full)
		}
	}
	return r, nil
}

func (n *node) dispatch(c fsapi.Command) (fsapi.Result, error) {
	if n.settle != nil {
		if err := n.settle(); err != nil {
			return fsapi.Result{}, err
		}
	}
	ctx := context.Background()
	c.Mount = n.c.Storage.Volume
	if (c.Handle != 0 || c.DirectoryRevision != 0) && !c.Generation.Valid() {
		c.Generation = n.c.Workspace.ID
	}
	if c.Operation == fsapi.RenameOp && !c.DestinationMount.Valid() {
		c.DestinationMount = c.Mount
	}
	r := fsapi.NewRequest(fsapi.Cred{UID: 1000, GID: 1001, Groups: []uint32{200, 300}})
	if err := n.service.Dispatch(ctx, r, c); err != nil {
		var code fsapi.Errno
		if errors.As(err, &code) {
			return fsapi.Result{Code: code}, nil
		}
		return fsapi.Result{}, err
	}
	return r.Completion().Wait(ctx)
}

// must is try for a command that has to succeed.
func (n *node) must(c fsapi.Command) (fsapi.Result, error) {
	r, err := n.try(c)
	if err == nil && r.Code != fsapi.OK {
		err = fmt.Errorf("operation %d on %q: %v", c.Operation, c.Name, r.Code)
	}
	return r, err
}

// openFile looks a root file up and opens it read-write; the lookup is
// forgotten again.
func (n *node) openFile(name string) (fsapi.OpenHandle, error) {
	root := n.c.Storage.Root
	l, err := n.must(fsapi.Command{Operation: fsapi.Lookup, Parent: root, Name: name})
	if err != nil {
		return 0, err
	}
	o, err := n.must(fsapi.Command{Operation: fsapi.Open, Object: l.Attr.Object, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite}})
	if err != nil {
		return 0, err
	}
	_, err = n.must(fsapi.Command{Operation: fsapi.Forget, Object: l.Attr.Object, Count: 1})
	return o.Handle, err
}

// bornWhole requires the initial atime that the file's CREATE brought: the file
// and its times are one frame.
func (n *node) bornWhole(name string) error {
	l, err := n.must(fsapi.Command{Operation: fsapi.Lookup, Parent: n.c.Storage.Root, Name: name})
	if err != nil {
		return err
	}
	if _, err = n.must(fsapi.Command{Operation: fsapi.Forget, Object: l.Attr.Object, Count: 1}); err == nil && l.Attr.Atime != bornAt {
		err = fmt.Errorf("%s is there without the times of its CREATE: %+v", name, l.Attr.Atime)
	}
	return err
}

// snapshot reads every name of the root and every byte of each file.
func (n *node) snapshot() (map[string][]byte, error) {
	root := n.c.Storage.Root
	var names []string
	var revision uint64
	for after := ""; ; {
		page, err := n.must(fsapi.Command{Operation: fsapi.Readdir, Object: root, Limit: 64, After: after, DirectoryRevision: revision, Generation: n.c.Workspace.ID})
		if err != nil {
			return nil, err
		}
		for _, e := range page.Entries {
			names = append(names, e.Name)
		}
		if len(page.Entries) < 64 {
			break
		}
		after = page.Entries[len(page.Entries)-1].Name
		revision = page.DirectoryRevision
	}
	got := map[string][]byte{}
	for _, name := range names {
		h, err := n.openFile(name)
		if err != nil {
			return nil, err
		}
		if err = n.bornWhole(name); err != nil {
			return nil, err
		}
		data := []byte{}
		for off := int64(0); ; off += 1 << 20 {
			r, err := n.must(fsapi.Command{Operation: fsapi.Read, Handle: h, Offset: off, Size: 1 << 20})
			if err != nil {
				return nil, err
			}
			data = append(data, r.Data...)
			if len(r.Data) < 1<<20 {
				break
			}
		}
		if _, err = n.must(fsapi.Command{Operation: fsapi.Release, Handle: h}); err != nil {
			return nil, err
		}
		got[name] = data
	}
	return got, nil
}

// diff describes how got differs from want ("" when equal).
func diff(got, want map[string][]byte) string {
	var out []string
	for name, w := range want {
		g, ok := got[name]
		switch {
		case !ok:
			out = append(out, name+" lost")
		case !bytes.Equal(g, w):
			out = append(out, fmt.Sprintf("%s: %d bytes, want %d", name, len(g), len(w)))
		}
	}
	for name := range got {
		if _, ok := want[name]; !ok {
			out = append(out, name+" visible but never acknowledged")
		}
	}
	sort.Strings(out)
	return strings.Join(out, "; ")
}
