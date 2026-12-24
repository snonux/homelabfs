package storage

import (
	"os"
	"strconv"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// truncateWaitMiB is the size of the truncated file, and whether this is a measurement.
// HFS_TRUNCATE_WAIT_MIB asks for one: 64 is the byte budget of the first canary
// (docs/design/Canary-plan.md, CN1). It takes thousands of synced writes; without it the test
// shows only that the wait ends, with a small file and small layers.
func truncateWaitMiB(t *testing.T) (mib int, measure bool) {
	v := os.Getenv("HFS_TRUNCATE_WAIT_MIB")
	if v == "" {
		return 2, false
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		t.Fatalf("HFS_TRUNCATE_WAIT_MIB=%q", v)
	}
	return n, true
}

// TestTruncateAtTheHardLimit (Storage-core 8, point 6b): a commit holds the truncate to zero of
// a large file and is full besides; the writes after it fill the next layer to its hard limit.
// Without a measurement the commit is held until a write waits, which shows that the wait ends.
// A measurement holds nothing: it logs the time of the truncate, of the whole commit, which no
// wait can exceed, and of the longest write meanwhile, with and without the truncate. The test sets no limit of
// time, since that depends on the machine: over 1 s at the size of a canary is a finding, for
// a person who reads the numbers.
func TestTruncateAtTheHardLimit(t *testing.T) {
	size, measure := truncateWaitMiB(t)
	for _, truncated := range []bool{false, true} {
		t.Run("truncate "+strconv.FormatBool(truncated), func(t *testing.T) {
			f := fixtureFor(t, "os")
			f.config.Reuse = true // as the daemon has it: a commit then syncs the payloads too
			f.reopen(f.image())
			if !measure {
				f.store.mu.Lock()
				f.store.cat.trigger = trigger{size: 1 << 30, keys: 128, dirty: time.Hour}
				f.store.mu.Unlock()
			}
			large, small := objectID(500), objectID(501)
			applyOnce(t, f, f.create("large", fsapi.Regular, large))
			applyOnce(t, f, f.create("small", fsapi.Regular, small))
			chunk := make([]byte, 1<<20)
			for i := range chunk {
				chunk[i] = byte(i*7 + i>>8)
			}
			for i := range size {
				applyOnce(t, f, f.write(large, int64(i)<<20, chunk))
			}
			commitAll(t, f)
			r := writeBesideFullCommit(t, f, truncated, !measure, large, small)
			if got := f.get(large).Attr.Size; truncated != (got == 0) {
				t.Fatalf("size %d", got)
			}
			if !measure {
				if r.waits == 0 {
					t.Fatal("no write waited at the hard limit")
				}
				return // the times mean nothing, since the commit was held
			}
			t.Logf("%d MiB, truncate %v: the truncate itself %v, the commit %v, the longest of %d writes beside it %v, %d reached the hard limit",
				size, truncated, r.truncate, r.commit, r.writes, r.longest, r.waits)
		})
	}
}

type fullCommit struct {
	truncate, commit, longest time.Duration
	writes, waits             int
}

// writeBesideFullCommit fills one layer to its hard limit, with the truncate first in it, while
// the commit before it is held. Then it cuts the full layer and writes until its commit ends.
// With hold that commit does not end before a write waits. The commits are held before their
// index transaction: a write to a new block group needs one of its own (writeGroups), so within
// it the write would wait there and never reach the limit.
func writeBesideFullCommit(t *testing.T, f *fixture, truncate, hold bool, large, small fsapi.ObjectID) (r fullCommit) {
	before := newGate("commit-tail-covered")
	setHook(f.store, before.hook)
	applyOnce(t, f, f.write(small, 0, []byte("x")))
	f.store.RequestCut()
	applyOnce(t, f, f.write(small, 0, []byte("y")))
	within(t, before.reached, "the commit before")
	if truncate {
		op := f.truncate(large, 0)
		start := time.Now()
		applyOnce(t, f, op)
		r.truncate = time.Since(start)
	}
	fillLayer(t, f, small)
	ended := pendingJob(f)
	waited := make(chan struct{})
	// Only the worker, which is this goroutine, calls "cut" and "hard-limit-wait".
	var cut time.Time
	setHook(f.store, func(name string) {
		switch {
		case name == "cut":
			cut = time.Now()
		case name == "hard-limit-wait":
			if r.waits++; r.waits == 1 {
				close(waited)
			}
		case name == "commit-tail-covered" && hold:
			<-waited
		}
	})
	close(before.open)
	within(t, ended, "the end of the commit before")
	applyOnce(t, f, f.write(small, 0, []byte("z"))) // cuts the full layer
	if cut.IsZero() {
		t.Fatal("the full layer was not cut")
	}
	end := make(chan time.Time, 1)
	if job := pendingJob(f); job != nil {
		go func() { <-job; end <- time.Now() }()
	} else {
		end <- time.Now()
	}
	piece := make([]byte, 64<<10)
	for began := cut; ; r.writes++ {
		select {
		case at := <-end:
			r.commit = at.Sub(began)
			return r
		default:
		}
		op := f.write(small, int64(r.writes%128)<<16, piece)
		start := time.Now()
		applyOnce(t, f, op)
		r.longest = max(r.longest, time.Since(start))
	}
}

// pendingJob is closed when the commit that runs now has ended; nil if none runs.
func pendingJob(f *fixture) <-chan struct{} {
	f.store.mu.Lock()
	defer f.store.mu.Unlock()
	if f.store.cat.job == nil {
		return nil
	}
	return f.store.cat.job.done
}

// fillLayer brings the current layer to its hard limit behind a commit that is held: at first
// 32 MiB of payload in pieces of 64 KiB, the most that an interval may leave to the commit
// (Storage-core 8, point 3), then changes of a mode, which sync nothing and so are quick.
func fillLayer(t *testing.T, f *fixture, id fsapi.ObjectID) {
	t.Helper()
	piece := make([]byte, 64<<10)
	for i := 0; ; i++ {
		f.store.mu.Lock()
		full := f.store.cat.job != nil && f.store.cat.atHardLimit()
		f.store.mu.Unlock()
		if full {
			return
		}
		if i < 512 {
			piece[0], piece[1] = byte(i), byte(i>>8)
			applyOnce(t, f, f.write(id, int64(i%128)<<16, piece))
		} else {
			applyOnce(t, f, f.setattr(id, uint16(i%512)))
		}
	}
}

// applyOnce applies op without f.apply's duplicate, which would wait too, and without its
// recount of the whole index.
func applyOnce(t *testing.T, f *fixture, op Operation) {
	t.Helper()
	if err := f.store.Apply(t.Context(), op); err != nil {
		t.Fatalf("kind %d: %v", op.Kind, err)
	}
}
