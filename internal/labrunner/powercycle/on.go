package powercycle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/admin"
)

// loaded is the volume that a daemon runs with.
func loaded(lag admin.ReplicationLag) string {
	if lag.Takeover == nil || lag.Takeover.Loaded == nil {
		return ""
	}
	return lag.Takeover.Loaded.Volume
}

// On starts the coordination, then the two nodes that make the pair, has the leader take the volume over (a cold start), brings the third node
// back, and opens the clients last. No client is opened before the volume serves.
func (r *Runner) On(ctx context.Context) (Report, error) {
	if err := r.begin(false); err != nil {
		return Report{}, err
	}
	if r.Phase == Stopped {
		if err := r.allDown(ctx); err != nil {
			return r.report(ctx, Serving, err)
		}
		if err := r.phase(CoordStarting); err != nil {
			return r.report(ctx, Serving, err)
		}
	}
	type step struct {
		phase Phase
		do    func(context.Context) error
	}
	steps := []step{{CoordStarting, r.startsCoordination}, {PairStarting, r.startsPair}, {Recovering, r.recovers}, {Returning, r.returns}, {Opening, r.opens},
		{Serving, r.allUp}}
	at := slices.IndexFunc(steps, func(s step) bool { return s.phase == r.Phase })
	if at < 0 {
		return r.report(ctx, Serving, fmt.Errorf("%w: %s; end the power-off first", errPhase, r.Phase))
	}
	for _, s := range steps[at:] {
		if err := ctx.Err(); err != nil {
			return r.report(ctx, Serving, fmt.Errorf("%w: %w", ErrWaiting, err))
		}
		if err := r.phase(s.phase); err != nil {
			return r.report(ctx, Serving, err)
		}
		if err := s.do(ctx); err != nil {
			return r.report(ctx, Serving, err)
		}
	}
	return r.report(ctx, Serving, nil)
}

func (r *Runner) startsCoordination(ctx context.Context) error {
	for _, t := range r.Manifest.of(Coordination) {
		if _, err := r.brings(ctx, t, Start, r.Manifest.Limits.Coordination); err != nil {
			return err
		}
	}
	return nil
}

// boots starts the guest of a daemon. It must be another launch than the one before the power-off: no old memory comes back.
func (r *Runner) boots(ctx context.Context, d Target) error {
	g := r.Manifest.guest(d.Node)
	s, err := r.brings(ctx, g, Start, r.Manifest.Limits.GuestStart)
	if err != nil {
		return err
	}
	if s.id == r.Ran[g.Name] {
		return fmt.Errorf("%w: %s runs in launch %s, which is the one before the power-off", ErrOperator, g.Name, s.id)
	}
	return nil
}

func (r *Runner) startsPair(ctx context.Context) error {
	for _, role := range []string{Partner, Leader} {
		if err := r.boots(ctx, r.Manifest.daemon(role)); err != nil {
			return err
		}
	}
	for _, role := range []string{Partner, Leader} {
		t := r.Manifest.daemon(role)
		if _, err := r.brings(ctx, t, Start, r.Manifest.Limits.Daemon); err != nil {
			return err
		}
		if err := r.hasItsPart(ctx, t); err != nil {
			return err
		}
	}
	return nil
}

// hasItsPart compares the own journals of t with the cut, as far as its status names them. The takeover reads both disks whole; this only finds a
// disk that was put back before anything is closed for good.
func (r *Runner) hasItsPart(ctx context.Context, t Target) error {
	var lag admin.ReplicationLag
	var last error
	done, err := r.until(ctx, r.Manifest.Limits.Daemon, func() bool { lag, last = r.status(ctx, t); return last == nil })
	if err != nil {
		return err
	}
	if !done {
		return fmt.Errorf("%w: %s gives no status: %w", ErrWaiting, t.Name, last)
	}
	if got := loaded(lag); got != r.Manifest.Volume {
		return fmt.Errorf("%w: %s has volume %q, and the manifest names %s", ErrOperator, t.Name, got, r.Manifest.Volume)
	}
	if r.Cut == nil {
		return nil
	}
	short, unseen := r.Cut.short(lag, t.Node)
	if len(short) != 0 {
		return fmt.Errorf("%w: the disk of %s is older than the power-off: %v", ErrOperator, t.Name, short)
	}
	if unseen != 0 {
		r.note(fmt.Sprintf("%s does not name %d of its journals before the takeover; only the takeover looks at them", t.Name, unseen))
		return r.save()
	}
	return nil
}

