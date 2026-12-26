package normalnode

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	ckpt "git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Independent review of task 9d5, slice 6b: attacks on the checkpoint producer
// beside the client path. See REVIEW-9d5-6b.md.

// r9Reader reads the newest checkpoint on disk as a later slice would, and every
// one before it: it says what is wrong instead of failing the test.
func (c *clientWorld) r9Reader(disk *vfs.Simulator) (serials []uint64, err error) {
	ctx := c.t.Context()
	s, err := closurestore.Open(ctx, unlocked{disk}, c.authority.Cluster, c.authority.Closure)
	if err != nil {
		return nil, err
	}
	at, ok, err := s.Current()
	for ok && err == nil {
		in := ckpt.Inputs{Authority: c.authority}
		var before closurestore.Checkpoint
		if ok = at.Manifest.Predecessor != nil; ok {
			if before, err = s.Checkpoint(ctx, *at.Manifest.Predecessor); err != nil {
				return serials, err
			}
			in.Predecessor = &before.Manifest
		}
		m, err := ckpt.VerifyObject(at.Object, at.Digest, in)
		if err != nil {
			return serials, err
		}
		raw, err := s.Get(ctx, m.Baseline)
		if err != nil {
			return serials, err
		}
		b, err := baseline.Decode(m, raw)
		if err != nil {
			return serials, err
		}
		if b.Ranged() { // version 2 keeps its claims in artifacts of their own
			if _, _, err := readClaims(ctx, s, b); err != nil {
				return serials, err
			}
		}
		serials, at = append(serials, m.Cut.Slot.Serial), before
	}
	return serials, err
}

// r9Frames are the frame files of a disk, in the order of their names.
func r9Frames(files map[string]string) []string {
	return slices.Sorted(maps.Keys(maps.Collect(func(yield func(string, bool) bool) {
		for name := range files {
			if strings.HasSuffix(name, ".hfsn") && !yield(name, true) {
				return
			}
		}
	})))
}

// r9CopyOfC makes A's copy of C's stream what files hold.
func (c *clientWorld) r9CopyOfC(p *checkpointer, files map[string]string) {
	p.o.Streams = func(ctx context.Context, a record.NormalAuthority) ([]CheckpointStream, error) {
		out, err := c.copies(ctx, a)
		if err != nil {
			return nil, err
		}
		out[1].Source, err = segment.OpenRollingOriginSource(ctx, diskWith(c.t, files), out[1].Stream, segment.OriginLimits{})
		return out, err
	}
}

// Q1. A's copy of C ends after any number of frames, or lacks one in the middle.
// Either nothing is published, or every slot is listed with all its frames, the
// result included: no slot whose acknowledged result A's disk cannot show.
func TestR9d56bCopyCutAtEveryFrame(t *testing.T) {
	c := newClientWorld(t, 60100, time.Second)
	c.writes(roleC, "one")
	c.writes(roleB, "two")
	c.writes(roleC, "three")
	c.net.settle()
	whole := diskFiles(t, c.disks[roleC])
	names := r9Frames(whole)
	refused, published := 0, 0
	try := func(what string, files map[string]string) {
		disk := newStoreDisk(t, vfs.Config{})
		p := c.producerAt(roleA, disk, 1)
		p.copyWait = 5 * time.Millisecond
		c.r9CopyOfC(p, files)
		err := p.pass(t.Context())
		stopProducer(t, p)
		if err != nil {
			refused++
			if serials, readErr := c.r9Reader(disk.Simulator); len(serials) != 0 || readErr != nil {
				t.Fatalf("%s: refused with %v, but the disk has %v, %v", what, err, serials, readErr)
			}
			return
		}
		published++
		k := c.chain(disk.Simulator)[0]
		c.holds(k, c.claims())
		if k.serial() != 3 || len(k.manifest.Slots) != 3 {
			t.Fatalf("%s: a checkpoint at %d with %d slots", what, k.serial(), len(k.manifest.Slots))
		}
		for _, s := range k.manifest.Slots {
			if s.Result == nil {
				t.Errorf("%s: slot %d is listed without its result", what, s.Serial)
			}
		}
	}
	try("whole", whole)
	for n := 1; n <= len(names); n++ {
		files := maps.Clone(whole)
		for _, name := range names[len(names)-n:] {
			delete(files, name)
		}
		try(fmt.Sprintf("%d of %d frames", len(names)-n, len(names)), files)
		files = maps.Clone(whole)
		delete(files, names[n-1])
		if n < len(names) {
			try(fmt.Sprintf("without frame %d", n), files)
		}
	}
	t.Logf("%d frames: %d refused, %d published", len(names), refused, published)
	if published == 0 || refused == 0 {
		t.Fatal("the attack met only one outcome")
	}
}

