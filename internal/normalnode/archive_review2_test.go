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

// An empty small file system has room with the limits of the daemon and a permanent ledger:
// the review found that one of 4 GiB or less was always below the limit. The status names one
// that is too small even when it is empty.
func TestReviewSmallDisksHaveRoom(t *testing.T) {
	for _, c := range []struct {
		name  string
		total uint64
		limit uint64
		state string
	}{
		{"nothing for a checkpoint", 48 << 20, daemonLeast, "TOO_SMALL"},
		{"a volume of 64 MiB", 64 << 20, daemonLeast, "OK"},
		{"a volume's journals in the canary plan", 128 << 20, daemonLeast, "OK"},
		{"a journal tree of the canary plan", 1152 << 20, 1152 << 20 / 10, "OK"},
		{"a quota of 4 GiB", 4 << 30, 4 << 30 / 10, "OK"},
		{"the lab's data disk", 16 << 30, 16 << 30 / 10, "OK"},
		{"a large disk", 200 << 30, 16 << 30, "OK"},
	} {
		empty := func(context.Context) (vfs.Space, error) { return vfs.Space{Total: c.total, Free: c.total - 1<<20}, nil }
		if err := archiveRoom(t.Context(), empty, checkpointBytes(ledgerLimits(daemonLedger)), 0); errors.Is(err, ErrArchiveFull) != (c.state != "OK") {
			t.Errorf("%s: %v", c.name, err)
		}
		if got := adminArchiveRoom(t.Context(), empty, checkpointBytes(ledgerLimits(daemonLedger)), time.Now()); got.State != c.state || got.Limit != c.limit {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
}

// daemonLeast is the smallest limit of a daemon with all_origin_retirement: 57 MiB.
const daemonLeast = 4 * 14_876_672

// With retirement a disk below its limit ends the writes of the volume after the claims that
// the view has room for. Nothing that was acknowledged is lost, and one answer above the limit
// cures it. On a small disk, here of 128 MiB, the limit is small too: the review found that one
// of 4 GiB, though it was empty, ended the writes for good.
func TestReviewSmallDiskMakesRoom(t *testing.T) {
	w := newRetireWorld(t, 12010, 16)
	limit := archiveLimit(vfs.Space{Total: 128 << 20}, w.nodes[roleA].r.largestCheckpoint())
	free := limit - 1
	w.p.o.Space = func(context.Context) (vfs.Space, error) { return vfs.Space{Total: 128 << 20, Free: free}, nil }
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
	free = limit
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

// Today: TOO_SMALL says that only a larger file system helps. On ZFS the total is what this
// dataset holds plus what is free, so a pool that others filled looks the same, and room that
// they give back helps.
func TestReviewAFilledPoolIsCalledTooSmall(t *testing.T) {
	const own = 10 << 20
	state := func(free uint64) string {
		ask := func(context.Context) (vfs.Space, error) { return vfs.Space{Total: own + free, Free: free}, nil }
		return adminArchiveRoom(t.Context(), ask, daemonLeast/4, time.Now()).State
	}
	if a, b := state(40<<20), state(1<<30); a != "TOO_SMALL" || b != "OK" {
		t.Errorf("with a full pool %s, with room %s", a, b)
	}
}
