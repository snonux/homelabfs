package normalnode

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Task 9d5, slice 6c0: the producer reads back what it published, does not sleep
// while the view fills up, and is heard of when it hangs.

// damage changes one byte in the middle of every file whose name contains part,
// except those in spared, and returns how many it changed.
func damage(t *testing.T, disk *vfs.Simulator, part string, spared map[string]string) (n int) {
	t.Helper()
	for name, data := range diskFiles(t, disk) {
		if _, spare := spared[name]; spare || !strings.Contains(name, part) || strings.HasSuffix(name, "/") {
			continue
		}
		f, err := disk.Open(t.Context(), name, os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		at := len(data) / 2
		if _, err := f.WriteAt(t.Context(), []byte{data[at] ^ 1}, int64(at)); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		n++
	}
	return n
}

// reports collects what a producer tells.
type reports struct {
	mu  sync.Mutex
	all []error
}

func (r *reports) add(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.all = append(r.all, err)
}

func (r *reports) list() []error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.all)
}

// observed is the producer's state.
func (p *checkpointer) observed() CheckpointObservation {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.obs
}

// A checkpoint that became damaged between its writing and its publication is
// published, but not proven: the pass fails, and so does each later one until a new
// slot makes a whole one.
func TestClientCheckpointProven(t *testing.T) {
	for i, part := range []string{"/artifact-", "/manifest-"} {
		t.Run(part, func(t *testing.T) {
			c := newClientWorld(t, 8700+uint64(i), time.Second)
			disk := newStoreDisk(t, vfs.Config{})
			p := c.producerAt(roleA, disk, 3)
			defer stopProducer(t, p)
			var told reports
			p.report = told.add
			for _, name := range []string{"one", "two", "three"} {
				c.writes(roleC, name)
			}
			damaged := 0
			step := func(op string) error {
				if strings.HasPrefix(op, "rename ") && strings.HasSuffix(op, "/CURRENT") && damaged == 0 {
					damaged = damage(t, disk.Simulator, part, nil)
				}
				return nil
			}
			// The first rename makes the empty store: nothing to damage yet.
			disk.step.Store(&step)
			if err := p.pass(t.Context()); !errors.Is(err, errNotProven) || !errors.Is(err, closurestore.ErrCorrupt) || damaged != 1 {
				t.Fatalf("%d files damaged: %v", damaged, err)
			}
			disk.step.Store(nil)
			files := diskFiles(t, disk)
			if err := p.pass(t.Context()); !errors.Is(err, errNotProven) {
				t.Fatalf("without a new slot: %v", err)
			}
			if o := p.observed(); o.ProvenCut != 0 || o.Published != 1 || len(told.list()) != 0 || !maps.Equal(files, diskFiles(t, disk)) {
				t.Fatalf("%+v, told %v", o, told.list())
			}
			c.writes(roleB, "four")
			last := uint64(4)
			if part == "/manifest-" { // the next one cannot be verified without it
				if err := p.pass(t.Context()); !errors.Is(err, errNotProven) || p.observed().Published != 2 {
					t.Fatalf("after a damaged manifest: %v", err)
				}
				c.writes(roleB, "five")
				last++
			}
			c.mustPass(p)
			c.provenAt(p, disk, last)
			if all := told.list(); len(all) != int(last)-3 || !errors.Is(all[0], errNotProven) || !strings.Contains(all[0].Error(), "slot 4") {
				t.Fatalf("told %v", all)
			}
		})
	}
}

// provenAt wants the checkpoint at serial to be current, proven and whole.
func (c *clientWorld) provenAt(p *checkpointer, disk *gcDisk, serial uint64) {
	c.t.Helper()
	current, ok, err := p.store.Current()
	if o := p.observed(); err != nil || !ok || o.ProvenCut != serial || o.Proven != current.Digest || o.Current != current.Digest {
		c.t.Fatalf("not proven at %d: %+v, %v", serial, o, err)
	}
	if err := p.closeStore(); err != nil { // the reader needs the directory
		c.t.Fatal(err)
	}
	if serials, err := c.r9Reader(disk.Simulator); len(serials) == 0 || serials[0] != serial {
		c.t.Fatalf("a reader finds %v, %v", serials, err)
	}
}