// r9Other is another authority over the same volume.
func (c *clientWorld) r9Other() record.NormalAuthority {
	a := c.authority
	a.Volumes = slices.Clone(a.Volumes)
	a.Volumes[0].Epoch++
	return a
}

// r9Seen tells when a pass looks at the copy.
type r9Seen struct {
	CheckpointSource
	seen func()
}

func (s r9Seen) Instances() []segment.OriginInstance {
	s.seen()
	return s.CheckpointSource.Instances()
}

// Q1 and Q2. Another authority comes while the pass waits, with its cut in
// memory, for A's copy: the pass ends at once, says why and publishes nothing.
func TestR9d56bNewAuthorityInTheWait(t *testing.T) {
	c := newClientWorld(t, 60200, time.Second)
	disk := newStoreDisk(t, vfs.Config{})
	p := c.producerAt(roleA, disk, 1)
	defer stopProducer(t, p)
	p.copyWait = 30 * time.Second
	c.writes(roleC, "one")
	c.net.settle()
	files := diskFiles(t, c.disks[roleC])
	names := r9Frames(files)
	delete(files, names[len(names)-1])
	c.r9CopyOfC(p, files)
	short := p.o.Streams
	waits := make(chan struct{})
	var looks atomic.Int64
	p.o.Streams = func(ctx context.Context, a record.NormalAuthority) ([]CheckpointStream, error) {
		out, err := short(ctx, a)
		if err == nil {
			out[1].Source = r9Seen{out[1].Source, func() {
				if looks.Add(1) == 3 {
					close(waits)
				}
			}}
		}
		return out, err
	}
	passed := make(chan error, 1)
	go func() { passed <- p.pass(t.Context()) }()
	<-waits
	start := time.Now()
	installed := c.nodes[roleA].r.Install(c.r9Other())
	took := time.Since(start)
	err := <-passed
	t.Logf("the install took %v and ended with %v; the pass: %v", took, installed, err)
	if !errors.Is(err, errAuthorityChange) || took > 5*time.Second {
		t.Fatal("the pass did not give way")
	}
	if serials, err := c.r9Reader(disk.Simulator); len(serials) != 0 || err != nil {
		t.Fatalf("published %v, %v", serials, err)
	}
}

// Q1. The other authority asks right when the pointer is renamed, after the last
// question. It waits; what is published is the whole old state.
func TestR9d56bNewAuthorityAtTheRename(t *testing.T) {
	c := newClientWorld(t, 60300, time.Second)
	disk := newStoreDisk(t, vfs.Config{})
	p := c.producerAt(roleA, disk, 1)
	defer stopProducer(t, p)
	c.writes(roleC, "one")
	c.mustPass(p)
	c.writes(roleB, "two")
	a := c.nodes[roleA].r
	installed := make(chan error, 1)
	once := new(sync.Once)
	step := func(op string) error {
		if strings.HasPrefix(op, "rename ") && strings.HasSuffix(op, "/CURRENT") {
			once.Do(func() {
				go func() { installed <- a.Install(c.r9Other()) }()
				for a.lease.waiting() == 0 {
					time.Sleep(time.Millisecond)
				}
			})
		}
		return nil
	}
	disk.step.Store(&step)
	ledger := c.claims()
	err := p.pass(t.Context())
	disk.step.Store(nil)
	t.Logf("the pass: %v; the install: %v", err, <-installed)
	chain := c.chain(disk.Simulator)
	if len(chain) != 2 || chain[0].serial() != 2 {
		t.Fatalf("%d checkpoints", len(chain))
	}
	for _, k := range chain {
		c.holds(k, ledger)
	}
	files := diskFiles(t, disk)
	// The failed install left no authority: this node has nothing to do.
	c.mustPass(p)
	if !maps.Equal(files, diskFiles(t, disk)) {
		t.Fatal("a pass without an authority changed the store")
	}
}

