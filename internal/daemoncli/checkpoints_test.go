package daemoncli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Task 9d5, slice 6b: the checkpoint producer in three real daemons, over real
// journals, copies and disks. The key is all_origin_checkpoints.

func newCheckpointCluster(t *testing.T) *catchUpCluster {
	t.Helper()
	s := newClientCluster(t)
	for m := range s.configs {
		s.configs[m].AllOriginCheckpoints = true
		writeAllOrigin(t, configName(s.configs[m]), s.configs[m])
	}
	return s
}

// everyFourSlots publishes often enough for a test.
func everyFourSlots() serveOptions {
	opts := retentionServeOptions
	opts.checkpoints = func(o *normalnode.ClientCheckpoints) {
		o.Interval, o.Slots = 20*time.Millisecond, 4
		o.Space = func(context.Context) (vfs.Space, error) { return vfs.Space{Total: 1 << 40, Free: 1 << 40}, nil } // not the machine's own disk
	}
	return opts
}

func (s *catchUpCluster) checkpoints(m int) normalnode.CheckpointObservation {
	s.t.Helper()
	o, on := s.serves[m].node.CheckpointObservation()
	if !on {
		s.t.Fatalf("daemon %d runs no producer", m)
	}
	return o
}

// writesUntil creates files, by turns on B and C and named from file next on, until A has
// published k checkpoints without a fault, and returns the next free number.
//
// A number of writes does not say how many checkpoints follow it. A checkpoint is cut at the
// newest slot of the moment it is taken, and the next one is due only so many slots after that
// cut. A producer that comes late, behind a busy machine or behind a first pass that failed
// because a copy was not there yet, cuts its first one near the last write, and then rightly
// publishes no second one for ever (task zl5). So this writes one file at a time and lets the
// producer look at each: every checkpoint needs at most as many slots as make one due.
func (s *catchUpCluster) writesUntil(k uint64, next int) int {
	s.t.Helper()
	const due = 4 // everyFourSlots
	enough := func() bool { o := s.checkpoints(0); return o.Published >= k && o.Err == nil }
	for last := next + int(k)*due; !enough(); next++ {
		if next == last {
			s.t.Fatalf("%d checkpoints not published after %d more files: %+v\n%s", k, int(k)*due, s.checkpoints(0), allGoroutines())
		}
		s.must(1+next%2, createCommand(s.root(1+next%2), fmt.Sprint("file ", next)))
		seen := s.checkpoints(0).Passes + 2 // one pass at least began after the file
		s.await(fmt.Sprintf("a pass of the producer after file %d", next), func() bool {
			return enough() || s.checkpoints(0).Passes >= seen
		})
	}
	return next
}

// stored are the names in daemon m's checkpoint store.
func (s *catchUpCluster) stored(m int) (names []string) {
	for name := range s.journalFiles(m) {
		if strings.HasPrefix(name, "closure-v3/") {
			names = append(names, name)
		}
	}
	return names
}