// The same at the first open of a lifetime. A whole one is proven there without a
// new checkpoint.
func TestClientCheckpointProvenAtTheOpen(t *testing.T) {
	c := newClientWorld(t, 8710, time.Second)
	disk := newStoreDisk(t, vfs.Config{})
	p := c.producerAt(roleA, disk, 1)
	c.writes(roleC, "one")
	c.mustPass(p)
	stopProducer(t, p)
	p = c.producerAt(roleA, disk, 1)
	c.mustPass(p)
	c.provenAt(p, disk, 1)
	stopProducer(t, p)
	if damage(t, disk.Simulator, "/artifact-", nil) != 1 {
		t.Fatal("no baseline")
	}
	p = c.producerAt(roleA, disk, 16)
	p.slots = 1
	if err := p.pass(t.Context()); !errors.Is(err, errNotProven) {
		t.Fatal(err)
	}
	c.writes(roleB, "two")
	c.mustPass(p)
	c.provenAt(p, disk, 2)
	stopProducer(t, p)
}

// pausesOf runs the loop on a clock of its own and returns the pauses before its
// passes, in intervals.
func pausesOf(t *testing.T, ends []func(p *checkpointer) error) (pauses []time.Duration) {
	synctest.Test(t, func(t *testing.T) {
		p, err := newClientCheckpointer(&Replication{roles: &roleState{}}, ClientCheckpoints{Backend: untouchable{}, Space: roomy}, nil, noPromise)
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		p.turn = func(context.Context) error {
			pauses = append(pauses, time.Since(start)/p.o.Interval)
			start = time.Now()
			return ends[min(len(pauses), len(ends))-1](p)
		}
		go p.runBeside(p.ctx, nil)
		time.Sleep(100 * p.o.Interval)
		if err := p.Close(); err != nil {
			t.Fatal(err)
		}
	})
	return pauses
}

// Only a failure that wrote something doubles the pause. One that did not ends it.
func TestClientCheckpointPauses(t *testing.T) {
	wrote := func(p *checkpointer) error { p.wrote = true; return errInjected }
	waited := func(*checkpointer) error { return errCutSlotOpen }
	good := func(p *checkpointer) error { p.wrote = true; return nil }
	got := pausesOf(t, []func(*checkpointer) error{waited, waited, waited, wrote, wrote, wrote, waited, wrote, good, waited})
	if want := []time.Duration{1, 1, 1, 1, 2, 4, 8, 1, 2, 1}; !slices.Equal(got[:len(want)], want) {
		t.Fatalf("pauses %v, want %v", got, want)
	}
}

