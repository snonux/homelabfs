package normalnode

// Attacks of the durability review of hb5-archive (REVIEW-hb5-archive.md). A test whose comment
// says "today" describes what the review wants changed; the cure should turn it around.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// filesBelow is the size of every file below dir, by name.
func filesBelow(t *testing.T, disk *vfs.Simulator, dir string) map[string]uint64 {
	t.Helper()
	out := map[string]uint64{}
	d, err := disk.OpenDir(t.Context(), dir)
	if errors.Is(err, fs.ErrNotExist) {
		return out
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	for {
		entries, err := d.ReadDir(t.Context(), 64)
		for _, e := range entries {
			name := dir + "/" + e.Name
			if !e.Info.Mode.IsDir() {
				out[name] = uint64(e.Info.Size)
				continue
			}
			for n, size := range filesBelow(t, disk, name) {
				out[n] = size
			}
		}
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

func sizeOf(files map[string]uint64) (n uint64) {
	for _, size := range files {
		n += size
	}
	return n
}

// reviewSpin starts B's own loop with ask as its disk.
func (c *catchUpWorld) reviewSpin(m int, ask SpaceSource) *CatchUp {
	svc := c.svc[m]
	ctx, cancel := context.WithCancel(context.Background())
	svc.o.Space, svc.cancel, svc.done = ask, cancel, make(chan struct{})
	go svc.run(ctx)
	return svc
}

// Today: a disk that does not answer how much is free stops B's loop. B keeps taking frames,
// but confirms none of them, Close does not return, and the socket still says OK.
func TestReviewHungSpaceStopsTheLoop(t *testing.T) {
	c := newCatchUpWorld(t, 701)
	c.openAll()
	c.write(roleC, 2)
	c.until("C's first frames at B", func() bool { return c.through(roleC, roleB) >= 2 })

	var hang atomic.Bool
	entered, answer := make(chan struct{}, 1), make(chan struct{})
	svc := c.reviewSpin(roleB, func(context.Context) (vfs.Space, error) {
		if hang.Load() {
			select {
			case entered <- struct{}{}:
			default:
			}
			<-answer
		}
		return vfs.Space{Total: 1 << 40, Free: 1 << 40}, nil
	})
	others := func() {
		c.svc[roleA].step(t.Context())
		c.svc[roleC].step(t.Context())
		time.Sleep(time.Millisecond)
	}
	c.write(roleC, 1)
	c.await("a confirmation by B's own loop", func() bool { others(); return c.through(roleC, roleB) >= 3 })
	hang.Store(true)
	<-entered
	for range 100 { // what B sent before may still arrive
		others()
	}

	confirmed := c.through(roleC, roleB)
	c.write(roleC, 3)
	stream, last := c.own(roleC).Stream(), c.own(roleC).Next()-1
	c.await("the frames in B's copy", func() bool { others(); return svc.current().receiver.Status(stream).Through >= last })
	for range 200 {
		others()
	}
	if n := c.through(roleC, roleB); n != confirmed || n >= last {
		t.Errorf("B confirmed %d while its loop hangs, before %d, of %d", n, confirmed, last)
	}
	lag, err := svc.AdminReplicationLag(t.Context())
	if err != nil || lag.Retention.Archive == nil || lag.Retention.Archive.State != "OK" {
		t.Errorf("the socket says %+v, %v", lag.Retention, err)
	}
	closed := make(chan struct{})
	go func() { _ = svc.Close(); close(closed) }()
	select {
	case <-closed:
		t.Error("Close did not wait")
	case <-time.After(200 * time.Millisecond):
	}
	close(answer)
	<-closed
	hang.Store(false)
	svc = c.reviewSpin(roleB, svc.o.Space)
	c.await("the rest, once the disk answers", func() bool { others(); return c.through(roleC, roleB) >= last })
	svc.cancel()
	<-svc.done
}

// The loop asks again in each turn, so that the socket sees the disk fill and empty.
func TestReviewSpaceIsAskedAgain(t *testing.T) {
	c := newCatchUpWorld(t, 703)
	var free atomic.Uint64
	free.Store(1 << 40)
	svc := c.reviewSpin(roleB, func(context.Context) (vfs.Space, error) { return vfs.Space{Total: 1 << 40, Free: free.Load()}, nil })
	defer func() { svc.cancel(); <-svc.done }()
	shows := func(state string) func() bool {
		return func() bool {
			lag, err := svc.AdminReplicationLag(t.Context())
			return err == nil && lag.Retention.Archive != nil && lag.Retention.Archive.State == state
		}
	}
	c.await("room", shows("OK"))
	free.Store(1)
	c.await("a full disk", shows("FULL"))
	free.Store(1 << 40)
	c.await("room again", shows("OK"))
}

// For comparison, the same with a disk that hangs in the write of a checkpoint, which the loop
// does without this slice: it confirms nothing either, and Close waits too.
func TestReviewHungWriteStopsTheLoopToo(t *testing.T) {
	c := newCatchUpWorld(t, 702)
	c.openAll()
	c.write(roleC, 2)
	c.until("C's first frames at B", func() bool { return c.through(roleC, roleB) >= 2 })
	entered, answer := make(chan struct{}, 1), make(chan struct{})
	own := segment.OriginDirectory(c.own(roleB).Stream()) + "/"
	step := func(op string) error {
		if strings.HasPrefix(op, "create "+own) {
			select {
			case entered <- struct{}{}:
			default:
			}
			<-answer
		}
		return nil
	}
	c.disks[roleB].step.Store(&step)
	svc := c.reviewSpin(roleB, nil)
	confirmed := c.through(roleC, roleB)
	c.write(roleC, 3)
	c.await("B's hanging write", func() bool {
		c.svc[roleC].step(t.Context())
		time.Sleep(time.Millisecond)
		return len(entered) > 0
	})
	closed := make(chan struct{})
	go func() { _ = svc.Close(); close(closed) }()
	select {
	case <-closed:
		t.Error("Close did not wait")
	case <-time.After(200 * time.Millisecond):
	}
	if n := c.through(roleC, roleB); n != confirmed {
		t.Errorf("B confirmed %d", n)
	}
	close(answer)
	<-closed
}

var errNoSpaceLeft = errors.New("no space left on device")

// The disk is full from the k-th change of a capture on. The checkpoint before stays whole, no
// temporary file stays, and with room again the next pass publishes everything.
func TestReviewDiskFullAtEachStep(t *testing.T) {
	const most = 60
	for k := 1; ; k++ {
		if k > most {
			t.Fatalf("more than %d steps", most)
		}
		c := newCheckpointWorld(t)
		c.create("one", "two")
		c.pass()
		first, _ := c.current("first")
		c.create("three", "four")
		n := 0
		full := func(op string) error {
			if n++; n >= k && !strings.HasPrefix(op, "unlink") {
				return errNoSpaceLeft
			}
			return nil
		}
		c.disk.step.Store(&full)
		err := c.p.pass(t.Context())
		c.disk.step.Store(nil)
		if err == nil {
			if n >= k {
				t.Fatalf("step %d failed and the pass did not", k)
			}
			if k < 10 {
				t.Fatalf("only %d steps", n)
			}
			return
		}
		if !errors.Is(err, errNoSpaceLeft) {
			t.Fatalf("step %d: %v", k, err)
		}
		if now, ok := c.current(fmt.Sprintf("full at %d", k)); !ok || now.Checkpoint != first.Checkpoint && (now.Predecessor == nil || len(now.Archive) <= len(first.Archive)) {
			t.Fatalf("full at %d: %+v", k, now)
		}
		for name := range filesBelow(t, c.disk.Simulator, "closure-v3") {
			if strings.Contains(name, "/tmp-") {
				t.Fatalf("full at %d leaves %s", k, name)
			}
		}
		c.create("five", "six", "seven")
		c.pass()
		if now, _ := c.current(fmt.Sprintf("room after %d", k)); len(now.Archive) <= len(first.Archive) {
			t.Fatalf("room after %d: %+v", k, now)
		}
	}
}

// What an attempt archived before a restart is found by its hash and needs no room again: with
// nothing free above the limit the capture is done. A producer that finds only a part of it
// needs the room of the rest.
func TestReviewLeftoversNeedNoRoomTwice(t *testing.T) {
	c := newCheckpointWorld(t)
	c.create("one", "two", "three", "four")
	need := c.reviewNeed()
	// The attempt ends after its archives and before its baseline.
	c.p.o.Promise = func(context.Context, record.NormalAuthority) (*record.NormalRef, error) { return nil, errInjected }
	if err := c.p.pass(t.Context()); !errors.Is(err, errInjected) {
		t.Fatalf("the attempt: %v", err)
	}
	before := sizeOf(filesBelow(t, c.disk.Simulator, "closure-v3"))
	if before < need {
		t.Fatalf("%d bytes left behind, %d announced", before, need)
	}
	c.producer()
	gone := c.dropOneArtifact()
	c.space = func() (vfs.Space, error) { return vfs.Space{Total: roomTotal, Free: roomLimit + gone - 1}, nil }
	reads := 0
	read := func(string) { reads++ }
	c.read.Store(&read)
	for n := range 3 {
		reads = 0
		if err := c.p.pass(t.Context()); !errors.Is(err, ErrArchiveFull) {
			t.Fatalf("one byte short for the one that is gone: %v", err)
		}
		if (reads > 0) != (n == 0) {
			t.Errorf("pass %d read the journals %d times", n, reads)
		}
	}
	c.read.Store(nil)
	before -= gone
	c.space = func() (vfs.Space, error) { return vfs.Space{Total: roomTotal, Free: roomLimit + gone}, nil }
	c.pass()
	before += gone
	m, ok := c.current("with room for that one only")
	if !ok {
		t.Fatal("no checkpoint")
	}
	after := sizeOf(filesBelow(t, c.disk.Simulator, "closure-v3"))
	if grown := after - before; grown > m.Baseline.Length+64<<10 {
		t.Fatalf("grew by %d with a baseline of %d", grown, m.Baseline.Length)
	}
}

// dropOneArtifact unlinks an archive artifact that nothing names and returns its size.
func (c *checkpointWorld) dropOneArtifact() uint64 {
	c.w.t.Helper()
	for name, size := range filesBelow(c.w.t, c.disk.Simulator, "closure-v3") {
		if strings.Contains(name, "/artifact-") {
			if err := c.disk.Unlink(c.w.t.Context(), name); err != nil {
				c.w.t.Fatal(err)
			}
			return size
		}
	}
	c.w.t.Fatal("no artifact")
	return 0
}

// reviewNeed is what the next capture has to archive.
func (c *checkpointWorld) reviewNeed() (need uint64) {
	c.w.t.Helper()
	e := c.evidence()
	for _, s := range e.streams() {
		n, err := e.store.ToArchive(s.Stream, s.Source)
		if err != nil {
			c.w.t.Fatal(err)
		}
		need += n
	}
	return need
}

// Creates, captures of loop and barrier, faults and restarts at random, over a disk whose free
// space is counted from its files: a capture never leaves less than the limit without its own
// baseline and manifest, and below the limit nothing is written at all.
func TestReviewRoomAtRandom(t *testing.T) {
	refused, published := 0, 0
	for seed := range uint64(12) {
		rng := rand.New(rand.NewPCG(seed, 7))
		c := newCheckpointWorld(t)
		budget := uint64(20<<10 + rng.IntN(60<<10))
		used := func() uint64 { return sizeOf(filesBelow(t, c.disk.Simulator, "closure-v3")) }
		c.space = func() (vfs.Space, error) {
			return vfs.Space{Total: roomTotal, Free: roomLimit + budget - min(used(), roomLimit+budget)}, nil
		}
		names := 0
		for range 14 {
			if rng.IntN(3) > 0 && names < 9 {
				names++
				c.create(fmt.Sprintf("file%d", names))
			}
			if rng.IntN(5) == 0 {
				c.producer()
			}
			if left := rng.IntN(12); rng.IntN(4) == 0 {
				fault := func(string) error {
					if left--; left < 0 {
						return errInjected
					}
					return nil
				}
				c.disk.step.Store(&fault)
			}
			before := used()
			var err error
			if rng.IntN(3) == 0 {
				err = c.barrier()
			} else {
				err = c.p.pass(t.Context())
			}
			c.disk.step.Store(nil)
			after := used()
			switch {
			case errors.Is(err, ErrArchiveFull):
				refused++
				if after != before {
					t.Fatalf("seed %d: refused, and the disk went from %d to %d", seed, before, after)
				}
			case err == nil && after > before:
				published++
			}
			if before > budget && after != before {
				t.Fatalf("seed %d: below the limit, and the disk went from %d to %d", seed, before, after)
			}
			if m, ok := c.current("at random"); ok && after > budget+m.Baseline.Length+16<<10 {
				t.Fatalf("seed %d: %d bytes used of %d, baseline %d", seed, after, budget, m.Baseline.Length)
			}
		}
	}
	if refused < 10 || published < 10 {
		t.Fatalf("%d refused, %d published", refused, published)
	}
}

// The free space is asked again before each artifact. What others take while a capture archives
// stops it before the next one; what it wrote stays and is used later.
func TestReviewRoomIsAskedForEachArtifact(t *testing.T) {
	c := newCheckpointWorld(t)
	c.create("one", "two", "three", "four")
	for left := range 3 { // the disk fills after that many artifacts
		asked := 0
		c.space = func() (vfs.Space, error) {
			if asked++; asked <= 1+left {
				return vfs.Space{Total: roomTotal, Free: roomTotal}, nil
			}
			return vfs.Space{Total: roomTotal}, nil
		}
		before := len(filesBelow(t, c.disk.Simulator, "closure-v3"))
		if err := c.p.pass(t.Context()); !errors.Is(err, ErrArchiveFull) {
			t.Fatalf("full after %d artifacts: %v", left, err)
		}
		if wrote := len(filesBelow(t, c.disk.Simulator, "closure-v3")) - before; left > 0 && wrote != left || left == 0 && wrote > 1 { // the first pass makes CURRENT
			t.Fatalf("%d files written, not %d", wrote, left)
		}
		if _, ok := c.current("full meanwhile"); ok {
			t.Fatal("a checkpoint")
		}
	}
	c.space = nil
	c.pass()
	if m, ok := c.current("with room"); !ok || len(m.Archive) < 4 {
		t.Fatalf("%+v", m)
	}
}

// While captures are refused the status is not OK, also where the limit itself is free. It is
// OK again with the next capture that has room, and says nothing of another install.
func TestReviewNotOKWhileRefused(t *testing.T) {
	c := newCheckpointWorld(t)
	c.create("one", "two")
	c.space = func() (vfs.Space, error) { return vfs.Space{Total: roomTotal, Free: roomLimit}, nil }
	if err := c.p.pass(t.Context()); !errors.Is(err, ErrArchiveFull) {
		t.Fatal(err)
	}
	says := func(state string, refused bool) {
		t.Helper()
		if got := c.a.adminArchive(adminArchiveRoom(t.Context(), c.p.o.Space, 0, time.Now())); got.State != state || (got.Refused != "") != refused {
			t.Fatalf("%+v, want %s", got, state)
		}
	}
	says("FULL", true)
	if got := c.a.adminArchive(nil); got != nil {
		t.Fatalf("nobody asked: %+v", got)
	}
	last := c.a.roomRefused.Load()
	c.a.roomRefused.Store(&roomRefusal{last.generation - 1, last.err})
	says("OK", false)
	c.a.roomRefused.Store(&roomRefusal{last.generation, errInjected})
	says("UNKNOWN", true)
	c.space = func() (vfs.Space, error) { return vfs.Space{Total: roomTotal, Free: 1}, errInjected }
	if err := c.p.pass(t.Context()); !errors.Is(err, errInjected) {
		t.Fatal(err)
	}
	says("UNKNOWN", true)
	c.space = nil
	c.pass()
	says("OK", false)
}

// Today: an append that finds the disk full leaves half a frame. A restart takes writes again,
// in a journal of its own, but the torn one stays unknown, and so nothing is trimmed on this
// node until an operator repairs it.
func TestReviewFullDiskTearsTheJournal(t *testing.T) {
	sim, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	disk := &gcDisk{faultDisk: &faultDisk{Simulator: sim}}
	disk.inTrim.Store(true)
	stream := earlierJournal(id(41))
	journals := NewSharedJournals(disk, catchUpLimits)
	j, err := journals.Journal(t.Context(), stream)
	if err != nil {
		t.Fatal(err)
	}
	add := func() error {
		return j.Exclusive(t.Context(), func() error {
			_, err := j.Append(t.Context(), ownFrame(t, stream, j.Next()))
			return err
		})
	}
	for range 3 {
		if err := add(); err != nil {
			t.Fatal(err)
		}
	}
	full := func(op string) error {
		if op == "write" {
			return errNoSpaceLeft
		}
		return nil
	}
	disk.step.Store(&full)
	if err := add(); !errors.Is(err, errNoSpaceLeft) {
		t.Fatal(err)
	}
	disk.step.Store(nil)
	if err := add(); !errors.Is(err, errNoSpaceLeft) {
		t.Fatalf("room again without a restart: %v", err)
	}
	next := NewSharedJournals(disk, catchUpLimits)
	if _, err := next.Journal(t.Context(), earlierJournal(id(42))); err != nil {
		t.Fatalf("the next lifetime: %v", err)
	}
	a := record.NormalAuthority{Cluster: stream.Cluster, Volumes: []record.NormalVolume{{Volume: stream.Volume, Generation: stream.Generation, Configuration: stream.Configuration, Epoch: stream.Epoch}}}
	for range 2 {
		got, err := next.Earlier(t.Context(), a, stream.Origin, id(42))
		if err == nil || len(got) != 0 || !strings.Contains(err.Error(), stream.Journal.String()) {
			t.Fatalf("%d earlier journals, %v", len(got), err)
		}
	}
	// The three frames that were written are whole.
	for n := uint64(1); n <= 3; n++ {
		f, err := disk.Open(t.Context(), fmt.Sprintf("%s/s%020d.hfsn", segment.OriginDirectory(stream), n), os.O_RDONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		want := ownFrame(t, stream, n)
		got := make([]byte, len(want)+1)
		if k, _ := f.ReadAt(t.Context(), got, 0); string(got[:k]) != string(want) {
			t.Errorf("frame %d differs", n)
		}
		_ = f.Close()
	}
}
