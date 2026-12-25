package normalnode

// Independent review of T6 slice 6c, here C38: no takeover steps while an authority is installed
// (docs/spec/Takeover/12-participant-messages.md, "The one door"). See REVIEW-ad5-t6.md.

import (
	"errors"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
)

// The steps are made anew, a successor is installed and the node installs its own authority, all at
// once. Whatever comes first: with an authority there are no steps, and what the node believes to
// have behind its door is there.
func TestReviewT66cStepsOrAuthority(t *testing.T) {
	with, without := 0, 0
	for round := range 80 {
		h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
		h.grants.say(errAway)
		n := h.start()
		h.grants.say(nil)
		for _, v := range h.auth.Volumes {
			l := promise.Lineage{Cluster: h.auth.Cluster, Generation: h.auth.RecoveryGeneration, Volume: v.Volume}
			if _, err := n.promises.Startup(t.Context(), l, nil, h.grants); err != nil {
				t.Fatal(err)
			}
		}
		successor, bad := successorOf(h), successorOf(h)
		bad.Volumes = append([]record.NormalVolume(nil), bad.Volumes...)
		bad.Volumes[0].Volume = id(77) // without a floor: this install fails, and leaves no authority
		var wg sync.WaitGroup
		begin := make(chan struct{})
		for _, f := range []func(){
			func() { _ = n.knowClosure(h.auth) },
			func() { _ = n.knowClosure(successor); _ = n.knowClosure(h.auth) },
			func() { _ = n.repl.Install(successor) },
			func() {
				if round%2 == 0 {
					_ = n.repl.Install(bad)
				}
			},
			func() { _, _ = n.InstallAuthority() },
		} {
			wg.Go(func() {
				<-begin
				for range 10 {
					f()
				}
			})
		}
		close(begin)
		wg.Wait()
		r := h.ask(n, participant.StepGate)
		r.To.Incarnation = id(99) // refused before any effect, but only by steps
		_, err := askDoor(t.Context(), n.takeover.door, r)
		n.takeover.mu.Lock()
		known := n.takeover.known != (record.Hash{})
		n.takeover.mu.Unlock()
		if n.repl.Installed() {
			with++
			if !errors.Is(err, participant.ErrNoSteps) || known {
				t.Fatalf("round %d: steps beside an authority: %v, known %v", round, err, known)
			}
		} else {
			without++
			if errors.Is(err, participant.ErrNoSteps) == known {
				t.Fatalf("round %d: known %v, but: %v", round, known, err)
			}
		}
		reviewDo(t, n.Close())
	}
	t.Logf("%d with an authority, %d without", with, without)
}