// Q4. One changed byte anywhere in the store, or one missing file, is found by a
// reader that verifies all of it.
func TestR9d56bEveryChangedByteIsFound(t *testing.T) {
	c := newClientWorld(t, 60400, time.Second)
	disk := newStoreDisk(t, vfs.Config{})
	p := c.producerAt(roleA, disk, 1)
	c.writes(roleC, "one")
	c.mustPass(p)
	c.writes(roleB, "two")
	c.mustPass(p)
	stopProducer(t, p)
	whole := diskFiles(t, disk)
	tries := 0
	for name, data := range whole {
		if strings.HasSuffix(name, "/") {
			continue
		}
		files := maps.Clone(whole)
		delete(files, name)
		if serials, err := c.r9Reader(diskWith(t, files)); err == nil {
			t.Errorf("%s is missing: read %v", name, serials)
		}
		for at := 0; at < len(data); at += max(1, len(data)/40) {
			raw := []byte(data)
			raw[at] ^= 0x10
			files[name] = string(raw)
			if serials, err := c.r9Reader(diskWith(t, files)); err == nil {
				t.Errorf("%s, byte %d of %d: read %v", name, at, len(data), serials)
			}
			tries++
		}
	}
	t.Logf("%d changed bytes in %d entries", tries, len(whole))
}

// Q4, for 6c. The producer opens a store whose newest baseline has a changed byte
// of the right length without a word: only a reader of the bytes finds it. Once
// claims were retired on such a checkpoint, no later one can ever be published.
func TestR9d56bDamagedBaselineAfterARetirement(t *testing.T) {
	c := newClientWorld(t, 60500, time.Second)
	disk := newStoreDisk(t, vfs.Config{})
	p := c.producerAt(roleA, disk, 1)
	c.writes(roleC, "one")
	c.writes(roleC, "two")
	c.mustPass(p)
	stopProducer(t, p)
	files := diskFiles(t, disk)
	for name, data := range files {
		if strings.Contains(name, "/artifact-") {
			raw := []byte(data)
			raw[len(raw)/2] ^= 1
			files[name] = string(raw)
		}
	}
	for _, retired := range []bool{false, true} {
		bad := &gcDisk{faultDisk: &faultDisk{Simulator: diskWith(t, files)}}
		p := c.producerAt(roleA, bad, 1)
		if retired {
			c.retire(1, 2)
		}
		c.writes(roleB, fmt.Sprint("next ", retired))
		err := p.pass(t.Context())
		t.Logf("retired %v: %v", retired, err)
		if retired != errors.Is(err, closurestore.ErrCorrupt) {
			t.Errorf("retired %v: %v", retired, err)
		}
		stopProducer(t, p)
	}
}