// latest reads the current checkpoint of the stopped daemon m.
func (s *catchUpCluster) latest(m int) (serial uint64, b baseline.Baseline) {
	s.t.Helper()
	disk := s.disk(m)
	defer func() { _ = disk.Close() }()
	store, err := closurestore.Open(s.t.Context(), disk, s.auth.Cluster, s.auth.Closure)
	if err != nil {
		s.t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	c, ok, err := store.Current()
	if err != nil || !ok {
		s.t.Fatal(ok, err)
	}
	raw, err := store.Get(s.t.Context(), c.Manifest.Baseline)
	if err != nil {
		s.t.Fatal(err)
	}
	if b, err = baseline.Decode(c.Manifest, raw); err != nil {
		s.t.Fatal(err)
	}
	return c.Manifest.Cut.Slot.Serial, b
}

// With the key all_origin_retirement, and the ledger and budget that the daemon gives it,
// A publishes version 2: its memory has room for a pass, each checkpoint writes the new
// claims alone, and a reader finds every slot in the artifacts. The view gives the claims up,
// so more than the 63 mutations that it has room for go through, and the status says so.
func TestCheckpointsWithThePermanentLedger(t *testing.T) {
	s := newCheckpointCluster(t)
	for m := range s.configs {
		s.configs[m].AllOriginRetirement = true
		writeAllOrigin(t, configName(s.configs[m]), s.configs[m])
	}
	s.run(everyFourSlots())
	for round := range uint64(2) {
		for n := range 6 {
			s.must(1+n%2, createCommand(s.root(1+n%2), fmt.Sprint("file ", round, " ", n)))
		}
		s.await("a checkpoint", func() bool { o := s.checkpoints(0); return o.Published > round && o.Err == nil })
	}
	file := s.must(2, createCommand(s.root(2), "many")).Attr.Object
	for n := range 70 {
		s.must(1+n%2, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte(fmt.Sprintf("write %02d", n))})
	}
	if got := s.must(1, fsapi.Command{Operation: fsapi.Read, Object: file, Size: 8}).Data; string(got) != "write 69" {
		t.Fatalf("B reads %q", got)
	}
	s.await("the retirement", func() bool {
		r := s.gaveUp(0)
		return r != nil && r.State == "OK" && r.Through > 72 && r.CopiesRead != ""
	})
	if s.gaveUp(1) != nil || s.gaveUp(2) != nil {
		t.Fatal("a status on a node that is not A")
	}
	s.stop()
	serial, b := s.latest(0)
	last := b.Ranges[len(b.Ranges)-1]
	if serial < 8 || len(b.Ranges) < 2 || last.Last != serial || len(b.State.Claims) != 0 || uint64(len(b.State.Identities)) != serial {
		t.Fatalf("a checkpoint at %d with ranges %v and %d IDs", serial, b.Ranges, len(b.State.Identities))
	}
	if claims := s.claimsOf(0, b); claims != serial {
		t.Fatalf("%d claims of %d slots", claims, serial)
	}
}

// gaveUp is what the admin socket of daemon m says about retired claims, or nil.
func (s *catchUpCluster) gaveUp(m int) *admin.Retirement {
	s.t.Helper()
	response, err := admin.Call(s.t.Context(), filepath.Join(s.configs[m].ControlDir, serveAdminSocket), admin.Request{Version: 1, Operation: "replication-lag"})
	if err != nil || response.ReplicationLag == nil {
		s.t.Fatalf("daemon %d: %+v %v", m, response, err)
	}
	return response.ReplicationLag.Retirement
}

// claimsOf reads the claim artifacts of b in daemon m's store and counts the claims.
func (s *catchUpCluster) claimsOf(m int, b baseline.Baseline) (n uint64) {
	s.t.Helper()
	disk := s.disk(m)
	defer func() { _ = disk.Close() }()
	store, err := closurestore.Open(s.t.Context(), disk, s.auth.Cluster, s.auth.Closure)
	if err != nil {
		s.t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	if err := b.ClaimsFrom(store.Get).EachClaim(s.t.Context(), func(logicalview.Claim) error { n++; return nil }); err != nil {
		s.t.Fatal(err)
	}
	return n
}

// A publishes while clients write, from the copies that the daemon really has,
// and the checkpoint holds the written bytes and every claim. B and C make no
// store. After a restart the data that is left is judged as before: another
// authority is refused, and nobody reads or changes the store.
func TestCheckpointsBesideClients(t *testing.T) {
	s := newCheckpointCluster(t)
	s.run(everyFourSlots())
	file := s.must(2, createCommand(s.root(2), "file")).Attr.Object
	data := []byte("the bytes of the last write")
	for n := range 6 {
		s.must(1+n%2, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte(fmt.Sprint(n))})
	}
	s.await("the first checkpoint", func() bool { return s.checkpoints(0).Published >= 1 })
	s.must(2, fsapi.Command{Operation: fsapi.Write, Object: file, Data: data})
	for n := range 5 {
		s.must(1, createCommand(s.root(1), fmt.Sprint("more ", n)))
	}
	s.await("a second one", func() bool { o := s.checkpoints(0); return o.Published >= 2 && o.Err == nil })
	// One handle for both would let a slow rename of the producer stop A's journal.
	if a := s.serves[0]; a.store == nil || a.store == a.journal {
		t.Fatal("the producer shares the journals' disk handle")
	}
	for m := 1; m < 3; m++ {
		if o := s.checkpoints(m); o.Published != 0 || o.Err != nil {
			t.Fatalf("daemon %d: %+v", m, o)
		}
	}
	s.stop()
	serial, b := s.latest(0)
	if serial < 8 || uint64(len(b.State.Claims)) != serial {
		t.Fatalf("a checkpoint at %d with %d claims", serial, len(b.State.Claims))
	}
	if !slices.ContainsFunc(b.Snapshot.Data, func(held []byte) bool { return bytes.Equal(held, data) }) {
		t.Fatalf("the checkpoint holds %q", b.Snapshot.Data)
	}
	if len(s.stored(1))+len(s.stored(2)) != 0 {
		t.Fatal("B or C has a store")
	}
	s.reboot(func(int, string) {})
	before := s.journalFiles(0)
	s.start(everyFourSlots())
	s.install(0, 1)
	s.refuses(0, "origin-v3", "closure-v3")
	s.stop()
	if !maps.Equal(before, s.journalFiles(0)) {
		t.Fatal("the restarted A changed its files")
	}
}

