package daemoncli

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Attacks of the durability review of clients beside the snapshot barrier (9b5).

// A Sync leaves its own frame in the origin's stream, which no captured stream had before.
// The set must restore with it, also when it is the last frame of its stream.
func TestReviewClientsSyncThenRestore(t *testing.T) {
	old := evidenceLimits
	evidenceLimits = retentionServeOptions.journals
	defer func() { evidenceLimits = old }()
	s := clientsBesideSnapshots(t, time.Hour, true)
	root := s.c.root(1)
	file := s.c.must(1, createCommand(root, "file")).Attr.Object
	s.c.must(1, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte("by B")})
	s.c.must(2, fsapi.Command{Operation: fsapi.Sync, Object: file, Durability: fsapi.FileDurability})
	s.c.must(2, createCommand(root, "of-c"))
	s.c.must(1, fsapi.Command{Operation: fsapi.Unlink, Parent: root, Name: "of-c"})
	s.c.must(1, fsapi.Command{Operation: fsapi.Sync, Object: root, Durability: fsapi.DirectoryDurability})
	s.c.must(2, fsapi.Command{Operation: fsapi.Sync, Object: file, Durability: fsapi.DataDurability})
	set := s.set(0x81)
	set.captured()
	if _, out, err := set.restored(0); err != nil {
		t.Fatalf("restore: %+v %v", out, err)
	}
	if got := s.names(); !got["file"] || got["of-c"] {
		t.Fatalf("the set has %v", got)
	}
}

// Readers that never stop must not keep a barrier or the loop from their cut.
func TestReviewClientsReadersNeverStop(t *testing.T) {
	for _, readers := range []int{4, 16, 48} {
		t.Run(fmt.Sprint(readers), func(t *testing.T) { reviewReaders(t, readers) })
	}
}

func reviewReaders(t *testing.T, readers int) {
	s := clientsBesideSnapshots(t, 20*time.Millisecond, false)
	root := s.c.root(1)
	file := s.c.must(1, createCommand(root, "file")).Attr.Object
	s.c.must(1, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte(strings.Repeat("x", 4096))})
	s.await("the loop's first checkpoint", func() bool { return s.observed().Published > 0 })
	var reads atomic.Int64
	var over atomic.Bool
	var calls sync.WaitGroup
	defer func() { over.Store(true); calls.Wait() }()
	for m := 1; m <= 2; m++ {
		for range readers {
			calls.Go(func() {
				for !over.Load() {
					if _, err := s.c.call(m, clientRoot, fsapi.Command{Operation: fsapi.Read, Object: file, Size: 4096}); err != nil && !errors.Is(err, fsapi.Unavailable) {
						t.Errorf("a read: %v", err)
						return
					}
					reads.Add(1)
				}
			})
		}
	}
	time.Sleep(300 * time.Millisecond)
	start, before := time.Now(), reads.Load()
	phase := s.reviewHeld(0x82, 30*time.Second)
	t.Logf("%d readers on each node: %s after %v, %d reads", readers, phase, time.Since(start), reads.Load()-before)
	if phase != "HELD" {
		t.Errorf("a barrier beside readers ends %s; the loop says %v", phase, s.observed().Err)
	}
}

// A volume that the clients filled can still be captured, and says so to the writer.
func TestReviewClientsFillTheVolume(t *testing.T) {
	s := clientsBesideSnapshots(t, time.Hour, false)
	root := s.c.root(1)
	n := 0
	var err error
	for ; n < 80; n++ {
		if _, err = s.c.call(1+n%2, clientRoot, createCommand(root, fmt.Sprintf("f%d", n))); err != nil {
			break
		}
	}
	t.Logf("%d creates, then %v", n, err)
	if !errors.Is(err, fsapi.NoSpace) {
		t.Errorf("a full volume says %v", err)
	}
	s.release(s.held(0x83))
	if got := s.names(); len(got) != n {
		t.Errorf("the set has %d names of %d", len(got), n)
	}
	if _, err = s.c.call(1, clientRoot, fsapi.Command{Operation: fsapi.Unlink, Parent: root, Name: "f0"}); err != nil {
		t.Logf("an unlink then: %v", err)
	}
}

