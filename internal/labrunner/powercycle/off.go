package powercycle

import (
	"context"
	"fmt"
	"slices"
)

// Off closes the clients, waits until every write is on all three disks, and stops the daemons, the coordination and the guests, in this order.
// A call that ended before STOPPED is given again: it goes on from what it finds, not from the name of the last phase.
func (r *Runner) Off(ctx context.Context) (Report, error) {
	if err := r.begin(true); err != nil {
		return Report{}, err
	}
	steps := []struct {
		phase Phase
		do    func(context.Context) error
	}{{Planned, r.plans}, {Quiescing, r.quiesces}, {Draining, r.drains}, {StorageStopping, r.stopsStorage}, {CoordStopping, r.stopsCoordination},
		{GuestStopping, r.stopsGuests}, {Stopped, r.allDown}}
	at := slices.IndexFunc(steps, func(s struct {
		phase Phase
		do    func(context.Context) error
	}) bool {
		return s.phase == r.Phase
	})
	if at < 0 {
		return r.report(ctx, Stopped, fmt.Errorf("%w: %s; a new power-off needs a new run", errPhase, r.Phase))
	}
	for _, s := range steps[at:] {
		if err := ctx.Err(); err != nil {
			return r.report(ctx, Stopped, fmt.Errorf("%w: %w", ErrWaiting, err))
		}
		if err := r.phase(s.phase); err != nil {
			return r.report(ctx, Stopped, err)
		}
		if err := s.do(ctx); err != nil {
			return r.report(ctx, Stopped, err)
		}
	}
	return r.report(ctx, Stopped, nil)
}

// plans looks at everything before the first effect: all of it has to run, and the daemons have to serve.
func (r *Runner) plans(ctx context.Context) error {
	r.Ran = map[string]string{}
	for _, t := range r.Manifest.Targets {
		s := r.observe(ctx, t)
		if t.Kind == Client && s.known && !s.up {
			continue // it closed by itself
		}
		if !s.known || !s.up {
			return fmt.Errorf("%w: %s is %s; a power-off begins with a cluster that runs", ErrOperator, t.Name, s)
		}
		if t.Kind == Daemon || t.Kind == Guest {
			r.Ran[t.Name] = s.id
		}
	}
	for _, t := range r.Manifest.of(Daemon) {
		lag, err := r.status(ctx, t)
		if err != nil {
			return fmt.Errorf("%w: %s: %w", ErrOperator, t.Name, err)
		}
		if got := loaded(lag); got != r.Manifest.Volume {
			return fmt.Errorf("%w: %s has volume %q, and the manifest names %s", ErrOperator, t.Name, got, r.Manifest.Volume)
		}
		if lag.NotInstalled != nil || lag.EtcdGate == nil || lag.EtcdGate.State != "OPEN" {
			return fmt.Errorf("%w: %s does not serve, so it cannot say what is durable", ErrOperator, t.Name)
		}
	}
	l := r.Manifest.Limits
	return r.room(len(r.Manifest.of(Client))*l.Client, "to close the clients")
}

func (r *Runner) quiesces(ctx context.Context) error {
	for _, t := range r.Manifest.of(Client) {
		if _, err := r.brings(ctx, t, Stop, r.Manifest.Limits.Client); err != nil {
			return err
		}
	}
	return nil
}

// same says which of the daemons still run as they did at the beginning. gone are those that are down, and strange is what nobody can say.
func (r *Runner) same(ctx context.Context) (run []Target, gone, strange map[string]bool) {
	gone, strange = map[string]bool{}, map[string]bool{}
	for _, t := range r.Manifest.of(Daemon) {
		switch s := r.observe(ctx, t); {
		case s.known && !s.up:
			gone[t.Name] = true
		case !s.known || s.id != r.Ran[t.Name]:
			strange[t.Name] = true
		default:
			run = append(run, t)
		}
	}
	return run, gone, strange
}

