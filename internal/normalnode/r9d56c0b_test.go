package normalnode

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Independent review of task 9d5, slice 6c0, round 2. See REVIEW-9d5-6c.md.

// The room is low and each rename fails: the loop now tries every few seconds, for
// as long as that lasts. What do its tries leave on the disk, which is A's journal
// disk too?
func TestR9d56c0RetriesLeaveNoSpools(t *testing.T) {
	c := newClientWorld(t, 61600, 5*time.Second)
	disk := newStoreDisk(t, vfs.Config{})
	p := c.producerAt(roleA, disk, 1)
	p.o.Interval = time.Second
	c.writes(roleC, "one")
	c.mustPass(p)
	c.writes(roleC, "two")
	c.writes(roleC, "three")
	broken := func(op string) error {
		if strings.HasPrefix(op, "rename ") {
			return errInjected
		}
		return nil
	}
	disk.step.Store(&broken)
	before, passes := len(diskFiles(t, disk)), p.observed().Passes
	go p.runBeside(p.ctx, nil)
	time.Sleep(12 * time.Second)
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	spools, size := 0, 0
	for name, data := range diskFiles(t, disk) {
		if strings.Contains(name, "/tmp-") {
			spools++
			size += len(data)
		}
	}
	t.Logf("12 s without a new slot: %d passes, %d files before, %d spools of %d bytes left", p.observed().Passes-passes, before, spools, size)
	if spools > 1 {
		t.Error("each try leaves one more file, and nothing removes them")
	}
}

// The design's cure for a damaged checkpoint at the last slot of a full view (6c5):
// a second checkpoint at the same cut with a new ID. The baseline has no ID in it, so
// its bytes and its name are those of the damaged file.
func TestR9d56c5SameCutMeetsTheDamagedFile(t *testing.T) {
	c := newClientWorld(t, 61700, time.Second)
	disk := newStoreDisk(t, vfs.Config{})
	p := c.producerAt(roleA, disk, 1)
	defer stopProducer(t, p)
	c.writes(roleC, "one")
	c.mustPass(p)
	current, _, err := p.store.Current()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := p.store.Get(t.Context(), current.Manifest.Baseline)
	if err != nil {
		t.Fatal(err)
	}
	if damage(t, disk.Simulator, "/artifact-", nil) != 1 {
		t.Fatal("no baseline")
	}
	_, err = p.store.Put(t.Context(), raw)
	t.Logf("the same baseline again: %v", err)
	if !errors.Is(err, closurestore.ErrCorrupt) {
		t.Fatal("the store replaced it: the finding is wrong")
	}
}

// B and C write while the store's disk fails in each pass, with the room low and
// with the disk whole. The retries must not be felt in a write.
func TestR9d56c0WritesBesideRetries(t *testing.T) {
	run := func(seed uint64, broken bool) (median, worst time.Duration, passes uint64) {
		c := newClientWorld(t, seed, 5*time.Second)
		disk := newStoreDisk(t, vfs.Config{})
		p := c.producerAt(roleA, disk, 1)
		p.o.Interval = time.Second
		if broken {
			step := func(string) error { return errInjected }
			disk.step.Store(&step)
		}
		r, err := c.create(roleC, "file")
		if err != nil {
			t.Fatal(err)
		}
		made, err := r.Completion().Wait(t.Context())
		if err != nil || made.Code != fsapi.OK {
			t.Fatal(made.Code, err)
		}
		go p.runBeside(p.ctx, nil)
		var took []time.Duration
		for n := range 40 {
			start := time.Now()
			r, err := c.dispatch([]int{roleB, roleC}[n%2], fsapi.Command{Operation: fsapi.Write, Object: made.Attr.Object, Data: []byte(fmt.Sprint(n))})
			if err != nil {
				t.Fatal(err)
			}
			if code := c.code(r); code != fsapi.OK {
				t.Fatalf("write %d: %v", n, code)
			}
			took = append(took, time.Since(start))
			time.Sleep(100 * time.Millisecond)
		}
		passes = uint64(p.observed().Passes)
		if err := p.Close(); err != nil {
			t.Fatal(err)
		}
		slices.Sort(took)
		return took[len(took)/2], took[len(took)-1], passes
	}
	median, worst, passes := run(61800, false)
	t.Logf("the disk whole: median %v, worst %v, %d passes", median, worst, passes)
	median, worst, passes = run(61801, true)
	t.Logf("the disk broken: median %v, worst %v, %d passes", median, worst, passes)
	if passes < 2 || worst > time.Second {
		t.Error("not beside retries, or the writes feel them")
	}
}
