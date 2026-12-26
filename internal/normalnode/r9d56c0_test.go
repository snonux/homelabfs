package normalnode

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Independent review of task 9d5, slice 6c0: attacks on the proof of a published
// checkpoint and on the loop. See REVIEW-9d5-6c.md.

// r9Reads runs before each read-only open; an error is the open's.
type r9Reads struct {
	*gcDisk
	before func(name string) error
}

func (d r9Reads) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	if flag&(os.O_CREATE|os.O_WRONLY|os.O_RDWR) == 0 {
		if err := d.before(name); err != nil {
			return nil, err
		}
	}
	return d.gcDisk.Open(ctx, name, flag, mode)
}

func r9IsStoreFile(name string) bool {
	return strings.Contains(name, "/artifact-") || strings.Contains(name, "/manifest-")
}

// F1. One byte of one file changes between the write of the new checkpoint and its
// proof. A pass that calls the result proven must leave a store that a reader in
// the next lifetime can use.
func TestR9d56c0ProvenMeansReadable(t *testing.T) {
	for i, part := range []string{"/artifact-", "/manifest-", "/CURRENT"} {
		t.Run(part, func(t *testing.T) {
			c := newClientWorld(t, 61000+uint64(i), time.Second)
			disk := newStoreDisk(t, vfs.Config{})
			c.writes(roleC, "one")
			done := false
			p := c.producerAt(roleA, r9Reads{disk, func(name string) error {
				// The first read after the publication is that of the proof.
				if !done && r9IsStoreFile(name) {
					done = true
					if n := damage(t, disk.Simulator, part, nil); n != 1 {
						t.Errorf("%d files", n)
					}
				}
				return nil
			}}, 1)
			err := p.pass(t.Context())
			proven := p.observed().ProvenCut
			stopProducer(t, p)
			serials, readErr := c.r9Reader(disk.Simulator)
			t.Logf("the pass: %v, proven at %d; the next lifetime reads %v, %v", err, proven, serials, readErr)
			if !done || readErr == nil {
				t.Fatal("nothing was damaged")
			}
			if proven != 0 {
				t.Errorf("proven, but not readable: %v", readErr)
			}
		})
	}
}

// F2. A broken disk until the view is full, then it works again. No new slot can
// come any more, so nothing but the end of the pause brings the next try.
func TestR9d56c0FullViewWaitsForThePause(t *testing.T) {
	c := newClientWorld(t, 61100, 5*time.Second)
	disk := newStoreDisk(t, vfs.Config{})
	p := c.producerAt(roleA, disk, 16)
	p.o.Interval = time.Minute
	broken := func(string) error { return errInjected }
	disk.step.Store(&broken)
	go p.runBeside(p.ctx, nil)
	r, err := c.create(roleC, "file")
	if err != nil {
		t.Fatal(err)
	}
	made, err := r.Completion().Wait(t.Context())
	if err != nil || made.Code != fsapi.OK {
		t.Fatal(made.Code, err)
	}
	last := uint64(0)
	for n := range 100 { // small writes: the view is full before the volume
		r, err := c.dispatch([]int{roleB, roleC}[n%2], fsapi.Command{Operation: fsapi.Write, Object: made.Attr.Object, Data: []byte("x")})
		if err != nil {
			t.Fatal(err)
		}
		if code := c.code(r); code == fsapi.NoSpace {
			break
		} else if code != fsapi.OK {
			t.Fatal(code)
		}
		last = c.published()
		if last >= 60 { // let the loop see each of the last slots
			time.Sleep(1100 * time.Millisecond)
		}
	}
	c.until("the try for the last slot", func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.pressed == last && p.obs.Since.IsZero() && p.obs.Err != nil
	})
	before := p.observed()
	disk.step.Store(nil)
	// The try comes roomRetry after the last one and not at the end of the pause, which is at
	// least the interval. How long the pass then takes is the machine's affair.
	healed := time.Now()
	for time.Since(healed) < p.o.Interval*3/4 && p.observed().ProvenCut != last {
		time.Sleep(10 * time.Millisecond)
	}
	after := p.observed()
	t.Logf("full at %d after %d passes; %v after the disk healed: %d passes, proven at %d", last, before.Passes, time.Since(healed), after.Passes, after.ProvenCut)
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if after.ProvenCut != last {
		t.Errorf("the view is full, the disk works, and the producer sleeps for up to %v", p.o.Interval<<min(before.Passes, checkpointBackoff))
	}
}

