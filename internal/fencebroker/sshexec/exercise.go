package sshexec

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker"
)

// SystemClock is the wall clock as a fencebroker.Clock.
type SystemClock struct{}

// Now implements fencebroker.Clock.
func (SystemClock) Now() time.Time { return time.Now() }

// Sleep implements fencebroker.Clock.
func (SystemClock) Sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Outcomes of an exercise.
const (
	OutcomeStopped = "STOPPED" // the supervised launch powered off
	OutcomeUnknown = "UNKNOWN" // anything else; the VM may still run
)

// Event is one journal entry. The entry of an action is durable before the
// action is sent.
type Event struct {
	Time        time.Time    `json:"time"`
	Step        string       `json:"step"`
	Attempt     int          `json:"attempt,omitempty"`
	Observation *observation `json:"observation,omitempty"`
	Error       string       `json:"error,omitempty"`
}

// ExerciseResult is the end of one exercise. FenceProof is always false: no
// tombstone, launch guard or attestation backs an exercise.
type ExerciseResult struct {
	Run         string  `json:"run"`
	Target      string  `json:"target"`
	Launch      string  `json:"launch"`
	Outcome     string  `json:"outcome"`
	Attempts    int     `json:"attempts"`
	Seconds     float64 `json:"seconds"`
	LaunchGuard string  `json:"launch_guard"`
	FenceProof  bool    `json:"fence_proof"`
}

// exercise is one bounded stop of one enrolled guest.
type exercise struct {
	client *Client
	clock  fencebroker.Clock
	log    func(Event) error
	guest  Guest
	result ExerciseResult
}

// Exercise rechecks the enrolled guest, arms its supervisor, proves that the
// running launch is not reported as stopped, sends at most three graceful
// "vm stop" calls and observes for at most 120 s. An error before the first stop means
// nothing was signalled. It never escalates and never restarts the guest.
func Exercise(ctx context.Context, c *Client, clock fencebroker.Clock, e Enrolment, target, run string, log func(Event) error) (ExerciseResult, error) {
	x, err := newExercise(c, clock, e, target, run, log)
	if err != nil {
		return ExerciseResult{}, err
	}
	if err := x.prepare(ctx); err != nil {
		return x.result, errors.Join(err, x.note(Event{Step: "refused", Error: err.Error()}))
	}
	return x.stop(ctx)
}

func newExercise(c *Client, clock fencebroker.Clock, e Enrolment, target, run string, log func(Event) error) (*exercise, error) {
	if err := e.Validate(); err != nil {
		return nil, err
	}
	i := slices.IndexFunc(e.Guests, func(g Guest) bool { return g.Name == target })
	if i < 0 {
		return nil, fmt.Errorf("%w: %q is not enrolled", ErrTarget, target)
	}
	return &exercise{client: c, clock: clock, log: log, guest: e.Guests[i], result: ExerciseResult{Run: run, Target: target,
		Launch: e.Guests[i].Launch, Outcome: OutcomeUnknown, LaunchGuard: e.Guests[i].LaunchGuard}}, nil
}

func (x *exercise) note(ev Event) error {
	ev.Time = x.clock.Now().UTC()
	return x.log(ev)
}

func (x *exercise) prepare(ctx context.Context) error {
	if err := x.client.recheck(ctx, x.guest); err != nil {
		return err
	}
	if err := x.note(Event{Step: "arm"}); err != nil {
		return err
	}
	if err := x.client.arm(ctx, fencebroker.RPCBudget, x.guest); err != nil {
		return err
	}
	// Negative control: a running guest must not look stopped in any way.
	o, err := x.client.observe(ctx, fencebroker.RPCBudget, x.guest)
	if err != nil {
		return err
	}
	if !o.Continuous || o.Exited || o.NoDomain || o.NoReplacement {
		return fmt.Errorf("%w: running guest observed as %+v", ErrPreflight, o)
	}
	return x.note(Event{Step: "running", Observation: &o})
}

func (x *exercise) stop(ctx context.Context) (ExerciseResult, error) {
	started := x.clock.Now()
	deadline := started.Add(fencebroker.TotalBudget)
	request := sha256.Sum256(fmt.Appendf(nil, "HFS fence exercise\x00%s\x00%s\x00%s", x.result.Run, x.guest.Name, x.guest.Launch))
	signal := true
	for {
		left := deadline.Sub(x.clock.Now())
		if left <= 0 {
			break
		}
		if signal && x.result.Attempts < fencebroker.Attempts {
			x.result.Attempts++
			if err := x.note(Event{Step: "stop", Attempt: x.result.Attempts}); err != nil {
				return x.result, err
			}
			err := x.client.stop(ctx, left, x.guest, request, x.result.Attempts)
			if signal = err != nil; signal {
				if err := x.note(Event{Step: "stop-failed", Attempt: x.result.Attempts, Error: err.Error()}); err != nil {
					return x.result, err
				}
			}
		}
		o, err := x.client.observe(ctx, deadline.Sub(x.clock.Now()), x.guest)
		ev := Event{Step: "observe", Observation: &o}
		if err != nil {
			ev = Event{Step: "observe", Error: err.Error()}
		}
		if err := x.note(ev); err != nil {
			return x.result, err
		}
		x.result.Seconds = x.clock.Now().Sub(started).Seconds()
		if err == nil && o.positive() && !x.clock.Now().After(deadline) {
			x.result.Outcome = OutcomeStopped
			break
		}
		if err := x.clock.Sleep(ctx, fencebroker.PollInterval); err != nil {
			return x.result, err
		}
	}
	return x.result, x.note(Event{Step: "end-" + x.result.Outcome})
}
