package daemoncli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Independent review of task 9d5, slice 6b, in three real daemons. See
// REVIEW-9d5-6b.md.

// r9HungDisk hangs at every new file until release is closed.
type r9HungDisk struct {
	closurestore.Backend
	hangs   func()
	release <-chan struct{}
}

func (h r9HungDisk) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	if flag&os.O_CREATE != 0 {
		h.hangs()
		<-h.release
	}
	return h.Backend.Open(ctx, name, flag, mode)
}

// r9Fill creates files at B and C in turn, from number n on, until the view takes
// no more, and returns that number and the longest call.
func (s *catchUpCluster) r9Fill(n int) (int, time.Duration) {
	s.t.Helper()
	var longest time.Duration
	for ; n < 200; n++ {
		start := time.Now()
		m := 1 + n%2
		_, err := s.call(m, clientRoot, createCommand(s.root(m), fmt.Sprint(n)))
		longest = max(longest, time.Since(start))
		if errors.Is(err, fsapi.NoSpace) {
			return n, longest
		}
		if err != nil {
			s.t.Fatalf("create %d: %v", n, err)
		}
	}
	s.t.Fatal("the view never fills")
	return n, longest
}

// Q3. The producer's disk hangs:the clients of B and C go on up to the end of
// the view, and B and C stop as always. A's own stop waits for the disk.
func TestR9d56bHungDiskHoldsOnlyTheStop(t *testing.T) {
	s := newCheckpointCluster(t)
	opts := everyFourSlots()
	limits := opts.checkpoints
	hung, release := make(chan struct{}), make(chan struct{})
	hangs, free := sync.OnceFunc(func() { close(hung) }), sync.OnceFunc(func() { close(release) })
	defer free()
	opts.checkpoints = func(o *normalnode.ClientCheckpoints) {
		limits(o)
		o.Backend = r9HungDisk{o.Backend, hangs, release}
	}
	s.run(opts)
	for n := range 5 {
		s.must(1+n%2, createCommand(s.root(1+n%2), fmt.Sprint(n)))
	}
	select {
	case <-hung:
	case <-time.After(20 * time.Second):
		t.Fatal("the producer never came to its disk")
	}
	slots, longest := s.r9Fill(5)
	t.Logf("beside a hung producer the view takes %d creates, the longest %v", slots, longest)
	control := newClientCluster(t)
	control.run(retentionServeOptions)
	if want, longest := control.r9Fill(0); slots != want {
		t.Errorf("without a producer it takes %d", want)
	} else {
		t.Logf("without a producer the same, the longest %v", longest)
	}
	control.stop()
	s.stopOne(1)
	s.stopOne(2)
	s.cancels[0]()
	select {
	case err := <-s.done[0]:
		t.Fatalf("A stopped beside a hung disk: %v", err)
	case <-time.After(2 * time.Second):
		t.Log("A's stop still waits after 2 s")
	}
	free()
	s.stopOne(0)
}

// Q5. The key is taken away, or given, at a restart. Without it nobody looks into
// the store that is there, and nobody makes one; the earlier data is judged as
// before.
func TestR9d56bKeyChangedAtARestart(t *testing.T) {
	for _, on := range []bool{true, false} {
		t.Run(fmt.Sprint("first on ", on), func(t *testing.T) {
			s := newCheckpointCluster(t)
			set := func(on bool) {
				for m := range s.configs {
					s.configs[m].AllOriginCheckpoints = on
					writeAllOrigin(t, configName(s.configs[m]), s.configs[m])
				}
			}
			set(on)
			s.run(everyFourSlots())
			for n := range 6 {
				s.must(1+n%2, createCommand(s.root(1+n%2), fmt.Sprint(n)))
			}
			if on {
				s.await("a checkpoint", func() bool { return s.checkpoints(0).Published >= 1 })
			}
			s.reboot(func(int, string) {})
			if stored := s.stored(0); (len(stored) > 0) != on {
				t.Fatalf("stored %v", stored)
			}
			set(!on)
			before := s.journalFiles(0)
			s.start(everyFourSlots())
			s.install(0, 1)
			s.refuses(0, "origin-v3")
			if _, runs := s.serves[0].node.CheckpointObservation(); runs == on {
				t.Fatalf("a producer runs: %v", runs)
			}
			s.stop()
			if !maps.Equal(before, s.journalFiles(0)) {
				t.Fatal("A's files changed")
			}
		})
	}
}
