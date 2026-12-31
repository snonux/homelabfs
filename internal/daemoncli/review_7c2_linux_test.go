//go:build linux

package daemoncli

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// The look at B's set at S4 is an ask of the controller's own node at its own door (review of the cures of 7c). It is refused only while
// something is there: too early, beside other asks and with its time over it can be asked again, and the steps behind it still go. A
// node without the controller says nothing.
func TestReview7c2TheControllerAsksItsOwnDoor(t *testing.T) {
	p := newProof(t, startEtcdMembers(t, 1), "", func(c *catchUpCluster) {
		c.settings = record.SettingsManifest(false)
		c.retirement(true)
	}).serve(proofOptions())
	l := p.leadAt(2, nil)
	l.selected = p.firstCertificate()
	if err := l.reserves(60); err != nil {
		t.Fatal(err)
	}
	l.everyStep()
	x := l.surveys(l.result(participant.StepRights, 1).Promise)
	s := takeover.Survey{Authority: x.auth, Promise: x.promise}
	own := p.serves[2].node

	if w, err := own.TakeoverKept(t.Context(), s); err == nil {
		t.Fatalf("a word before S1: %+v", w)
	} else {
		t.Logf("before S1: %v", err)
	}
	x.passes()
	over, end := context.WithCancel(t.Context())
	end()
	_, err := own.TakeoverKept(over, s) // it can be quick enough to end in spite of that
	t.Logf("time over: %v", err)
	if w, err := p.serves[1].node.TakeoverKept(t.Context(), s); err == nil {
		t.Fatalf("a node without the controller says %+v", w)
	} else {
		t.Logf("without the controller: %v", err)
	}

	var work sync.WaitGroup
	var busy atomic.Int64
	for range 6 {
		work.Go(func() {
			until := time.Now().Add(proofPatience)
			for {
				w, err := own.TakeoverKept(t.Context(), s)
				if err == nil {
					if w.Whole || w.Frames != 0 {
						t.Errorf("a set under an authority without transactions: %+v", w)
					}
					return
				}
				if !errors.Is(err, normalnode.ErrDoorBusy) || time.Now().After(until) {
					t.Errorf("beside other asks: %v", err)
					return
				}
				busy.Add(1)
				time.Sleep(5 * time.Millisecond)
			}
		})
	}
	work.Wait()
	t.Logf("%d asks found the door busy", busy.Load())
	x.passes() // S1 to S5 again, at the same door
	x.same(1, 2)
}