// recovers gives the one command of the cold start, once, and follows the attempt. The approvals are for a person, and are only named here.
func (r *Runner) recovers(ctx context.Context) error {
	leader, lost := r.Manifest.daemon(Leader), r.Manifest.guest(r.Manifest.daemon(Sequencer).Node)
	if c, err := r.controller(ctx, leader); err == nil && r.Before != nil && c.Attempt != *r.Before && c.Over && c.State == "FINISHED" {
		return r.finished(c) // the guest of the sequencer may run by now
	}
	if s := r.observe(ctx, lost); !s.known || s.up {
		return fmt.Errorf("%w: %s is %s; it stays down until the pair has taken over", ErrOperator, lost.Name, s)
	}
	if err := r.begins(ctx, leader); err != nil {
		return err
	}
	said, last := "", "no status"
	var end error
	done, err := r.until(ctx, r.left(r.Manifest.Limits.Recover), func() bool {
		c, err := r.controller(ctx, leader)
		if err != nil {
			last = err.Error()
			return false
		}
		last = c.Step + " " + c.State
		if a := c.Approval; a != nil {
			last += fmt.Sprintf("; a person has to write %s for node %s, VM %s, launch %s, stop %t", a.File, a.Node, a.VM, a.Launch, a.Stop)
			if a.Refused != "" {
				last += "; the last one does not count: " + a.Refused
			}
			if a.Stop {
				end = fmt.Errorf("%w: a cold start behind a power-off stops nobody, and this attempt asks for a stop: %s", ErrOperator, last)
				return true
			}
		}
		if last != said {
			said = last
			r.say("takeover %s: %s", c.Attempt, last)
		}
		if c.Over && c.State != "FINISHED" {
			end = fmt.Errorf("%w: attempt %s ended as %s: %s", ErrOperator, c.Attempt, c.State, c.Detail)
		} else if c.Over {
			end = r.finished(c)
		}
		return c.Over
	})
	if err != nil {
		return err
	}
	if !done {
		return fmt.Errorf("%w: the takeover goes on by itself: %s", ErrWaiting, last)
	}
	return end
}

// left is limit, or the time that is left of this call.
func (r *Runner) left(limit int) int {
	return max(0, min(limit, int(r.end.Sub(r.Clock.Now()).Seconds())))
}

func (r *Runner) finished(c *admin.TakeoverController) error {
	r.Attempt = c.Attempt
	return r.save()
}

func (r *Runner) controller(ctx context.Context, t Target) (*admin.TakeoverController, error) {
	lag, err := r.status(ctx, t)
	if err != nil {
		return nil, err
	}
	if lag.Takeover == nil || lag.Takeover.Controller == nil {
		return nil, errors.New("the leader has no controller of takeovers")
	}
	return lag.Takeover.Controller, nil
}

// begins has the leader begin the attempt, unless one has begun since the power-off: also one of a person, or of a call whose answer was lost.
// A refused start begins nothing, so it is given again until nothing passes any more that stands against it.
func (r *Runner) begins(ctx context.Context, leader Target) error {
	if err := r.room(r.Manifest.Limits.Daemon, "the start of the takeover"); err != nil {
		return err
	}
	last := errors.New("no status")
	if r.Before == nil {
		done, err := r.until(ctx, r.Manifest.Limits.Daemon, func() bool {
			var c *admin.TakeoverController
			if c, last = r.controller(ctx, leader); last == nil {
				r.Before = &c.Attempt
			}
			return last == nil
		})
		if err != nil {
			return err
		}
		if !done {
			return fmt.Errorf("%w: %w", ErrWaiting, last)
		}
		if err := r.save(); err != nil {
			return err
		}
	}
	done, err := r.until(ctx, r.Manifest.Limits.Daemon, func() bool {
		if c, err := r.controller(ctx, leader); err != nil {
			last = err
			return false
		} else if c.Attempt != *r.Before {
			r.Attempt = c.Attempt
			return true
		}
		bounded, cancel := context.WithTimeout(ctx, seconds(r.Manifest.Limits.Daemon))
		defer cancel()
		raw, err := r.Executor.Run(bounded, leader, Takeover)
		var reply admin.TakeoverReply
		if e := json.Unmarshal(raw, &reply); e == nil && len(reply.Refused) != 0 {
			last = fmt.Errorf("refused: %+v", reply.Refused)
		} else {
			last = errors.Join(errors.New("the start of the takeover is not seen"), err)
		}
		return false // the status decides, and not the answer
	})
	if err != nil {
		return err
	}
	if !done {
		return fmt.Errorf("%w: %w", ErrWaiting, last)
	}
	r.say("the takeover is attempt %s", r.Attempt)
	return r.save()
}

