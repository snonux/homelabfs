package normalnode

// Second look of the durability review at the archive's limit (REVIEW-hb5-archive.md, "Second
// look"). A test whose comment says "today" describes what the review wants changed.

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Today: an empty file system of 4 GiB or less is always below the limit, so a capture is
// refused there for ever. The lab's pool of 16 GiB has room until 12 GiB are in use.
func TestReviewSmallDisksAreAlwaysFull(t *testing.T) {
	for _, c := range []struct {
		name  string
		total uint64
		full  bool
	}{{"a volume of 64 MiB", 64 << 20, true}, {"a journal tree of the canary plan", 1152 << 20, true}, {"a quota of 4 GiB", 4 << 30, true}, {"the lab's data disk", 16 << 30, false}} {
		empty := func(context.Context) (vfs.Space, error) { return vfs.Space{Total: c.total, Free: c.total - 1<<20}, nil }
		if err := archiveRoom(t.Context(), empty, 0); errors.Is(err, ErrArchiveFull) != c.full {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

// Today: with retirement such a disk ends the writes of the volume after the claims that the
// view has room for, though the checkpoint that would make room is far smaller than what is
// free. Nothing that was acknowledged is lost, and one answer above the limit cures it.
func TestReviewSmallDiskEndsTheWrites(t *testing.T) {
	w := newRetireWorld(t, 12010, 16)
	free := uint64(4<<30 - 1<<20)
	w.p.o.Space = func(context.Context) (vfs.Space, error) { return vfs.Space{Total: 4 << 30, Free: free}, nil }
	file, code := w.full()
	if code != fsapi.Unavailable {
		t.Fatal(code)
	}
	slots := w.published()
	for range 8 {
		if err := w.p.timed(t.Context()); !errors.Is(err, ErrArchiveFull) {
			t.Fatal(err)
		}
		w.refuses("on a small disk", file, fsapi.NoSpace)
	}
	if n := sizeOf(filesBelow(t, w.disk.Simulator, "closure-v3")); n > 4<<10 {
		t.Errorf("%d bytes written below the limit", n)
	}
	if got := w.done(roleC, fsapi.Command{Operation: fsapi.Read, Object: file, Size: 4}); string(got.Data) != "more" {
		t.Errorf("a read: %+v", got)
	}
	free = 4 << 30
	if err := w.p.timed(t.Context()); err != nil {
		t.Fatal(err)
	}
	size := sizeOf(filesBelow(t, w.disk.Simulator, "closure-v3"))
	t.Logf("%d slots, then full; the checkpoint that makes room takes %d bytes", slots, size)
	if size > 64<<20 {
		t.Errorf("a checkpoint of %d bytes", size)
	}
	if got := w.write(file); got != fsapi.OK {
		t.Errorf("with room: %v", got)
	}
}

// Today: the look for leftovers also runs where it cannot help. With less than the limit free
// no capture can be done, whatever is found, but every sealed instance is read.
func TestReviewLooksInVain(t *testing.T) {
	c := newCheckpointWorld(t)
	c.create("one", "two", "three", "four")
	c.space = func() (vfs.Space, error) { return vfs.Space{Total: roomTotal, Free: roomLimit - 1}, nil }
	reads := 0
	read := func(string) { reads++ }
	c.read.Store(&read)
	defer c.read.Store(nil)
	if err := c.p.pass(t.Context()); !errors.Is(err, ErrArchiveFull) {
		t.Fatal(err)
	}
	if reads == 0 {
		t.Error("nothing was read: the look has become smarter, turn this test around")
	}
}

// A change of the authority ends the look within one instance, and the next look does not
// begin again.
func TestReviewAChangeEndsTheLook(t *testing.T) {
	c := newCheckpointWorld(t)
	c.create("one", "two", "three", "four", "five", "six")
	c.space = func() (vfs.Space, error) { return vfs.Space{Total: roomTotal, Free: roomLimit}, nil }
	count := func(during func(n int)) (reads int, err error) {
		read := func(string) {
			reads++
			during(reads)
		}
		c.read.Store(&read)
		defer c.read.Store(nil)
		err = c.p.pass(t.Context())
		return reads, err
	}
	changed := make(chan error, 1)
	const at = 5
	first, err := count(func(n int) {
		if n != at {
			return
		}
		go func() {
			done, err := c.a.lease.change(context.Background())
			if err == nil {
				done()
			}
			changed <- err
		}()
		for c.a.lease.waiting() == 0 {
			time.Sleep(time.Millisecond)
		}
	})
	if !errors.Is(err, errAuthorityChange) {
		t.Fatalf("%d reads: %v", first, err)
	}
	if err := <-changed; err != nil {
		t.Fatal(err)
	}
	if first > at+3 { // an instance has three frames
		t.Errorf("%d reads, though a change waits since the read %d", first, at)
	}
	second, err := count(func(int) {})
	if !errors.Is(err, ErrArchiveFull) {
		t.Fatal(err)
	}
	third, _ := count(func(int) {})
	fresh := newCheckpointWorld(t)
	fresh.create("one", "two", "three", "four", "five", "six")
	fresh.space = c.space
	c = fresh
	whole, _ := count(func(int) {})
	if second >= whole || second == 0 || third != 0 {
		t.Errorf("%d reads, then %d, then %d; a whole look has %d", first, second, third, whole)
	}
}

// Today: a disk that does not say how much is free holds the authority lease. A change of the
// authority waits as long as its caller lets it and then fails. Clients go on.
func TestReviewHungRoomHoldsTheLease(t *testing.T) {
	c := newClientWorld(t, 12020, time.Second)
	p := c.producerAt(roleA, newStoreDisk(t, vfs.Config{}), 1)
	defer stopProducer(t, p)
	entered, answer := make(chan struct{}), make(chan struct{})
	p.o.Space = func(context.Context) (vfs.Space, error) {
		close(entered)
		<-answer
		return vfs.Space{Total: roomTotal, Free: roomTotal}, nil
	}
	c.writes(roleC, "one")
	ended := make(chan error, 1)
	go func() { ended <- p.pass(context.Background()) }()
	<-entered
	c.writes(roleB, "beside")
	lease := &c.nodes[roleA].r.lease
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := lease.change(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a change beside a hung question: %v", err)
	}
	close(answer)
	if err := <-ended; !errors.Is(err, errAuthorityChange) {
		t.Errorf("the pass: %v", err)
	}
	done, err := lease.change(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	done()
}

// Today: a leftover that is damaged stops every capture, with any amount of room. Nothing
// names it, so nothing would be lost if it were written again.
func TestReviewDamagedLeftoverStopsCaptures(t *testing.T) {
	c := newCheckpointWorld(t)
	c.create("one", "two", "three", "four")
	if err := c.p.leased(t.Context(), func(ctx context.Context) error {
		_, err := c.p.prepare(ctx, c.in.Authority, c.in.Generation, holdCheckpoint)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for name := range filesBelow(t, c.disk.Simulator, "closure-v3") {
		if strings.Contains(name, "/artifact-") {
			f, err := c.disk.Simulator.Open(t.Context(), name, os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.WriteAt(t.Context(), []byte{0xff}, 150); err != nil {
				t.Fatal(err)
			}
			if err := errors.Join(f.Sync(t.Context()), f.Close()); err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	for range 2 {
		c.producer()
		if err := c.p.pass(t.Context()); !errors.Is(err, closurestore.ErrCorrupt) {
			t.Fatalf("%v: if the damaged leftover was written again, turn this test around", err)
		}
	}
}

// What the proposal for a full disk must not allow: an own frame that failed in the spool may
// have been sent before (origin.place lets a send overlap the sync). The journal stays open,
// and the next writer, a receiver checkpoint or a trim, puts another frame at that number.
func TestReviewSpooledFailureLeavesTheNumberFree(t *testing.T) {
	sim, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	disk := &gcDisk{faultDisk: &faultDisk{Simulator: sim}}
	disk.inTrim.Store(true)
	stream := earlierJournal(id(51))
	j, err := NewSharedJournals(disk, catchUpLimits).Journal(t.Context(), stream)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := j.Append(t.Context(), ownFrame(t, stream, 1)); err != nil {
		t.Fatal(err)
	}
	full := func(op string) error {
		if op == "write" {
			return errNoSpaceLeft
		}
		return nil
	}
	disk.step.Store(&full)
	sent := ownFrame(t, stream, 2)
	if _, err := j.AppendSpooled(t.Context(), sent, "tmp-one"); !errors.Is(err, errNoSpaceLeft) || !errors.Is(err, segment.ErrNotPublished) {
		t.Fatal(err)
	}
	disk.step.Store(nil)
	other := ownFrameOf(t, stream, 2, record.Launch{Node: stream.Origin, Incarnation: id(97)})
	ref, err := j.Append(t.Context(), other)
	if err != nil || ref.Sequence != 2 {
		t.Fatalf("%+v %v: the stream ended with the failure, turn this test around", ref, err)
	}
}

// Each artifact asks for its own size, not only for the limit: one byte less, and it is not
// written, though the whole had room a moment before.
func TestReviewAnArtifactAsksForItsSize(t *testing.T) {
	c := newCheckpointWorld(t)
	c.create("one", "two", "three", "four")
	asked := 0
	c.space = func() (vfs.Space, error) {
		if asked++; asked == 1 {
			return vfs.Space{Total: roomTotal, Free: roomTotal}, nil
		}
		return vfs.Space{Total: roomTotal, Free: roomLimit + 1}, nil
	}
	if err := c.p.pass(t.Context()); !errors.Is(err, ErrArchiveFull) || asked != 2 {
		t.Fatalf("asked %d times: %v", asked, err)
	}
	for name := range filesBelow(t, c.disk.Simulator, "closure-v3") {
		if strings.Contains(name, "/artifact-") {
			t.Errorf("%s was written", name)
		}
	}
}

// The pass that finds the leftovers is the one that goes on, not the next.
func TestReviewTheLookHelpsAtOnce(t *testing.T) {
	c := newCheckpointWorld(t)
	c.create("one", "two", "three", "four")
	if err := c.p.leased(t.Context(), func(ctx context.Context) error {
		_, err := c.p.prepare(ctx, c.in.Authority, c.in.Generation, holdCheckpoint)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	c.producer()
	c.space = func() (vfs.Space, error) { return vfs.Space{Total: roomTotal, Free: roomLimit}, nil }
	c.pass()
	if _, ok := c.current("at once"); !ok {
		t.Error("no checkpoint")
	}
}
