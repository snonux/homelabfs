//go:build linux

package daemoncli

import (
	"sync"
	"testing"
	"time"
)

// A's client writes through B while four clients of B write all the time: its syncs get their turn at B.
func TestReviewPartnerASyncOfAGetsItsTurn(t *testing.T) {
	l := newPartnerLab(t, true)
	ofA := l.mountAt(0, "a")
	all := []*mountClient{ofA}
	for _, name := range []string{"b0", "b1", "b2", "b3"} {
		all = append(all, l.mountAt(1, name))
	}
	l.bindsTo(1)
	stop := make(chan struct{})
	var runs sync.WaitGroup
	goOn(&runs, stop, all...)
	time.Sleep(40 * time.Second)
	close(stop)
	runs.Wait()
	l.inDoubt(0, all...)
	if least := (all[1].count() + all[2].count() + all[3].count() + all[4].count()) / 16; ofA.count() < least {
		t.Errorf("A's client made %d rounds, and a client of B some %d", ofA.count(), 4*least)
	}
}