// Sessions break while calls wait at a gate that opens and closes. Each call's answer must be
// true: done, certainly not done, or in doubt; and none may be done twice.
func TestReviewClientsCutsAtTheGate(t *testing.T) {
	s := clientsBesideSnapshots(t, 5*time.Millisecond, false)
	root := s.c.root(1)
	s.c.must(1, createCommand(root, "first"))
	var mu sync.Mutex
	said := map[string]error{"first": nil}
	count := map[string]int{}
	note := func(name, kind string, err error) {
		mu.Lock()
		defer mu.Unlock()
		said[name] = err
		count[fmt.Sprintf("%s %v", kind, err)]++
	}
	var over atomic.Bool
	var tried atomic.Int64 // calls that may have taken a slot
	var calls sync.WaitGroup
	for m := 1; m <= 2; m++ {
		for w := range 3 {
			calls.Go(func() {
				for i := 0; !over.Load(); i++ {
					if tried.Load() > 40 {
						return
					}
					name := fmt.Sprintf("n%d-%d-%d", m, w, i)
					_, err := s.c.call(m, clientRoot, createCommand(root, name))
					if note(name, "create", err); !errors.Is(err, fsapi.Unavailable) {
						tried.Add(1)
					}
					if err == nil && i%2 == 0 {
						_, err := s.c.call(m, clientRoot, fsapi.Command{Operation: fsapi.RenameOp, Parent: root, Name: name, Destination: root, DestinationMount: uuidN(7), NewName: name + "r"})
						if !errors.Is(err, fsapi.Unavailable) {
							tried.Add(1)
						}
						mu.Lock()
						switch {
						case err == nil:
							said[name], said[name+"r"] = fsapi.Unavailable, nil
						case errors.Is(err, fsapi.Unavailable):
							said[name+"r"] = err
						default:
							said[name], said[name+"r"] = err, err
						}
						count[fmt.Sprintf("rename %v", err)]++
						mu.Unlock()
					}
					time.Sleep(10 * time.Millisecond)
				}
			})
		}
	}
	in, ok := s.serves[0].node.Replication().SnapshotInstalled()
	if !ok {
		t.Fatal("no authority")
	}
	gate := s.serves[0].node.Replication().SnapshotGate(in.Generation) // the barrier's own hold, without a set
	for i := range 12 {
		if err := gate.Close(t.Context(), s.auth.Closure); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Duration(i) * 30 * time.Millisecond)
		m := 1 + i%2
		old := s.sessionOf(m, 0)
		if i%3 != 2 {
			s.cut(m, 0)
		}
		_ = gate.Open(t.Context(), s.auth.Closure)
		if i%3 == 2 { // at the open gate, where calls that waited are sent
			time.Sleep(time.Duration(i) * time.Millisecond)
			s.cut(m, 0)
		}
		s.next(m, 0, old)
		time.Sleep(100 * time.Millisecond)
	}
	over.Store(true)
	calls.Wait()
	s.await("three daemons READY", s.allReady)
	t.Logf("answers: %v", count)
	set := s.held(0xa0)
	cut, err := s.serves[0].node.Replication().SnapshotCut(t.Context(), in.Generation, s.auth.Closure)
	if err != nil {
		t.Fatal(err)
	}
	if serial := cut.Cut.Slot.Serial; int64(serial) > tried.Load()+1 {
		t.Errorf("%d slots for at most %d calls", serial, tried.Load()+1)
	}
	s.release(set)
	names := s.names()
	for name, err := range said {
		live := s.c.exists(root, name)
		if live != names[name] {
			t.Errorf("%s: live %v, in the set %v", name, live, names[name])
		}
		if err == nil && !live || errors.Is(err, fsapi.Unavailable) && live {
			t.Errorf("%s was answered %v and exists: %v", name, err, live)
		}
	}
}

