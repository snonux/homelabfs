//go:build linux

package daemoncli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Attacks of the independent review of the write floor (REVIEW-hb5-floor.md). The tests
// named ...Shows... pass today and describe a gap.

// asking gives every daemon a question of the test's own.
func (s *catchUpCluster) asking(ask func(m int, disk *vfs.OS) normalnode.SpaceSource) serveOptions {
	opts := everyFourSlots()
	opts.assemble = func(c Config, disk *vfs.OS, r *normalnode.ReplicationConfig) {
		r.Client.Space = ask(slices.IndexFunc(s.configs[:], func(o Config) bool { return o.NodeID == c.NodeID }), disk)
	}
	return opts
}

// F1. The file system counts what was written only some seconds later, as one does that
// writes in groups. Then the node's own writes pass the floor before anybody sees it, and it is H1
// again: a slot stays open, also with room. The answer is renewed only after the disk is full, so that the
// speed of the machine does not matter. One renewed each 5 s did the same in the first look, in 3 of 3 runs.
//
// This shows a disk that answers late, unlike ZFS: near its limit that was at most 0.12 MiB late
// (FreeBSD 15.1; Checkpoints-W3-daemon-wiring.md, "The write floor"), and 4.1 MiB are kept. So the
// node does not add up its own writes, and this stays as it is.
func TestReviewShowsAnOldAnswerPassesTheFloor(t *testing.T) {
	s := newCheckpointCluster(t)
	s.retiring() // else the view is full after 64 writes
	dir := s.smallDisk(1, 64<<20)
	var mu sync.Mutex
	open := true // every answer is current
	var last [3]vfs.Space
	var old [3]bool // the answer stays as it is until the group ends
	group := func(ends bool) { mu.Lock(); defer mu.Unlock(); old = [3]bool{}; open = ends }
	s.run(s.asking(func(m int, disk *vfs.OS) normalnode.SpaceSource {
		return func(ctx context.Context) (vfs.Space, error) {
			mu.Lock()
			defer mu.Unlock()
			if old[m] {
				return last[m], nil
			}
			now, err := disk.Space(ctx)
			last[m], old[m] = now, err == nil && !open
			return now, err
		}
	}))
	file := s.must(1, createCommand(s.root(1), "file")).Attr.Object
	floor := s.floorOf(1)
	leave(t, dir, floor+256<<10)
	group(false) // begins here, so the next question sees the small disk, and all later ones the same
	begin := time.Now()
	var stop atomic.Bool
	var beside sync.WaitGroup
	beside.Go(func() { // C's copies count too
		for !stop.Load() {
			if _, err := s.call(2, clientRoot, fsapi.Command{Operation: fsapi.Write, Object: file, Offset: 16 << 10, Data: make([]byte, 16<<10)}); errors.Is(err, fsapi.IO) {
				return
			}
		}
	})
	var err error
	n, within := 0, time.Minute
	if proofRace { // 25 writes in a minute on a loaded machine (2027-01-02), and 1 MB was still free
		within = 10 * time.Minute
	}
	for ; !errors.Is(err, fsapi.IO) && time.Since(begin) < within; n++ {
		_, err = s.call(1, clientRoot, fsapi.Command{Operation: fsapi.Write, Object: file, Data: make([]byte, 16<<10)})
	}
	stop.Store(true)
	beside.Wait()
	t.Logf("write %d after %v: %v, %d bytes free of a floor of %d", n, time.Since(begin), err, freeOf(t, dir), floor)
	if !errors.Is(err, fsapi.IO) {
		t.Fatal("closed: the floor held")
	}
	if err := os.Remove(filepath.Join(dir, "ballast")); err != nil {
		t.Fatal(err)
	}
	group(true)
	if _, err := s.call(2, clientRoot, createCommand(s.root(2), "other")); !errors.Is(err, fsapi.Unavailable) || s.serves[0].node.Replication().SlotWait() == nil {
		t.Errorf("closed: C writes again: %v", err)
	}
}