// A store that takes every write and never reads one back. Without a new slot no
// try may write anything; with one, each try writes one checkpoint.
func TestR9d56c0NeverProven(t *testing.T) {
	c := newClientWorld(t, 61200, time.Second)
	disk := newStoreDisk(t, vfs.Config{})
	p := c.producerAt(roleA, r9Reads{disk, func(name string) error {
		if r9IsStoreFile(name) {
			return errInjected
		}
		return nil
	}}, 1)
	defer stopProducer(t, p)
	var told reports
	p.report = told.add
	bytesOf := func() (n int) {
		for _, data := range diskFiles(t, disk) {
			n += len(data)
		}
		return n
	}
	for n := range 12 {
		c.writes(roleC, fmt.Sprint(n))
		if err := p.pass(t.Context()); !errors.Is(err, errNotProven) {
			t.Fatal(err)
		}
		files := diskFiles(t, disk)
		for range 5 {
			p.wrote = false
			if err := p.pass(t.Context()); !errors.Is(err, errNotProven) || p.wrote {
				t.Fatalf("wrote %v: %v", p.wrote, err)
			}
		}
		if !maps.Equal(files, diskFiles(t, disk)) {
			t.Fatal("a try without a new slot changed the store")
		}
	}
	t.Logf("12 slots, 72 passes: %d checkpoints, %d bytes, %d extra lines", p.observed().Published, bytesOf(), len(told.list()))
	if p.observed().Published != 12 {
		t.Error("not one checkpoint for each slot")
	}
}

// The disk hangs in the read back. The clients go on, the hang is reported once,
// Close waits for it and ends when it does, and the authority's change waits too.
func TestR9d56c0HangInTheReadBack(t *testing.T) {
	c := newClientWorld(t, 61300, time.Second)
	disk := newStoreDisk(t, vfs.Config{})
	hung, release := make(chan struct{}), make(chan struct{})
	hangs, free := sync.OnceFunc(func() { close(hung) }), sync.OnceFunc(func() { close(release) })
	defer free()
	p := c.producerAt(roleA, r9Reads{disk, func(name string) error {
		if r9IsStoreFile(name) {
			hangs()
			<-release
		}
		return nil
	}}, 1)
	p.limit = 50 * time.Millisecond
	c.writes(roleC, "one")
	var told reports
	go p.runBeside(p.ctx, told.add)
	<-hung
	start := time.Now()
	for n := range 20 {
		c.writes([]int{roleB, roleC}[n%2], fmt.Sprint("beside ", n))
	}
	took := time.Since(start)
	c.until("the report", func() bool { return p.observed().Err != nil })
	closed := make(chan error, 1)
	go func() { closed <- p.Close() }()
	select {
	case err := <-closed:
		t.Fatalf("closed during the read: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	late := 0
	for _, err := range told.list() {
		if errors.Is(err, errPassLate) {
			late++
		}
	}
	free()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Close never ends")
	}
	t.Logf("20 writes beside the hang took %v; %d late reports", took, late)
	if late != 1 {
		t.Errorf("%d late reports", late)
	}
	if serials, err := c.r9Reader(disk.Simulator); err != nil || len(serials) != 1 {
		t.Fatalf("the store: %v, %v", serials, err)
	}
}

// Close at the very moment a pass becomes late, many times: no deadlock, and no
// report after Close returned.
func TestR9d56c0CloseAgainstTheLateReport(t *testing.T) {
	c := newClientWorld(t, 61400, time.Second)
	for n := range 100 {
		p := c.producerAt(roleA, untouchable{}, 1)
		p.limit = time.Millisecond
		p.turn = func(ctx context.Context) error {
			<-ctx.Done()
			time.Sleep(time.Duration(n%5) * 200 * time.Microsecond)
			return ctx.Err()
		}
		var closed atomic.Bool
		var after atomic.Int64
		go p.runBeside(p.ctx, func(error) {
			if closed.Load() {
				after.Add(1)
			}
		})
		time.Sleep(time.Duration(n%4) * time.Millisecond)
		done := make(chan struct{})
		go func() { _ = p.Close(); closed.Store(true); close(done) }()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("Close hangs")
		}
		time.Sleep(2 * time.Millisecond)
		if after.Load() != 0 {
			t.Fatalf("%d reports after Close", after.Load())
		}
	}
}

// What the proof costs with the largest claims that the view takes.
func TestR9d56c0ProofOfLargeClaims(t *testing.T) {
	c := newClientWorld(t, 61500, 5*time.Second)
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
	for n := range 60 {
		r, err := c.dispatch([]int{roleB, roleC}[n%2], fsapi.Command{Operation: fsapi.Write, Object: made.Attr.Object, Data: make([]byte, 12<<10)})
		if err != nil {
			t.Fatal(err)
		}
		if code := c.code(r); code != fsapi.OK {
			t.Fatal(code)
		}
	}
	start := time.Now()
	c.mustPass(p)
	pass := time.Since(start)
	current, _, err := p.store.Current()
	if err != nil {
		t.Fatal(err)
	}
	start = time.Now()
	allocated := testing.AllocsPerRun(1, func() {
		if err := readBack(t.Context(), c.authority, p.store, current.Digest); err != nil {
			t.Error(err)
		}
	})
	t.Logf("the pass %v; one proof %v of %d bytes, %.0f allocations", pass, time.Since(start)/2, current.Manifest.Baseline.Length, allocated)
}

var _ closurestore.Backend = r9Reads{}