// Q2 and Q3. Many readers and two writers never pause. With the bounds of the
// daemon every pass still finds its cut, and no call fails.
func TestR9d56bBusyClientsLeaveACut(t *testing.T) {
	c := newClientWorld(t, 60600, 5*time.Second)
	disk := newStoreDisk(t, vfs.Config{})
	p := c.producerAt(roleA, disk, 1)
	defer stopProducer(t, p)
	r, err := c.create(roleC, "file")
	if err != nil {
		t.Fatal(err)
	}
	made, err := r.Completion().Wait(t.Context())
	if err != nil || made.Code != fsapi.OK {
		t.Fatal(made.Code, err)
	}
	file := made.Attr.Object
	var stop atomic.Bool
	var reads, writes atomic.Int64
	var clients sync.WaitGroup
	call := func(node int, command fsapi.Command) {
		r, err := c.dispatch(node, command)
		if err != nil {
			t.Errorf("node %d: %v", node, err)
			stop.Store(true)
			return
		}
		if out, err := r.Completion().Wait(t.Context()); err != nil || out.Code != fsapi.OK {
			t.Errorf("node %d, operation %d: %v, %v", node, command.Operation, out.Code, err)
			stop.Store(true)
		}
	}
	for _, node := range []int{roleB, roleC} {
		for range 3 {
			clients.Go(func() {
				for !stop.Load() {
					call(node, fsapi.Command{Operation: fsapi.Read, Object: file, Size: 64})
					reads.Add(1)
				}
			})
		}
		clients.Go(func() {
			for n := range 25 {
				call(node, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte(fmt.Sprint(node, " ", n))})
				writes.Add(1)
			}
		})
	}
	passes := 0
	var longest time.Duration
	for writes.Load() < 50 && !stop.Load() {
		start := time.Now()
		if err := p.pass(t.Context()); err != nil {
			t.Errorf("pass %d: %v", passes, err)
			break
		}
		longest, passes = max(longest, time.Since(start)), passes+1
	}
	stop.Store(true)
	clients.Wait()
	c.mustPass(p)
	chain := c.chain(disk.Simulator)
	for _, k := range chain {
		c.holds(k, c.claims())
	}
	t.Logf("%d reads, %d writes, %d passes, the longest %v, %d checkpoints", reads.Load(), writes.Load(), passes, longest, len(chain))
	if chain[0].serial() != 51 {
		t.Fatalf("the last checkpoint is at %d", chain[0].serial())
	}
}

// Q3. How long A's stream is locked, and how large a checkpoint gets, when the
// claims are as large as this view takes them.
func TestR9d56bLargeClaims(t *testing.T) {
	c := newClientWorld(t, 60700, 5*time.Second)
	disk := newStoreDisk(t, vfs.Config{})
	p := c.producerAt(roleA, disk, 1)
	defer stopProducer(t, p)
	r, err := c.create(roleC, "file")
	if err != nil {
		t.Fatal(err)
	}
	made, err := r.Completion().Wait(t.Context())
	if err != nil || made.Code != fsapi.OK {
		t.Fatal(made.Code, err)
	}
	n := 1
	for ; n < 100; n++ {
		r, err := c.dispatch([]int{roleB, roleC}[n%2], fsapi.Command{Operation: fsapi.Write, Object: made.Attr.Object, Data: make([]byte, 12<<10)})
		if err != nil {
			t.Fatal(err)
		}
		if code := c.code(r); code == fsapi.NoSpace {
			break
		} else if code != fsapi.OK {
			t.Fatalf("write %d: %v", n, code)
		}
	}
	// The quickest of five: what the look costs is in each of them, what else the machine did is not.
	look := time.Hour
	for range 5 {
		w := &cutWish{authority: c.authority, taken: make(chan clientCut, 1)}
		c.machine(func(cl *closure) {
			start := time.Now()
			if err := w.take(t.Context(), cl); err != nil {
				t.Error(err)
			}
			look = min(look, time.Since(start))
		})
	}
	start := time.Now()
	c.mustPass(p)
	size := 0
	for _, data := range diskFiles(t, disk) {
		size += len(data)
	}
	t.Logf("%d slots of 12 KiB: the look took %v, the pass %v, the store has %d bytes", n, look, time.Since(start), size)
	if look > time.Second {
		t.Fatal("the stream was locked for more than a second")
	}
}

// Q2. A disk that failed at the pointer leaves the outcome unknown. If the new
// checkpoint is there after all, the next pass is content with it, but the
// observation goes on naming the one before.
func TestR9d56bObservationAfterAnUncertainRename(t *testing.T) {
	c := newClientWorld(t, 60800, time.Second)
	disk := newStoreDisk(t, vfs.Config{})
	p := c.producerAt(roleA, disk, 1)
	defer stopProducer(t, p)
	c.writes(roleC, "one")
	c.mustPass(p)
	before := p.obs.Current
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
	if !errors.Is(err, closurestore.ErrUncertain) {
		t.Fatal(err)
	}
	c.mustPass(p)
	current, ok, err := p.store.Current()
	if !ok || err != nil || current.Manifest.Cut.Slot.Serial != 2 {
		t.Fatal(current.Manifest.Cut.Slot.Serial, ok, err)
	}
	t.Logf("published %d; the observation names the current one: %v, the one before: %v", p.obs.Published, p.obs.Current == current.Digest, p.obs.Current == before)
}