// A node that writes nothing does not keep A from publishing.
func TestCheckpointsBesideAnIdleB(t *testing.T) {
	s := newCheckpointCluster(t)
	s.run(everyFourSlots())
	for n := range 5 {
		s.must(2, createCommand(s.root(2), fmt.Sprint(n)))
	}
	s.await("a checkpoint", func() bool {
		if o := s.checkpoints(0); o.Err != nil {
			t.Log(o.Err)
		}
		return s.checkpoints(0).Published >= 1
	})
}

// fullDisk refuses every new file, as a full disk does.
type fullDisk struct{ closurestore.Backend }

func (f fullDisk) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	if flag&os.O_CREATE != 0 {
		return nil, syscall.ENOSPC
	}
	return f.Backend.Open(ctx, name, flag, mode)
}

// A producer whose disk is full is reported in the log, and clients go on.
func TestCheckpointsOnAFullDisk(t *testing.T) {
	s := newCheckpointCluster(t)
	opts := everyFourSlots()
	limits := opts.checkpoints
	opts.checkpoints = func(o *normalnode.ClientCheckpoints) { limits(o); o.Backend = fullDisk{o.Backend} }
	s.run(opts)
	for n := range 5 {
		s.must(1+n%2, createCommand(s.root(1+n%2), fmt.Sprint(n)))
	}
	s.await("the report", func() bool { return strings.Contains(s.logs[0].String(), "checkpoint producer") })
	if o := s.checkpoints(0); o.Published != 0 || !errors.Is(o.Err, syscall.ENOSPC) {
		t.Fatalf("%+v", o)
	}
	s.must(2, createCommand(s.root(2), "after"))
}

// Below the archive's limit A publishes nothing, says so in the log and to the admin socket, and
// clients go on. The daemon asks its own disk if no test says otherwise.
func TestCheckpointsBelowTheLimit(t *testing.T) {
	s := newCheckpointCluster(t)
	opts := everyFourSlots()
	limits := opts.checkpoints
	var own atomic.Bool
	opts.checkpoints = func(o *normalnode.ClientCheckpoints) {
		if space, err := o.Space(t.Context()); err == nil && space.Total > 0 {
			own.Store(true)
		}
		limits(o)
		o.Space = func(context.Context) (vfs.Space, error) { return vfs.Space{Total: 1 << 40, Free: 1}, nil }
	}
	s.run(opts)
	for n := range 5 {
		s.must(1+n%2, createCommand(s.root(1+n%2), fmt.Sprint(n)))
	}
	s.await("the report", func() bool { return strings.Contains(s.logs[0].String(), "the archive is full") })
	if o := s.checkpoints(0); o.Published != 0 || !errors.Is(o.Err, normalnode.ErrArchiveFull) || !own.Load() {
		t.Fatalf("%+v, own disk %v", o, own.Load())
	}
	s.await("the status", func() bool { r := s.retention(0).Archive; return r != nil && r.State == "FULL" && r.Refused != "" })
	s.must(2, createCommand(s.root(2), "after"))
}

