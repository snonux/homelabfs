package csihost

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
)

// Round 2 of the review of cc5: what can change between the proof and the step.

// TestReview2BetweenProofAndStep: events during the proof of a boot that is not tied yet,
// on a host with and without an older stage.
func TestReview2BetweenProofAndStep(t *testing.T) {
	for _, older := range []bool{false, true} {
		for what, c := range map[string]struct {
			in     func(*host)
			staged bool // the Stage may succeed
		}{
			"nothing":                 {func(*host) {}, !older},
			"the VM restarts":         {func(h *host) { h.launches.reboot() }, false},
			"restarts, and settled":   {func(h *host) { h.launches.reboot(); _ = h.settleNow() }, false},
			"restarts twice":          {func(h *host) { h.launches.reboot(); h.launches.reboot(); _ = h.settleNow() }, false},
			"cannot look any more":    {func(h *host) { h.launches.err = errors.New("cannot look") }, false},
			"the service recovers":    {func(h *host) { h.health = Recovering }, false},
			"another VM is named now": {func(h *host) { h.launches.foreign = map[string]bool{"vm1": true}; h.launches.now = "vm9" }, false},
		} {
			h := newHost(t)
			h.mustSettle()
			if older {
				h.mustStage(boot1)
			}
			before, q := h.claim(), h.request(boot2)
			h.c.Launches = &slowProof{h.launches, func() { c.in(h) }}
			_, err := h.Stage(t.Context(), q)
			if (err == nil) != c.staged {
				t.Errorf("older %v, %s: %v", older, what, err)
			}
			_, tied := h.c.Boots.known[boot2]
			if cl := h.claim(); err != nil && (cl.Boot == boot2 || cl.Highest != before.Highest) {
				t.Errorf("older %v, %s: claim %+v", older, what, cl)
			}
			if what != "nothing" && tied {
				t.Errorf("older %v, %s: tied to %s", older, what, h.c.Boots.known[boot2])
			}
		}
	}
}

// TestReview2BusyAfterTheProof: the step is taken when the proof is done. Nothing is left,
// and the repetition works.
func TestReview2BusyAfterTheProof(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	h.c.Launches = &slowProof{h.launches, func() { h.turn <- struct{}{} }}
	_, err := h.Stage(t.Context(), h.request(boot1))
	wantErr(t, "step taken", err, csirecord.ErrBusy)
	<-h.turn
	h.c.Launches = h.launches
	if h.GuestRefused() || len(h.proving) != 0 || len(h.c.Boots.known) != 0 {
		t.Error("left something")
	}
	h.mustStage(boot1)
}

// TestReview2PanicInTheProof is contained and gives the place back.
func TestReview2PanicInTheProof(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	h.c.Launches = &slowProof{h.launches, func() { panic("proof") }}
	_, err := h.Stage(t.Context(), h.request(boot1))
	if err == nil || len(h.proving) != 0 {
		t.Error(err, len(h.proving))
	}
	h.want("panicked", csihostapi.ReasonNotReady, csihostapi.AnswerRefusing)
}

// racingVM is a VM whose runs are counted. A proof takes a while, and holds only if the
// run is the same at its end.
type racingVM struct {
	mu     sync.Mutex
	now    int
	proved []string
}

func (v *racingVM) name() string { return fmt.Sprintf("%06d", v.now) }
func (v *racingVM) reboot()      { v.mu.Lock(); v.now++; v.mu.Unlock() }
func (v *racingVM) Mine(string) bool {
	return true
}
func (v *racingVM) Current(ctx context.Context) (string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.name(), ctx.Err()
}
func (v *racingVM) Ended(ctx context.Context, l string) (bool, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return l < v.name(), ctx.Err()
}
func (v *racingVM) Client(_ context.Context, l string) error {
	time.Sleep(50 * time.Microsecond)
	v.mu.Lock()
	defer v.mu.Unlock()
	if l != v.name() {
		return errors.New("not this run")
	}
	v.proved = append(v.proved, l)
	return nil
}

// TestReview2Race: three guests' worth of Stage requests, each of the boot that ran when it
// was made, against reboots, the settle loop and Unstage. Every tie must be to a proved run
// that is not older than its boot, and in the end nothing of a gone run is staged.
func TestReview2Race(t *testing.T) {
	h := newHost(t)
	vm := &racingVM{now: 1}
	h.c.Launches = vm
	h.mustSettle()
	boot := func(run int) csirecord.ID { return tid(byte(10 + run)) }
	stop := make(chan struct{})
	var all sync.WaitGroup
	var staged, unstaged int
	var mu sync.Mutex
	for range 3 {
		all.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				vm.mu.Lock()
				run := vm.now
				vm.mu.Unlock()
				st, err := h.Status(t.Context(), volA, testView)
				if err != nil || !st.Ready {
					continue
				}
				q := csirecord.StageRequest{Volume: volA, View: testView, Boot: boot(run), Mode: csirecord.SingleNodeWriter, Authority: st.Authority}
				r, err := h.Stage(t.Context(), q)
				if err != nil {
					continue
				}
				mu.Lock()
				staged++
				odd := staged%2 == 0
				mu.Unlock()
				if st, err = h.Status(t.Context(), volA, testView); odd && err == nil && h.Unstage(t.Context(), ref(boot(run), r.Stage), st.Authority) == nil {
					mu.Lock()
					unstaged++
					mu.Unlock()
				}
			}
		})
	}
	all.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
				_ = h.settleNow()
				time.Sleep(20 * time.Microsecond)
			}
		}
	})
	for range 60 {
		time.Sleep(3 * time.Millisecond)
		vm.reboot()
	}
	close(stop)
	all.Wait()
	for run := 1; run <= 61; run++ {
		l, ok := h.c.Boots.known[boot(run)]
		if ok && (l < fmt.Sprintf("%06d", run) || !slices.Contains(vm.proved, l)) {
			t.Errorf("boot of run %d is tied to %s", run, l)
		}
	}
	vm.reboot()
	for range 3 {
		h.mustSettle()
	}
	if cur, ok := h.current(); ok {
		t.Errorf("left %+v", cur)
	}
	t.Log("staged", staged, "unstaged", unstaged, "ties", len(h.c.Boots.known), "unproven", len(h.claim().Unproven))
	if staged == 0 {
		t.Error("nothing was staged")
	}
}