// returns brings the node of the former sequencer back, which keeps copies from now on, and waits until it has all of them.
func (r *Runner) returns(ctx context.Context) error {
	t := r.Manifest.daemon(Sequencer)
	if err := r.boots(ctx, t); err != nil {
		return err
	}
	if s := r.observe(ctx, t); !s.known || !s.up {
		if err := r.room(r.Manifest.Limits.Daemon, "to bring the files to "+t.Name); err != nil {
			return err
		}
		bounded, cancel := context.WithTimeout(ctx, seconds(r.Manifest.Limits.Daemon))
		defer cancel()
		if _, err := r.Executor.Run(bounded, t, Join); err != nil {
			return fmt.Errorf("%w: %s has no files of the new authority: %w", ErrWaiting, t.Name, err)
		}
	}
	if _, err := r.brings(ctx, t, Start, r.Manifest.Limits.Daemon); err != nil {
		return err
	}
	pair := []Target{r.Manifest.daemon(Partner), r.Manifest.daemon(Leader)}
	var held []string
	done, err := r.until(ctx, r.left(r.Manifest.Limits.Copies), func() bool {
		held = r.against(r.looks(ctx, pair))
		return len(held) == 0
	})
	if err != nil {
		return err
	}
	if !done {
		return fmt.Errorf("%w: not every copy is there yet: %v", ErrWaiting, held)
	}
	r.say("all three nodes have every write")
	return nil
}

// opens lets the clients in, once the leader serves, and has each one look for what was confirmed to it.
func (r *Runner) opens(ctx context.Context) error {
	leader := r.Manifest.daemon(Leader)
	if held := r.against(r.looks(ctx, []Target{leader})); len(held) != 0 {
		return fmt.Errorf("%w: the volume does not serve: %v", ErrWaiting, held)
	}
	for _, t := range r.Manifest.of(Client) {
		if _, err := r.brings(ctx, t, Start, r.Manifest.Limits.Client); err != nil {
			return err
		}
		if len(t.Commands[Verify]) == 0 {
			r.note(t.Name + " has no command that looks for its writes: nobody compared them")
			continue
		}
		if slices.Contains(r.Verified, t.Name) {
			continue
		}
		if err := r.room(r.Manifest.Limits.Client, "verify of "+t.Name); err != nil {
			return err
		}
		bounded, cancel := context.WithTimeout(ctx, seconds(r.Manifest.Limits.Client))
		_, err := r.Executor.Run(bounded, t, Verify)
		cancel()
		if err != nil {
			return fmt.Errorf("%w: %s does not find what was confirmed to it: %w", ErrOperator, t.Name, err)
		}
		r.say("%s finds every write that was confirmed to it", t.Name)
		r.Verified = append(r.Verified, t.Name)
	}
	return r.save()
}

// allUp is the last look: what was started first may have ended since.
func (r *Runner) allUp(ctx context.Context) error {
	for _, t := range r.Manifest.Targets {
		if s := r.observe(ctx, t); !s.known || !s.up {
			return fmt.Errorf("%w: %s is %s", ErrOperator, t.Name, s)
		}
	}
	if held := r.against(r.looks(ctx, []Target{r.Manifest.daemon(Leader)})); len(held) != 0 {
		return fmt.Errorf("%w: %v", ErrWaiting, held)
	}
	return nil
}