// F2. B's disk hangs in the question. The others go on and B still reads. What of B hangs too?
func TestReviewHangingQuestion(t *testing.T) {
	for hung, role := range []string{"A", "B"} {
		t.Run(role, func(t *testing.T) {
			t.Parallel()
			s := newCheckpointCluster(t)
			gate, hangs := make(chan struct{}), make(chan struct{}, 100)
			on := false
			var mu sync.Mutex
			s.run(s.asking(func(m int, disk *vfs.OS) normalnode.SpaceSource {
				return func(ctx context.Context) (vfs.Space, error) {
					mu.Lock()
					hang := on && m == hung
					mu.Unlock()
					if hang {
						select {
						case hangs <- struct{}{}:
						default:
						}
						<-gate
					}
					return disk.Space(ctx)
				}
			}))
			free := sync.OnceFunc(func() { close(gate) })
			defer free()
			s.must(1, createCommand(s.root(1), "one"))
			s.must(2, createCommand(s.root(2), "two"))
			mu.Lock()
			on = true
			mu.Unlock()
			own := make(chan error, 1)
			go func() { own <- s.try(1, "hangs") }()
			<-hangs
			within := func(what string, limit time.Duration, do func() error) (end chan error) {
				begin, done := time.Now(), make(chan error, 1)
				go func() { done <- do() }()
				select {
				case err := <-done:
					done <- err
					t.Logf("%s: %v after %v", what, err, time.Since(begin).Round(time.Millisecond))
				case <-time.After(limit):
					t.Logf("%s: hangs, more than %v", what, limit)
				}
				return done
			}
			within("a read at B", 8*time.Second, func() error { return s.sees(1, "one") })
			within("a read at C", 8*time.Second, func() error { return s.sees(2, "one") })
			within("the status of the hung node", 8*time.Second, func() error { _, err := s.lagOf(hung); return err })
			within("a write at C", 8*time.Second, func() error { return s.try(2, "beside") })
			if hung == 1 {
				stopped := within("a stop of B", 12*time.Second, func() error { s.stopOne(1); return nil })
				free()
				if err := <-stopped; err != nil {
					t.Error(err)
				}
				t.Logf("the write that hung: %v", <-own)
				return
			}
			free()
			mu.Lock()
			on = false
			mu.Unlock()
			t.Logf("the write that hung: %v", <-own)
			s.await("the sessions", s.allReady)
			for m := 1; m <= 2; m++ {
				s.again(m, s.root(m), fmt.Sprint("after", m))
			}
			if err := s.serves[0].node.Replication().SlotWait(); err != nil {
				t.Error(err)
			}
		})
	}
}

// B is below what it keeps, so it takes no copy, while C writes several views full with
// retirement. C goes on, B still reads all of it, and with room B has it all.
func TestReviewANodeFallsFarBehind(t *testing.T) {
	s := newCheckpointCluster(t)
	s.retiring()
	dir := s.smallDisk(1, 64<<20)
	s.run(ownDiskSlots())
	file := s.must(2, createCommand(s.root(2), "file")).Attr.Object
	leave(t, dir, s.floorOf(1)/2-4096)
	before := freeOf(t, dir)
	for n := 0; n < 200; {
		_, err := s.call(2, clientRoot, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte(fmt.Sprintf("%16384d", n))})
		if errors.Is(err, fsapi.Unavailable) {
			time.Sleep(5 * time.Millisecond)
			continue
		} else if err != nil {
			t.Fatalf("write %d: %v", n, err)
		}
		n++
	}
	if now := freeOf(t, dir); before-now > 256<<10 {
		t.Errorf("B's disk lost %d bytes meanwhile", before-now)
	}
	if r := s.must(1, fsapi.Command{Operation: fsapi.Read, Object: file, Size: 16384}); strings.TrimSpace(string(r.Data)) != "199" {
		t.Errorf("B reads %q", r.Data)
	}
	if err := s.try(1, "own"); !errors.Is(err, fsapi.NoSpace) {
		t.Errorf("B writes: %v", err)
	}
	if err := os.Remove(filepath.Join(dir, "ballast")); err != nil {
		t.Fatal(err)
	}
	begin := time.Now()
	s.must(1, createCommand(s.root(1), "with room"))
	s.converged(2, s.own(2), s.lastResult(2))
	t.Logf("B has all again after %v", time.Since(begin))
}