// Syncs that wait at the closed gate must not use up the few that an install has.
func TestReviewClientsSyncsAtTheGate(t *testing.T) {
	s := clientsBesideSnapshots(t, time.Hour, true)
	root := s.c.root(1)
	q := fsapi.Command{Operation: fsapi.Sync, Object: root, Durability: fsapi.DirectoryDurability}
	s.c.must(1, createCommand(root, "file"))
	set := s.held(0x84)
	for m := 1; m <= 2; m++ {
		for range 3 {
			if _, err := s.c.call(m, clientRoot, q); !errors.Is(err, fsapi.Unavailable) {
				t.Fatalf("Sync at the closed gate: %v", err)
			}
		}
	}
	s.release(set)
	for i := range 6 {
		if _, err := s.c.call(1+i%2, clientRoot, q); err != nil {
			t.Fatalf("Sync %d after the release: %v", i, err)
		}
	}
}

// A node that stops while its calls wait at the gate answers all of them at once, as not done.
func TestReviewClientsStopAtTheGate(t *testing.T) {
	s := clientsBesideSnapshots(t, time.Hour, false)
	root := s.c.root(1)
	s.c.must(1, createCommand(root, "file"))
	set := s.held(0x86)
	var answers []<-chan error
	full := 0
	for i := range 70 {
		a := s.c.answer(2, root, fmt.Sprintf("w%d", i))
		select {
		case err := <-a:
			full++
			if !errors.Is(err, fsapi.Unavailable) {
				t.Errorf("call %d: %v", i, err)
			}
		default:
			answers = append(answers, a)
		}
	}
	time.Sleep(200 * time.Millisecond)
	start := time.Now()
	s.stopOne(2)
	t.Logf("%d calls wait, %d refused at once; the stop took %v", len(answers), full, time.Since(start))
	for i, a := range answers {
		if err := <-a; !errors.Is(err, fsapi.Unavailable) {
			t.Errorf("call %d: %v", i, err)
		}
	}
	if time.Since(start) > 2*time.Second {
		t.Errorf("the stop took %v", time.Since(start))
	}
	s.release(set)
	for name := range s.names() {
		if name != "file" {
			t.Errorf("the set has %s", name)
		}
	}
}

// Every pair of different keys: A must take no write of a node with another one.
func TestReviewClientsMixedKeys(t *testing.T) {
	for name, odd := range map[string]func(*Config){
		"the client path alone": func(c *Config) { c.AllOriginSnapshotHolder, c.AllOriginSnapshotCheckpoints = "", false },
		"the barrier alone":     func(c *Config) { c.AllOriginClientIO = false },
	} {
		for m := range 3 {
			t.Run(fmt.Sprintf("%s at %d", name, m), func(t *testing.T) {
				t.Parallel()
				e := &evidenceCluster{snapshotCluster: &snapshotCluster{serveCluster: newServeCluster(t)}, patience: 20 * time.Second}
				e.published = true
				for i := range e.configs {
					withSnapshotCheckpoints(&e.configs[i])
					e.configs[i].AllOriginClientIO = true
					if i == m {
						odd(&e.configs[i])
					}
					writeAllOrigin(t, configName(e.configs[i]), e.configs[i])
				}
				opts := checkpointingOptions(time.Hour)
				opts.assemble = func(_ Config, _ *vfs.OS, r *normalnode.ReplicationConfig) {}
				e.start(opts)
				e.auth = e.install(0, 1)
				time.Sleep(2 * time.Second)
				c := &catchUpCluster{serveCluster: e.serveCluster, auth: e.auth}
				for from := 1; from <= 2; from++ {
					if e.serves[from].node.Client() == nil {
						continue
					}
					done := make(chan error, 1)
					go func() { _, err := c.call(from, clientRoot, createCommand(e.rootObject(), "x")); done <- err }()
					select {
					case err := <-done:
						if err == nil {
							t.Errorf("a write at %d was acknowledged", from)
						}
						t.Logf("write at %d: %v", from, err)
					case <-time.After(12 * time.Second):
						t.Errorf("a write at %d waits without end", from)
					}
				}
			})
		}
	}
}