// A disk that hangs is in A's log while it hangs (slice 6c0). The checkpoint comes
// once it answers.
func TestCheckpointsHangIsLogged(t *testing.T) {
	s := newCheckpointCluster(t)
	opts := everyFourSlots()
	limits := opts.checkpoints
	release := make(chan struct{})
	free := sync.OnceFunc(func() { close(release) })
	defer free()
	opts.checkpoints = func(o *normalnode.ClientCheckpoints) {
		limits(o)
		o.Late = 50 * time.Millisecond
		o.Backend = r9HungDisk{o.Backend, func() {}, release}
	}
	s.run(opts)
	for n := range 4 {
		s.must(1+n%2, createCommand(s.root(1+n%2), fmt.Sprint(n)))
	}
	s.await("the log line", func() bool { return strings.Contains(s.logs[0].String(), "the checkpoint pass still runs") })
	if o := s.checkpoints(0); o.Since.IsZero() || o.Published != 0 {
		t.Fatalf("%+v", o)
	}
	free()
	s.await("the checkpoint", func() bool { o := s.checkpoints(0); return o.ProvenCut == 4 && o.Err == nil })
}

// With the client path on and this key off nothing of the producer exists, and
// A writes what it wrote before: no store, however many slots there are.
func TestCheckpointsKeyAbsentChangesNothing(t *testing.T) {
	s := newClientCluster(t)
	s.run(everyFourSlots()) // the option alone starts nothing
	for n := range 20 {
		s.must(1+n%2, createCommand(s.root(1+n%2), fmt.Sprint(n)))
	}
	for m, serve := range s.serves {
		if _, on := serve.node.CheckpointObservation(); on || serve.store != nil {
			t.Fatalf("daemon %d has a producer", m)
		}
		if len(s.stored(m)) != 0 {
			t.Fatalf("daemon %d has a store", m)
		}
	}
	if r := serveReplication(s.configs[0], nil, nil); r.Client == nil || r.Client.Checkpoints != nil || r.Checkpoints != nil {
		t.Fatalf("wiring without the key: %+v", r.Client)
	}
}

// Each new hang is in the log, whatever used up the producer's lines before, and its
// end is logged once. The same damage at other slots and files is one cause.
func TestCheckpointsEachHangIsLogged(t *testing.T) {
	r := newFaultRig()
	report := r.s.checkpointReport()
	for i := range 2 * maxFaultLines {
		report(fmt.Errorf("cannot be read back, at slot %d: artifact-%064x", i, i))
	}
	r.want(t, "cannot be read back", 1)
	for i := range maxFaultLines {
		report(errors.New("cause " + string(rune('a'+i))))
	}
	for n := range 3 {
		report(normalnode.ErrCheckpointLate)
		r.want(t, "the checkpoint pass still runs", n+1)
		report(errors.New("the end of the hang"))
	}
	r.want(t, "the end of the hang", 0) // beyond the limit
	report(nil)
	report(nil)
	r.want(t, faultEnd+` operation="checkpoint pass"`, 1)
}

// Two damaged files are two lines, also if they differ only in their names, whatever used
// up the producer's lines. The same damage again is none.
func TestCheckpointsEachHealingIsLogged(t *testing.T) {
	r := newFaultRig()
	report := r.s.checkpointReport()
	for i := range maxFaultLines {
		report(errors.New("cause " + string(rune('a'+i))))
	}
	for range 2 {
		for file := range 2 {
			report(fmt.Errorf("%w: artifact-%064x had 7 bytes", normalnode.ErrCheckpointHealing, file))
		}
	}
	r.want(t, "a damaged file is written again", 2)
	r.want(t, fmt.Sprintf("artifact-%064x", 1), 1)
}

// Only the producer's errors are compared without their numbers: a peer's address
// stays a part of the cause.
func TestCauseOfOtherOperations(t *testing.T) {
	one, two := errors.New("port 1"), errors.New("port 2")
	if cause("dial", one) == cause("dial", two) || cause(checkpointProducer, one) != cause(checkpointProducer, two) {
		t.Fatal("the causes")
	}
}