// drains waits for the cut. A daemon that went down by itself before it, with others that run, is a case for a takeover and not for a power-off:
// what they have is not to be ended on a guess. If all are down, the power went, and all that is left is to say so.
func (r *Runner) drains(ctx context.Context) error {
	if err := r.quiesces(ctx); err != nil { // a client that came back
		return err
	}
	run, gone, strange := r.same(ctx)
	switch {
	case len(strange) != 0:
		return fmt.Errorf("%w: %s: not the launch of the beginning, or nobody can say", ErrOperator, names(strange))
	case len(gone) == 3:
		return r.unclean("all daemons went down before the drain was complete")
	case len(gone) != 0:
		return fmt.Errorf("%w: %s went down before the drain was complete, and others run: bring the volume back by a takeover first", ErrOperator, names(gone))
	}
	if err := r.room(r.Manifest.Limits.Drain, "the drain"); err != nil {
		return err
	}
	var last map[string]look
	done, err := r.until(ctx, r.Manifest.Limits.Drain, func() bool {
		now := r.looks(ctx, run)
		cut, ok := settled(last, now)
		if ok {
			r.Cut = &cut
			return true
		}
		if last == nil || len(r.against(last))+len(r.against(now)) != 0 || !sameTails(last, now) {
			last = now // else the looks are too near to each other: the older one stays
		}
		return false
	})
	if err != nil {
		return err
	}
	if !done {
		return fmt.Errorf("%w: not every write is on all three disks yet, and every daemon is left running: %v", ErrWaiting, r.against(last))
	}
	r.say("every write is on all three disks: %d journals", len(r.Cut.Tails)/2)
	return r.save()
}

func sameTails(a, b map[string]look) bool {
	for node, l := range b {
		if !slices.Equal(a[node].tails, l.tails) {
			return false
		}
	}
	return true
}

// stopsStorage stops the sequencer first: without it nobody gets a new write confirmed, so the cut is the last one. Before that stop each daemon
// has to say the cut once more. A daemon that says something else behind it is stopped too, for its journal is on its disk, but the stop is no
// clean one any more.
func (r *Runner) stopsStorage(ctx context.Context) error {
	for _, role := range []string{Sequencer, Partner, Leader} {
		t := r.Manifest.daemon(role)
		if s := r.observe(ctx, t); s.known && !s.up {
			if err := r.found(Stop, t, s); err != nil {
				return err
			}
			continue
		}
		run, gone, strange := r.same(ctx)
		if strange[t.Name] {
			return fmt.Errorf("%w: %s is not the launch of the beginning, or nobody can say", ErrOperator, t.Name)
		}
		if held := r.holdsCut(ctx, run); len(held) != 0 {
			if len(gone) == 0 && len(strange) == 0 {
				r.Cut = nil
				if err := r.phase(Draining); err != nil {
					return err
				}
				return fmt.Errorf("%w: something was written behind the drain, so it begins again: %v", ErrWaiting, held)
			}
			if err := r.unclean(fmt.Sprintf("behind the first stop: %v", held)); err != nil {
				return err
			}
		}
		if _, err := r.brings(ctx, t, Stop, r.Manifest.Limits.Daemon); err != nil {
			return err
		}
	}
	return nil
}

// holdsCut is what the daemons that run say other than the cut.
func (r *Runner) holdsCut(ctx context.Context, run []Target) (held []string) {
	if r.Cut == nil {
		return nil // the power went before the drain, and that is said
	}
	looks := r.looks(ctx, run)
	held = r.against(looks)
	for _, t := range run {
		if l := looks[t.Node]; len(l.holds) == 0 && !slices.Equal(l.tails, r.Cut.of(t.Node)) {
			held = append(held, t.Name+": its journals went on")
		}
	}
	return held
}

func (r *Runner) stopsCoordination(ctx context.Context) error {
	for _, t := range r.Manifest.of(Coordination) {
		if _, err := r.brings(ctx, t, Stop, r.Manifest.Limits.Coordination); err != nil {
			return err
		}
	}
	return nil
}

// stopsGuests asks each guest to end, and waits. One that does not is left as it is.
func (r *Runner) stopsGuests(ctx context.Context) error {
	for _, role := range []string{Sequencer, Partner, Leader} {
		t := r.Manifest.guest(r.Manifest.daemon(role).Node)
		if s := r.observe(ctx, t); s.known && s.up && s.id != r.Ran[t.Name] {
			return fmt.Errorf("%w: %s runs in launch %s, and began in %s: somebody started it", ErrOperator, t.Name, s.id, r.Ran[t.Name])
		}
		if _, err := r.brings(ctx, t, Stop, r.Manifest.Limits.Guest); err != nil {
			return err
		}
	}
	return nil
}

func (r *Runner) allDown(ctx context.Context) error {
	for _, t := range r.Manifest.Targets {
		if s := r.observe(ctx, t); t.Kind != Client && (!s.known || s.up) {
			return fmt.Errorf("%w: %s is %s", ErrOperator, t.Name, s)
		}
	}
	return nil
}
