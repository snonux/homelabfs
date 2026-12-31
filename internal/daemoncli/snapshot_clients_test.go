package daemoncli

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Clients beside the snapshot barrier (task 9b5): all_origin_client_io with
// all_origin_snapshot_checkpoints. Everything goes through the client path of a daemon.

type snapshotClients struct {
	*evidenceCluster
	c *catchUpCluster // its client calls
}

// clientsBesideSnapshots starts three daemons with both keys. sync adds the client's Sync
// and numbered requests, which have no key of their own.
func clientsBesideSnapshots(t *testing.T, interval time.Duration, syncs bool) snapshotClients {
	t.Helper()
	return clientsBesideSnapshotsWith(t, interval, syncs, func(*Config) {})
}

func clientsBesideSnapshotsWith(t *testing.T, interval time.Duration, syncs bool, edit func(*Config)) snapshotClients {
	t.Helper()
	e := &evidenceCluster{snapshotCluster: &snapshotCluster{serveCluster: newServeCluster(t)}, patience: 20 * time.Second}
	e.published = true
	for i := range e.configs {
		withSnapshotCheckpoints(&e.configs[i])
		e.configs[i].AllOriginClientIO = true
		edit(&e.configs[i])
		writeAllOrigin(t, configName(e.configs[i]), e.configs[i])
	}
	opts := checkpointingOptions(interval)
	opts.checkpoints = func(o *normalnode.ClientCheckpoints) { o.Interval, o.Slots = interval, 4 } // of the producer beside clients
	opts.assemble = func(_ Config, _ *vfs.OS, r *normalnode.ReplicationConfig) {
		r.Client.Barriers = r.Client.Barriers || syncs
	}
	e.start(opts)
	e.auth = e.install(0, 1)
	e.awaitAdmission(0)
	e.await("A's barrier service", func() bool { v, _ := e.serves[0].snapshot.current(); return v != nil })
	e.buildAllowlist()
	return snapshotClients{e, &catchUpCluster{serveCluster: e.serveCluster, auth: e.auth}}
}

func (s snapshotClients) held(id byte) *evidenceSet {
	set := s.set(id)
	s.hold(set.id, s.auth)
	s.awaitPhase(set.id, "HELD")
	return set
}

func (s snapshotClients) release(set *evidenceSet) {
	s.t.Helper()
	for _, entry := range s.allow.Entries {
		if _, err := s.ack(set.id, entry); err != nil {
			s.t.Fatal(err)
		}
	}
	if st := s.awaitPhase(set.id, "RELEASED"); st.Outcome == nil || *st.Outcome != "CAPTURED" {
		s.t.Fatalf("capture %+v", st)
	}
}

// names are the names in the root directory of the current checkpoint.
func (s snapshotClients) names() map[string]bool {
	t := s.t
	t.Helper()
	m, raw, err := closurestore.ReadCurrent(t.Context(), s.serves[0].journal, s.auth.Cluster, s.auth.Closure)
	if err != nil {
		t.Fatal(err)
	}
	b, err := baseline.Decode(m, raw)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, entry := range b.Snapshot.Image.Entries {
		if entry.Target != nil {
			out[entry.Name] = true
		}
	}
	return out
}