// With twice the slots that make a checkpoint due, the loop does not wait for the
// end of its pause: here an hour. On a disk that stays broken each new slot gives
// one more try, not each look.
func TestClientCheckpointRoomEndsThePause(t *testing.T) {
	c := newClientWorld(t, 8720, time.Second)
	disk := newStoreDisk(t, vfs.Config{})
	p := c.producerAt(roleA, disk, 2)
	p.o.Interval = time.Hour
	for n := range 3 {
		c.writes(roleC, fmt.Sprint(n))
	}
	if p.roomLow() {
		t.Fatal("room is low after three slots")
	}
	c.writes(roleB, "four")
	if !p.roomLow() || p.roomLow() {
		t.Fatal("not once at four slots")
	}
	if c.producerAt(roleB, untouchable{}, 1).roomLow() {
		t.Fatal("B looks")
	}
	c.writes(roleB, "five")
	go p.runBeside(p.ctx, nil)
	c.until("a checkpoint within the pause", func() bool { return p.observed().ProvenCut == 5 })
	c.writes(roleB, "six")
	if p.roomLow() {
		t.Fatal("room is low right after a checkpoint")
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
}

// C is gone right after its acknowledged write, before A's copy had its last frame.
// Nothing is published over the gap, nothing is written, and the failure names C.
// It goes on when the frame is there.
func TestClientCheckpointLostOrigin(t *testing.T) {
	c := newClientWorld(t, 8730, time.Second)
	disk := newStoreDisk(t, vfs.Config{})
	p := c.producerAt(roleA, disk, 1)
	defer stopProducer(t, p)
	c.writes(roleC, "one")
	c.mustPass(p)
	c.writes(roleC, "two")
	c.net.settle()
	whole := diskFiles(t, c.disks[roleC])
	names, short := r9Frames(whole), maps.Clone(whole)
	delete(short, names[len(names)-1])
	c.r9CopyOfC(p, short)
	files := diskFiles(t, disk)
	for range 3 {
		p.wrote = false
		err := p.pass(t.Context())
		if err == nil || p.wrote || !strings.Contains(err.Error(), c.nodes[roleC].launch.Node.String()) {
			t.Fatalf("wrote %v: %v", p.wrote, err)
		}
	}
	if o := p.observed(); o.ProvenCut != 1 || !maps.Equal(files, diskFiles(t, disk)) {
		t.Fatalf("%+v", o)
	}
	c.r9CopyOfC(p, whole)
	c.mustPass(p)
	c.provenAt(p, disk, 2)
}

// A pass on a disk that hangs is reported while it hangs, once, and the end of it
// after that.
func TestClientCheckpointHangIsReported(t *testing.T) {
	c := newClientWorld(t, 8740, time.Second)
	disk := newStoreDisk(t, vfs.Config{})
	p := c.producerAt(roleA, disk, 1)
	p.limit = 30 * time.Millisecond
	c.writes(roleC, "one")
	release := make(chan struct{})
	free := sync.OnceFunc(func() { close(release) })
	defer free()
	hang := func(string) error { <-release; return nil }
	disk.step.Store(&hang)
	var told reports
	go p.runBeside(p.ctx, told.add)
	late := func() bool {
		return slices.ContainsFunc(told.list(), func(err error) bool { return errors.Is(err, errPassLate) })
	}
	c.until("the report", late)
	if o := p.observed(); o.Since.IsZero() || !errors.Is(o.Err, errPassLate) {
		t.Fatalf("%+v", o)
	}
	time.Sleep(3 * p.limit)
	if all := told.list(); !errors.Is(all[len(all)-1], errPassLate) || len(all) > 1 && errors.Is(all[len(all)-2], errPassLate) {
		t.Fatalf("told %v", all)
	}
	free()
	c.until("the end", func() bool { return p.observed().ProvenCut == 1 && p.observed().Err == nil })
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if all := told.list(); all[len(all)-1] != nil || !p.observed().Since.IsZero() {
		t.Fatalf("told %v", all)
	}
}

// After a rename whose outcome is unknown the current checkpoint is the store's.
func TestClientCheckpointCurrentAfterUncertainRename(t *testing.T) {
	c := newClientWorld(t, 8750, time.Second)
	disk := newStoreDisk(t, vfs.Config{})
	p := c.producerAt(roleA, disk, 1)
	defer stopProducer(t, p)
	c.writes(roleC, "one")
	c.mustPass(p)
	c.writes(roleC, "two")
	renamed := false
	step := func(op string) error {
		if strings.HasPrefix(op, "rename ") && strings.HasSuffix(op, "/CURRENT") {
			renamed = true
		} else if renamed && strings.HasPrefix(op, "syncdir ") {
			return errInjected
		}
		return nil
	}
	disk.step.Store(&step)
	err := p.pass(t.Context())
	disk.step.Store(nil)
	if o := p.observed(); !errors.Is(err, closurestore.ErrUncertain) || o.ProvenCut != 1 {
		t.Fatalf("%v, %+v", err, o)
	}
	c.mustPass(p)
	c.provenAt(p, disk, 2)
}

// CURRENT is read back too: with a damaged one the checkpoint is not proven, since the
// next lifetime could not open the store. The next slot writes it again. A proof that
// was stopped names no damage.
func TestClientCheckpointProvesThePointer(t *testing.T) {
	c := newClientWorld(t, 8760, time.Second)
	disk := newStoreDisk(t, vfs.Config{})
	p := c.producerAt(roleA, disk, 1)
	defer stopProducer(t, p)
	c.writes(roleC, "one")
	c.mustPass(p)
	stopped, cancel := context.WithCancel(t.Context())
	cancel()
	if err := p.prove(stopped, c.authority, p.store); !errors.Is(err, context.Canceled) || errors.Is(err, errNotProven) {
		t.Fatalf("a stopped proof: %v", err)
	}
	if damage(t, disk.Simulator, "/CURRENT", nil) != 1 {
		t.Fatal("no pointer")
	}
	if err := p.pass(t.Context()); !errors.Is(err, errNotProven) || !errors.Is(err, closurestore.ErrCorrupt) || p.observed().ProvenCut != 0 {
		t.Fatalf("%v, %+v", err, p.observed())
	}
	c.writes(roleC, "two")
	c.mustPass(p)
	c.provenAt(p, disk, 2)
}

// While the room is low a failed disk gets its next try after roomRetry, without a new
// slot. Another failure waits for the end of the pause.
func TestClientCheckpointRetryWhileTheRoomIsLow(t *testing.T) {
	c := newClientWorld(t, 8770, time.Second)
	p := c.producerAt(roleA, untouchable{}, 1)
	defer stopProducer(t, p)
	c.writes(roleC, "one")
	c.writes(roleC, "two")
	if !p.roomLow() {
		t.Fatal("the room is not low")
	}
	for _, failed := range []bool{true, false} {
		// After a failed disk only the retry can end the rest in time, however late it comes.
		pause := roomRetry + 2*roomPoll
		if failed {
			pause = time.Hour
		}
		p.diskFailed = failed
		start := time.Now()
		if !p.rest(t.Context(), pause) {
			t.Fatal("stopped")
		}
		if took := time.Since(start); took < roomRetry || (took < pause) != failed {
			t.Errorf("a failed disk %v: the next try after %v", failed, took)
		}
	}
}

// Tries for the same cut do not pile up manifests and baselines in the store.
func TestClientCheckpointRetriesLeaveOneManifest(t *testing.T) {
	c := newClientWorld(t, 8780, time.Second)
	disk := newStoreDisk(t, vfs.Config{})
	p := c.producerAt(roleA, disk, 1)
	defer stopProducer(t, p)
	c.writes(roleC, "one")
	c.mustPass(p)
	c.writes(roleC, "two")
	step := func(op string) error {
		if strings.HasPrefix(op, "rename ") && strings.HasSuffix(op, "/CURRENT") {
			return errInjected
		}
		return nil
	}
	disk.step.Store(&step)
	for range 4 {
		if err := p.pass(t.Context()); !errors.Is(err, errInjected) {
			t.Fatal(err)
		}
	}
	disk.step.Store(nil)
	files := map[string]int{}
	for name := range diskFiles(t, disk) {
		for _, part := range []string{"/manifest-", "/artifact-"} {
			if strings.Contains(name, part) {
				files[part]++
			}
		}
	}
	if files["/manifest-"] != 2 || files["/artifact-"] != 2 {
		t.Fatalf("after four tries for the second checkpoint: %v", files)
	}
	c.mustPass(p)
	c.provenAt(p, disk, 2)
}

// A pass that goes on hanging is told again every hour.
func TestClientCheckpointHangIsRepeated(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, err := newClientCheckpointer(&Replication{roles: &roleState{}}, ClientCheckpoints{Backend: untouchable{}, Space: roomy}, nil, noPromise)
		if err != nil {
			t.Fatal(err)
		}
		p.turn = func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
		var told reports
		go p.runBeside(p.ctx, told.add)
		time.Sleep(p.o.Interval + p.limit + 2*lateAgain + time.Minute)
		if err := p.Close(); err != nil {
			t.Fatal(err)
		}
		if all := told.list(); len(all) != 3 || !errors.Is(all[2], ErrCheckpointLate) {
			t.Fatalf("told %v", all)
		}
	})
}
