package normalnode

// The second look at the cures of T12: who joins at the moment of C1, and at a node that has promised and starts again.

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Launches of A bring their records while C promises. Whoever reads right behind the promise has every one that is ever kept.
func TestReviewT12dJoinsAtTheMomentOfThePromise(t *testing.T) {
	w := newFenceWorld(t)
	c := w.start(2)
	w.start(4)
	w.installs(c)
	started, stop, ended := make(chan struct{}), make(chan struct{}), make(chan int)
	go func() {
		kept := 0
		for i := 0; ; i++ {
			select {
			case <-stop:
				ended <- kept
				return
			default:
			}
			l := record.Launch{Node: id(3), Incarnation: id(100)}
			l.Incarnation[1], l.Incarnation[2] = byte(i), byte(i>>8)
			if w.brings(c, 3, l).State == record.FenceTold {
				kept++
			}
			if i == 5 {
				close(started)
			}
		}
	}()
	<-started
	w.promises(c, 2)
	read := len(w.joins(c))
	for range 20 {
		_ = w.joins(c)
	}
	close(stop)
	kept := <-ended
	if last := len(w.joins(c)); last != read {
		t.Fatalf("%d records right behind the promise, %d later", read, last)
	}
	if kept < 5 || kept > read {
		t.Fatal(kept, read)
	}
}

// C has promised and is started again, and nothing was installed or tried there yet. Its promise is on its disk alone. A new launch of A must not
// be told that it joined.
func TestReviewT12dARestartedNodeKeepsJoinsClosed(t *testing.T) {
	w := newFenceWorld(t)
	c := w.start(2)
	w.start(4)
	w.installs(c)
	w.promises(c, 2)
	l := record.Launch{Node: id(3), Incarnation: id(77)}
	if said := w.brings(c, 3, l); said.State != record.FenceNotSaid {
		t.Fatalf("before the restart: %+v", said)
	}
	w.stop[2]()
	c = w.start(2)
	if said := w.brings(c, 3, l); said.State == record.FenceTold {
		t.Fatalf("a new launch of A joined under the authority that this node promised to end; %d records", len(w.joins(c)))
	}
}
