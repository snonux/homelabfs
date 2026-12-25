package sequencer_test

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// drainedView is the barrier that a daemon has: an ordinary write is published when no
// reader is open. A transaction has the view's own barrier.
type drainedView struct {
	*logicalview.Store
	readers *sync.RWMutex
}

func (v drainedView) Publish(ctx context.Context, e logicalview.Evidence) error {
	v.readers.Lock()
	defer v.readers.Unlock()
	return v.Store.Publish(ctx, e)
}

// Readers run beside the chain without A's lock, while the verifier reads the engine's own
// maps through Frames for each stage and each publication. The race detector is the judge
// (review X4). Each reader sees the file at exactly one of the two names.
func TestReadersBesideTheServicesFrames(t *testing.T) {
	var barrier sync.RWMutex
	j := newJoinedSeen(t, func(v *logicalview.Store) sequencer.View { return drainedView{v, &barrier} })
	home := fsapi.ObjectID{Home: second, Allocation: root.Allocation}
	read := func() error {
		barrier.RLock()
		defer barrier.RUnlock()
		o, err := j.view.Begin(t.Context())
		if err != nil {
			return nil // the gate of a transaction is shut
		}
		defer func() { _ = o.Close() }()
		found := 0
		for _, c := range []fsapi.Command{{Operation: fsapi.Lookup, Parent: root, Name: "f"}, {Operation: fsapi.Lookup, Parent: home, Name: "g"}} {
			c.Mount = c.Parent.Home
			if r, err := j.planner.Observe(t.Context(), o, owner, c); err == nil && r.Attr.Object == file {
				found++
			} else if err != nil && !errors.Is(err, fsapi.NotFound) {
				return err
			}
		}
		if found != 1 {
			return fmt.Errorf("a reader finds the file at %d names", found)
		}
		return nil
	}
	var done sync.WaitGroup
	var stop atomic.Bool
	var reads atomic.Int64
	failed := make(chan error, 3)
	for range 3 {
		done.Go(func() {
			for !stop.Load() {
				if err := errors.Join(read(), j.machine.Unfinished()); err != nil {
					failed <- err
					return
				}
				_ = j.service.Generation()
				reads.Add(1)
				runtime.Gosched()
			}
		})
	}
	defer func() { stop.Store(true); done.Wait() }()
	if out := answerOf(j, j.service.RegisterSession(j.client)); out.State != fsapi.SessionReady {
		t.Fatalf("%+v", out)
	}
	for n := range uint64(6) {
		from, to := here, there
		if n%2 == 1 {
			from, to = there, here
		}
		move := j.move(n+1, from, to)
		j.put(launchA, byte(n+1))
		if out := answerOf(j, move); out.State != fsapi.Committed {
			t.Fatalf("%+v", out)
		}
		before := reads.Load()
		j.until(func() bool { return len(failed) > 0 || reads.Load() > before+3 && !j.step() })
	}
	stop.Store(true)
	done.Wait()
	select {
	case err := <-failed:
		t.Fatal(err)
	default:
	}
	if !j.published(6) {
		t.Fatal("the last write is not there")
	}
}
