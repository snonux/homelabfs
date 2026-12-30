package normalnode

import (
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// resyncWorld is a catchUpWorld whose A published a real checkpoint and has a later one at
// hand. A and C have all the frames of both. B has a session with A only, so it gets no frame
// of C but from a checkpoint.
type resyncWorld struct {
	*catchUpWorld
	store []map[string]string // the closure store with each checkpoint
	d     []record.Hash
	m     []record.ClosureCheckpoint
}

func newResyncWorld(t *testing.T, seed uint64) *resyncWorld {
	t.Helper()
	return newResyncWorldWith(t, seed, nil)
}

func newResyncWorldWith(t *testing.T, seed uint64, edit func(m int, rc *RoleConfig)) *resyncWorld {
	t.Helper()
	from := newCoveredWorld(t, seed)
	w := &resyncWorld{}
	keep := func() {
		at, ok, err := closurestore.ReadCurrentManifest(t.Context(), from.disk, from.authority.Cluster, from.authority.Closure)
		if err != nil || !ok {
			t.Fatal(ok, err)
		}
		files := diskFiles(t, from.disk)
		maps.DeleteFunc(files, func(name, _ string) bool { return !strings.HasPrefix(name, closurestore.Root) })
		w.store, w.d, w.m = append(w.store, files), append(w.d, at.Digest), append(w.m, at.Manifest)
	}
	keep()
	from.again()
	from.fed(3)
	from.mustPass(from.p)
	stopProducer(t, from.p)
	keep()
	if w.d[0] == w.d[1] {
		t.Fatal("no second checkpoint")
	}
	o := CatchUpOptions{Interval: time.Millisecond, Space: roomy}
	w.catchUpWorld = newCatchUpWorldWith(t, seed, o, catchUpLimits, func(c *catchUpWorld) {
		if c.w.authority.Closure != from.authority.Closure {
			t.Fatal("another authority")
		}
		for m, n := range c.w.nodes {
			n.r.roles.cfg.Resync = true
			if edit != nil {
				edit(m, &n.r.roles.cfg)
			}
		}
		cl, err := from.nodes[roleA].r.roles.closureFor(from.nodes[roleA].r.hash)
		if err != nil {
			t.Fatal(err)
		}
		all, err := from.copies.copies(t.Context(), from.authority)
		if err != nil {
			t.Fatal(err)
		}
		sources := []CheckpointSource{cl.source.source.(CheckpointSource), all[0].Source, all[1].Source}
		for m, src := range sources { // A, B, C
			j := c.own(m)
			for _, frame := range framesFrom(t, src) {
				if _, err := j.Append(t.Context(), frame); err != nil {
					t.Fatal(err)
				}
			}
		}
	})
	for _, svc := range w.svc {
		svc.follow.pause = time.Millisecond
	}
	w.publish(0)
	w.tick()
	return w
}

// publish makes checkpoint i the current one of A's store.
func (w *resyncWorld) publish(i int) {
	w.w.t.Helper()
	putFiles(w.w.t, w.disks[roleA].Simulator, w.store[i])
}

// putFiles writes files over what disk has.
func putFiles(t *testing.T, disk *vfs.Simulator, files map[string]string) {
	t.Helper()
	for name, data := range files {
		parts := strings.Split(name, "/")
		for i := 1; i < len(parts); i++ {
			dir := strings.Join(parts[:i], "/")
			if err := disk.Mkdir(t.Context(), dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
				t.Fatal(err)
			}
		}
		if strings.HasSuffix(name, "/") {
			continue
		}
		f, err := disk.Open(t.Context(), name, os.O_WRONLY|os.O_CREATE, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Truncate(t.Context(), 0); err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteAt(t.Context(), []byte(data), 0); err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(f.Sync(t.Context()), f.Close()); err != nil {
			t.Fatal(err)
		}
		for i := range len(parts) {
			dir := strings.Join(parts[:i], "/")
			if dir == "" {
				dir = "."
			}
			if err := disk.SyncDir(t.Context(), dir); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func (w *resyncWorld) request() (ResyncRequested, error) {
	return w.svc[roleA].RequestResync(w.w.t.Context(), w.w.authority.Volumes[0].Volume, w.w.nodes[roleB].launch.Node)
}

func (w *resyncWorld) asked() ResyncRequested {
	w.w.t.Helper()
	got, err := w.request()
	if err != nil {
		w.w.t.Fatal(err)
	}
	return got
}

// chain are the policies in A's own journal.
func (w *resyncWorld) chain() (out []record.ReplicaPolicy) {
	w.w.t.Helper()
	w.eachOwn(roleA, func(_ []byte, r record.NormalRecord) {
		if p, ok := r.Payload.(record.ReplicaPolicy); ok {
			out = append(out, p)
		}
	})
	return out
}

func (w *resyncWorld) eachOwn(m int, do func([]byte, record.NormalRecord)) {
	w.w.t.Helper()
	for _, raw := range framesFrom(w.w.t, w.own(m)) {
		r, err := record.DecodeNormal(raw)
		if err != nil {
			w.w.t.Fatal(err)
		}
		do(raw, r)
	}
}

// cut is what checkpoint i covers of C's stream.
func (w *resyncWorld) cut(i int) record.SourceCut {
	w.w.t.Helper()
	for _, sc := range w.m[i].Sources {
		if sc.Stream == w.own(roleC).Stream() {
			return sc
		}
	}
	w.w.t.Fatal("the checkpoint does not cover C")
	return record.SourceCut{}
}

// ofC is B's copy of C's stream.
func (w *resyncWorld) ofC() receiver.Status {
	r := w.svc[roleB].current()
	if r == nil {
		return receiver.Status{}
	}
	return r.receiver.Status(w.own(roleC).Stream())
}

func (w *resyncWorld) installed(i int) bool {
	d, ok := installedAtB(w)
	return ok && d == w.d[i]
}

// installedAtB reads the root pointer on B's disk. A stage may be retired between the two.
func installedAtB(w *resyncWorld) (record.Hash, bool) {
	w.w.t.Helper()
	d, _, ok, err := receiver.InstalledManifest(w.w.t.Context(), w.disks[roleB], w.w.authority)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		w.w.t.Fatal(err)
	}
	return d, ok && err == nil
}

func framesFrom(t *testing.T, src CheckpointSource) (out [][]byte) {
	t.Helper()
	cur, err := src.Cursor(t.Context(), nil)
	for err == nil {
		var frame []byte
		if frame, _, err = cur.Next(t.Context()); err == nil {
			out = append(out, frame)
		}
	}
	if !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	return out
}

// retired says that node m's last run took the old stages away. A run that goes on writes that.
func (w *resyncWorld) retired(m int) bool {
	r := w.svc[m].current()
	return r != nil && r.resync != nil && r.resync.over() && w.svc[m].follow.retired
}

// until is catchUpWorld.until, and tells what the services reported if it takes too long.
func (w *resyncWorld) until(what string, cond func() bool) {
	w.w.t.Helper()
	for end := time.Now().Add(3 * time.Minute); !cond(); w.tick() {
		if time.Now().After(end) {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.w.t.Fatalf("no end of the wait for %s; policies %d; B's copy of C %+v; reports %q", what, len(w.chain()), w.ofC(), w.reports)
		}
	}
}

// stops lets every change of node m's disk fail from the first one on whose name match takes,
// as a power cut there does. The channel closes then.
func (w *resyncWorld) stops(m int, match func(op string) bool) <-chan struct{} {
	hit := make(chan struct{})
	var mu sync.Mutex
	over := false
	step := func(op string) error {
		mu.Lock()
		defer mu.Unlock()
		if !over && !match(op) {
			return nil
		}
		if !over {
			over = true
			close(hit)
		}
		return errInjected
	}
	w.disks[m].step.Store(&step)
	return hit
}

func (w *resyncWorld) untilHit(what string, hit <-chan struct{}) {
	w.w.t.Helper()
	w.until(what, func() bool {
		select {
		case <-hit:
			return true
		default:
			return false
		}
	})
}

// restart crashes node m's disk and starts its service again over it.
func (w *resyncWorld) restart(m int) {
	w.w.t.Helper()
	_ = w.svc[m].Close()
	w.disks[m].step.Store(nil)
	w.disks[m].Crash()
	w.w.nodes[m].r.roles.cfg.Journals = NewSharedJournals(w.disks[m], catchUpLimits)
	w.startService(m)
	w.svc[m].follow.pause = time.Millisecond
	w.w.install()
	w.open(roleA, roleB)
	w.open(roleC, roleA)
}

// opened is the world with its sessions, and a first round everywhere.
func (w *resyncWorld) opened() *resyncWorld {
	w.w.t.Helper()
	w.open(roleA, roleB)
	w.open(roleC, roleA)
	w.tick()
	return w
}

// append writes p to A's journal as it is.
func (w *resyncWorld) append(p record.ReplicaPolicy) record.NormalRef {
	w.w.t.Helper()
	own := w.own(roleA)
	var ref record.NormalRef
	err := own.Exclusive(w.w.t.Context(), func() error {
		raw, err := encodePolicyFrame(own, w.w.nodes[roleA].launch, p)
		if err == nil {
			ref, err = own.Append(w.w.t.Context(), raw)
		}
		return err
	})
	if err != nil {
		w.w.t.Fatal(err)
	}
	return ref
}

// valid is the first policy of a request for checkpoint i.
func (w *resyncWorld) valid(i int) record.ReplicaPolicy {
	w.w.t.Helper()
	a, b := w.w.authority, w.w.nodes[roleB].launch.Node
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		w.w.t.Fatal(err)
	}
	return record.ReplicaPolicy{Authority: hash, Volume: a.Volumes[0].Volume, Replica: b, Serial: 1, Policy: record.PolicyBaselineRequired, Reason: record.PolicyReasonOperator,
		Checkpoint: &w.d[i], Suffix: policySuffix(w.m[i], b), Approval: resyncApproval(operatorApproval, a, hash, b, w.d[i], 1)}
}

// stageOf reports whether B's disk has anything of the stage of checkpoint i.
func (w *resyncWorld) stageOf(i int) bool {
	w.w.t.Helper()
	v := w.w.authority.Volumes[0]
	gated, d := receiver.GatedDirectory(w.w.authority.Cluster, v.Volume, v.Generation), hex.EncodeToString(w.d[i][:])
	for _, name := range []string{gated + "/" + d, gated + "/root-" + d} {
		if _, err := w.disks[roleB].Stat(w.w.t.Context(), name); err == nil {
			return true
		} else if !errors.Is(err, fs.ErrNotExist) {
			w.w.t.Fatal(err)
		}
	}
	return false
}

// dropStore empties A's closure store.
func (w *resyncWorld) dropStore() {
	w.w.t.Helper()
	disk := w.disks[roleA].Simulator
	files := diskFiles(w.w.t, disk)
	names := slices.Sorted(maps.Keys(files))
	slices.Reverse(names) // what is in a directory before it
	for _, name := range names {
		if !strings.HasPrefix(name, closurestore.Root+"/") {
			continue
		}
		remove := disk.Unlink
		if strings.HasSuffix(name, "/") {
			remove = disk.Rmdir
		}
		if err := remove(w.w.t.Context(), strings.TrimSuffix(name, "/")); err != nil {
			w.w.t.Fatal(err)
		}
	}
}