func TestSnapshotBesideClients(t *testing.T) {
	s := clientsBesideSnapshots(t, time.Hour, true)
	root := s.c.root(1)
	file := s.c.must(1, createCommand(root, "file")).Attr.Object
	s.c.must(2, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte("before")})
	s.c.must(2, createCommand(root, "gone"))
	s.c.must(1, fsapi.Command{Operation: fsapi.Sync, Object: file, Durability: fsapi.FileDurability})
	set := s.held(0x71)

	// Reads go on, and so does a Sync: what it confirms is done already. A write and a
	// removal wait, and end as not done.
	for m := 1; m <= 2; m++ {
		start := time.Now()
		if s.c.must(m, fsapi.Command{Operation: fsapi.Sync, Object: file, Durability: fsapi.FileDurability}); time.Since(start) > 2*time.Second {
			t.Fatalf("the Sync of daemon %d took %v", m, time.Since(start))
		}
	}
	if r := s.c.must(2, fsapi.Command{Operation: fsapi.Read, Object: file, Size: 64}); string(r.Data) != "before" {
		t.Fatalf("read %q", r.Data)
	}
	for _, c := range []fsapi.Command{createCommand(root, "late"), {Operation: fsapi.Unlink, Parent: root, Name: "gone"}} {
		start := time.Now()
		if _, err := s.c.call(1, clientRoot, c); !errors.Is(err, fsapi.Unavailable) || time.Since(start) < 2*time.Second {
			t.Fatalf("operation %d ended with %v after %v", c.Operation, err, time.Since(start))
		}
	}
	// One that comes shortly before the release only waits.
	answers := []<-chan error{s.c.answer(1, root, "waits-b"), s.c.answer(2, root, "waits-c")}
	time.Sleep(100 * time.Millisecond)
	s.release(set)
	for i, a := range answers {
		if err := <-a; err != nil {
			t.Fatalf("the call that waited at %d: %v", i+1, err)
		}
	}
	if got := s.names(); !got["file"] || !got["gone"] || got["late"] || got["waits-b"] || got["waits-c"] {
		t.Fatalf("the set has %v", got)
	}
	s.c.must(1, fsapi.Command{Operation: fsapi.Sync, Object: file, Durability: fsapi.FileDurability})
	s.c.must(1, fsapi.Command{Operation: fsapi.Unlink, Parent: root, Name: "gone"})
	if !s.c.exists(root, "waits-b") || !s.c.exists(root, "waits-c") || s.c.exists(root, "late") || s.c.exists(root, "gone") {
		t.Fatal("the names after the release are wrong")
	}
	s.release(s.held(0x72))
	if got := s.names(); !got["waits-b"] || got["gone"] {
		t.Fatalf("the second set has %v", got)
	}
}

// Barriers one after the other while B and C write and read, beside the producer's loop. A
// call may be told to try again later, and hears of nothing else. Each set has what was
// acknowledged before its barrier was asked for.
func TestSnapshotsUnderClientLoad(t *testing.T) {
	snapshotsUnderLoad(t, clientsBesideSnapshots(t, time.Millisecond, false))
}

func snapshotsUnderLoad(t *testing.T, s snapshotClients) {
	root := s.c.root(1)
	s.c.must(1, createCommand(root, "first"))
	var calls sync.WaitGroup
	var over atomic.Bool
	defer func() { over.Store(true); calls.Wait() }()
	var mu sync.Mutex
	done := map[string]bool{"first": true}
	late := 0
	for range 4 {
		calls.Go(func() {
			for !over.Load() {
				if _, err := s.c.call(2, clientRoot, fsapi.Command{Operation: fsapi.Lookup, Parent: root, Name: "first", Unreferenced: true}); err != nil {
					t.Errorf("a read: %v", err)
					return
				}
			}
		})
	}
	for m := 1; m <= 2; m++ {
		calls.Go(func() {
			for i := 0; i < 20 && !over.Load(); time.Sleep(20 * time.Millisecond) {
				name := fmt.Sprintf("%d-%d", m, i)
				_, err := s.c.call(m, clientRoot, createCommand(root, name))
				mu.Lock()
				switch {
				case err == nil:
					done[name] = true
					i++
				case errors.Is(err, fsapi.Unavailable):
					late++
				default:
					t.Errorf("write %s: %v", name, err)
					over.Store(true)
				}
				mu.Unlock()
			}
		})
	}
	for id := byte(0x73); id < 0x75; id++ { // no more complete sets are kept
		var before []string
		s.await("more writes", func() bool {
			mu.Lock()
			defer mu.Unlock()
			before = slices.Collect(maps.Keys(done))
			return len(before) > 12*int(id-0x72)
		})
		s.release(s.held(id))
		got := s.names()
		for _, name := range before {
			if !got[name] {
				t.Fatalf("set %x lacks %s", id, name)
			}
		}
		t.Logf("set %x has %d names, %d were acknowledged before it", id, len(got), len(before))
	}
	mu.Lock()
	t.Logf("%d writes were told to try again", late)
	mu.Unlock()
}