// The largest claims with the most groups, of every kind that a client can send, against the
// room for a frame and the eight frames of a slot, on each node and with retirement.
func TestReviewLargestSlots(t *testing.T) {
	s := newCheckpointCluster(t)
	s.retiring()
	s.run(everyFourSlots())
	many := clientRoot
	for g := range 1024 {
		many.Groups = append(many.Groups, uint32(1<<30+g))
	}
	do := func(m int, c fsapi.Command) fsapi.Result {
		t.Helper()
		r, err := s.call(m, many, c)
		if errors.Is(err, fsapi.NoSpace) { // the view, before a grant
			t.Logf("operation %d is too large for a claim", c.Operation)
		} else if err != nil {
			t.Fatalf("operation %d: %v", c.Operation, err)
		}
		return r
	}
	name := func(c string) string { return strings.Repeat(c, 255) }
	file := do(2, createCommand(s.root(2), name("n"))).Attr.Object
	do(1, fsapi.Command{Operation: fsapi.Write, Object: file, Data: make([]byte, 16<<10)})
	do(1, fsapi.Command{Operation: fsapi.SymlinkOp, Parent: s.root(1), Name: name("l"), Data: []byte(strings.Repeat("t", 4095))})
	do(2, fsapi.Command{Operation: fsapi.LinkOp, Object: file, Destination: s.root(2), DestinationMount: uuidN(7), NewName: name("k")})
	if err := s.try(1, name("n")); !errors.Is(err, fsapi.Exists) {
		t.Errorf("a refused one: %v", err)
	}
	do(2, fsapi.Command{Operation: fsapi.Write, Object: file, Offset: 16 << 10, Data: make([]byte, 16<<10)})
	floor := s.floorOf(0)
	streams := []record.OriginStream{s.own(0), s.own(1), s.own(2)}
	for m := 1; m <= 2; m++ {
		s.converged(m, s.own(m), s.lastResult(m))
	}
	s.stop()
	room := floor/4/8 - 128<<10
	for m := range s.configs {
		count, slot, size, others := map[record.NormalRef]int{}, map[record.NormalRef]int{}, 0, 0
		for _, stream := range streams {
			for _, raw := range s.framesOf(m, stream) {
				if grant, ok := grantOf(t, raw); ok {
					count[grant]++
					slot[grant] += len(raw)
					size = max(size, len(raw))
				} else {
					others++
				}
			}
		}
		most, bytes := 0, 0
		for g := range count {
			most, bytes = max(most, count[g]), max(bytes, slot[g])
		}
		t.Logf("node %d: %d slots, %d frames and %d bytes in the largest slot, frames up to %d of %d, %d other frames", m, len(count), most, bytes, size, room, others)
		if most > 8 || uint64(size) > room {
			t.Errorf("node %d: more than the floor keeps", m)
		}
	}
}

// All three disks end near the floor at once and both clients write side by side. What was
// granted is done, no slot stays open, and each disk keeps the room for granted writes. Then
// room comes back in small steps, and writing begins only with the whole floor.
func TestReviewThreeDisksAtTheFloor(t *testing.T) {
	s := newCheckpointCluster(t)
	var dirs [3]string
	for m := range dirs {
		dirs[m] = s.smallDisk(m, 64<<20)
	}
	s.run(ownDiskSlots())
	var files [3]fsapi.ObjectID
	for m := 1; m <= 2; m++ {
		files[m] = s.must(m, createCommand(s.root(m), fmt.Sprint("file", m))).Attr.Object
	}
	floor := s.floorOf(0)
	for _, dir := range dirs {
		leave(t, dir, floor+1<<20)
	}
	var done sync.WaitGroup
	for m := 1; m <= 2; m++ {
		done.Go(func() {
			wrote := 0
			for refused := 0; refused < 20; {
				_, err := s.call(m, clientRoot, fsapi.Command{Operation: fsapi.Write, Object: files[m], Data: make([]byte, 16<<10)})
				if errors.Is(err, fsapi.NoSpace) {
					refused++
				} else if err != nil {
					t.Errorf("node %d: %v", m, err)
					return
				} else {
					wrote++
				}
			}
			t.Logf("node %d wrote %d", m, wrote)
		})
	}
	done.Wait()
	for m, dir := range dirs {
		free := freeOf(t, dir)
		t.Logf("node %d: %d bytes free of a floor of %d", m, free, floor)
		if free < floor/2 {
			t.Errorf("node %d went into what is kept", m)
		}
	}
	if err := s.serves[0].node.Replication().SlotWait(); err != nil {
		t.Error(err)
	}
	for _, free := range []uint64{floor / 2, floor - 64<<10} {
		for _, dir := range dirs {
			have := freeOf(t, dir)
			f, err := os.Stat(filepath.Join(dir, "ballast"))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Truncate(filepath.Join(dir, "ballast"), f.Size()-int64(free)+int64(have)); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.try(1, "too early"); !errors.Is(err, fsapi.NoSpace) {
			t.Errorf("with %d bytes: %v", freeOf(t, dirs[0]), err)
		}
	}
	for _, dir := range dirs {
		if err := os.Remove(filepath.Join(dir, "ballast")); err != nil {
			t.Fatal(err)
		}
	}
	for m := 1; m <= 2; m++ {
		s.must(m, createCommand(s.root(m), fmt.Sprint("again", m)))
	}
	for m := 1; m <= 2; m++ {
		s.converged(m, s.own(m), s.lastResult(m))
	}
}
