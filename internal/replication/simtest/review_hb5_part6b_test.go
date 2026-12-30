package simtest

import (
	"context"
	"io/fs"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Attacks of the review of the flush that skips an install (hb5, part 6b; Receiver.lockInstall).

// gateDisk refuses the first root pointer. Its reads of the copies wait while shut is set, and say
// so once.
type gateDisk struct {
	*vfs.Simulator
	failed  bool
	shut    atomic.Bool
	waiting chan struct{}
	open    chan struct{}
}

func (d *gateDisk) Rename(ctx context.Context, from, to string) error {
	if !d.failed && strings.HasSuffix(to, "/ROOT") {
		d.failed = true
		return &fs.PathError{Op: "rename", Path: to, Err: syscall.EIO}
	}
	return d.Simulator.Rename(ctx, from, to)
}

func (d *gateDisk) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	if flag == os.O_RDONLY && d.shut.Load() && strings.HasPrefix(name, "replica-v3/") {
		select {
		case d.waiting <- struct{}{}:
		default:
		}
		<-d.open
	}
	return d.Simulator.Open(ctx, name, flag, mode)
}

// The root pointer cannot be written once, so the install ends with its copies closed. Whoever comes
// next opens them whole. A flush pass, which holds this node's own stream, must not wait for that
// either. RED on purpose: the copies are opened under r.mu alone.
func TestReviewHB5Part6bAFlushDoesNotWaitForCopiesThatAFailedInstallClosed(t *testing.T) {
	t.Parallel()
	for name, next := range map[string]func(f *resyncFixture, p *pinned){
		"finish": func(f *resyncFixture, _ *pinned) { _, _ = f.r.FinishResync(context.Background(), nil) },
		"frame": func(f *resyncFixture, _ *pinned) {
			s := f.w.Stream(NodeA)
			_, _ = f.r.Ingest(context.Background(), s.Origin, f.frames[s][len(f.frames[s])-1])
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newResyncFixture(t, 7980, vfs.Lose)
			p := f.behind()
			d := &gateDisk{Simulator: f.disk, waiting: make(chan struct{}, 1), open: make(chan struct{})}
			if err := f.tryOpen(d, nil); err != nil {
				t.Fatal(err)
			}
			_, good := f.holders(p, -1)
			if _, err := f.r.AdvanceResync(f.ctx, f.resync(p, good)); err == nil || !d.failed {
				t.Fatal("the pointer was written", err)
			}
			d.shut.Store(true)
			done, flushed := make(chan struct{}), make(chan error, 1)
			go func() { next(f, p); close(done) }()
			select {
			case <-d.waiting:
			case <-done: // the install itself opened them again
			}
			go func() { flushed <- f.r.Flush(context.Background()) }()
			select {
			case err := <-flushed:
				if err != nil {
					t.Error(err)
				}
			case <-time.After(3 * time.Second):
				t.Error("the pass holds the own stream and waits for whole copies")
			}
			close(d.open)
			<-done
		})
	}
}

// Installs, passes, frames, appends to the own stream and looks at the checkpoint at once. Nothing
// stands still, what is due is written behind the last install, and what was confirmed is there
// behind a power cut.
func TestReviewHB5Part6bInstallsAmongFlushesAndWrites(t *testing.T) {
	t.Parallel()
	for seed := range uint64(3) {
		f := newResyncFixture(t, 7990+seed, vfs.Lose)
		p := f.behind()
		f.mustOpen()
		_, good := f.holders(p, -1)
		rs, ctx := f.resync(p, good), context.Background()
		var own sync.Mutex // the lock of the own stream, which a write of a client takes
		var stop atomic.Bool
		var wg sync.WaitGroup
		for _, do := range []func(){
			func() {
				_ = f.r.FlushIn(ctx, func(turn func() error) error { own.Lock(); defer own.Unlock(); return turn() })
			},
			func() { own.Lock(); time.Sleep(10 * time.Microsecond); own.Unlock() },
			func() {
				for s, frames := range f.frames {
					if n := f.r.Status(s).Through; n < uint64(len(frames)) {
						_, _ = f.r.Ingest(ctx, s.Origin, frames[n])
					}
				}
			},
			func() { _, _, _ = f.r.InstalledCheckpoint(ctx) },
			func() { _, _ = f.r.MendInstalled(ctx, nil) },
		} {
			wg.Go(func() {
				for !stop.Load() {
					do()
				}
			})
		}
		done := make(chan error, 1)
		go func() { _, err := f.r.AdvanceResync(ctx, rs); done <- err }()
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(seed, err)
			}
		case <-time.After(20 * time.Second):
			t.Fatal("the install stands still", seed)
		}
		time.Sleep(20 * time.Millisecond)
		stop.Store(true)
		ended := make(chan struct{})
		go func() { wg.Wait(); close(ended) }()
		select {
		case <-ended:
		case <-time.After(20 * time.Second):
			t.Fatal("something stands still", seed)
		}
		if err := f.r.Flush(ctx); err != nil {
			t.Fatal(err)
		}
		said := map[record.OriginStream]uint64{}
		for s := range f.frames {
			if said[s] = f.claimed(s); said[s] < f.r.Status(s).Through {
				t.Errorf("seed %d: %d of %d frames are confirmed", seed, said[s], f.r.Status(s).Through)
			}
		}
		f.disk.Crash()
		f.mustOpen()
		for s, n := range said {
			if st := f.r.Status(s); st.State != receiver.StateOK || st.Through < n {
				t.Errorf("seed %d: confirmed %d, and behind the power cut: %+v", seed, n, st)
			}
		}
	}
}

// A pass finds an install that then ends without a pointer, or by a power cut. What was due is
// written all the same, by the next pass or behind the restart.
func TestReviewHB5Part6bAPassIsSkippedAndTheInstallFails(t *testing.T) {
	t.Parallel()
	for _, cut := range []bool{false, true} {
		for _, at := range []string{"root/", ":seal", ":anchor", "pointer"} {
			f := newResyncFixture(t, 7995, vfs.Lose)
			p := f.behind()
			f.mustOpen()
			_, good := f.holders(p, -1)
			rs, skipped := f.resync(p, good), false
			rs.Failpoint = func(point string) error {
				if !strings.Contains(point, at) && (at != "pointer" || !strings.Contains(point, "ROOT")) {
					return nil
				}
				if err := f.r.Flush(context.Background()); err != nil { // of another goroutine in a node
					t.Error(err)
				}
				skipped = true
				return errCrash
			}
			_, err := f.r.AdvanceResync(f.ctx, rs)
			if !skipped {
				t.Logf("no point %q: %v", at, err)
				continue
			}
			if cut {
				f.disk.Crash()
				f.mustOpen()
			}
			rs.Failpoint = nil
			if _, err := f.r.AdvanceResync(f.ctx, rs); err != nil {
				t.Fatal(cut, at, err)
			}
			f.replay(p)
			for s, frames := range f.frames {
				if n := f.claimed(s); n != uint64(len(frames)) {
					t.Errorf("cut %v, %s: %d of %d frames are confirmed", cut, at, n, len(frames))
				}
			}
		}
	}
}
