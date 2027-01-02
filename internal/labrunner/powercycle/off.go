package powercycle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/admin"
)

// Off closes the clients, waits until every write is on all three disks, and stops the daemons, the coordination and the guests, in this order.
// A call that ended before STOPPED is given again: it goes on from what it finds, not from the name of the last phase.
func (r *Runner) Off(ctx context.Context) (Report, error) {
	if r.Manifest.Maintain != "" {
		return Report{}, errOne
	}
	if err := r.begin(true); err != nil {
		return Report{}, err
	}
	return r.walk(ctx, Stopped, "a new power-off needs a new run", []step{{Planned, r.plans}, {Quiescing, r.each((*Runner).quiesces)}, {Draining, r.each((*Runner).drains)},
		{StorageStopping, r.each((*Runner).stopsStorage)}, {CoordStopping, r.stopsCoordination}, {GuestStopping, r.stopsGuests}, {Stopped, r.allDown}})
}

// plans looks at everything before the first effect: all of it has to run, and the daemons have to serve.
func (r *Runner) plans(ctx context.Context) error {
	if err := r.allRuns(ctx); err != nil {
		return err
	}
	if err := r.each((*Runner).serves)(ctx); err != nil {
		return err
	}
	l := r.Manifest.Limits
	return r.room(len(r.Manifest.of(Client))*l.Client, "to close the clients")
}

// serves holds that the three daemons of a volume serve, in the roles of the manifest, and that a takeover could follow.
func (r *Runner) serves(ctx context.Context) error {
	for _, t := range r.Manifest.of(Daemon) {
		lag, err := r.hasVolume(ctx, t)
		if err != nil {
			return err
		}
		if lag.NotInstalled != nil || lag.EtcdGate == nil || lag.EtcdGate.State != "OPEN" {
			return fmt.Errorf("%w: %s does not serve, so it cannot say what is durable", ErrOperator, t.Name)
		}
	}
	_, err := r.roles(ctx)
	return err
}

// allRuns holds that everything runs before the first effect, and writes down in which launch.
func (r *Runner) allRuns(ctx context.Context) error {
	r.Ran = map[string]string{}
	for _, t := range r.Manifest.Targets {
		s := r.observe(ctx, t)
		if t.Kind == Client && s.known && !s.up {
			continue // it closed by itself
		}
		if !s.known || !s.up {
			return fmt.Errorf("%w: %s is %s; this begins with a cluster that runs", ErrOperator, t.Name, s)
		}
		if t.Kind == Guest && isUUID(s.id) != nil { // the takeover names the guest that it stops by it
			return fmt.Errorf("%w: observe of %s says %q; it has to say the launch that the fence broker gave the guest", ErrOperator, t.Name, s.id)
		}
		if t.Kind == Daemon || t.Kind == Guest || t.Kind == Client && r.Manifest.Maintain != "" {
			r.Ran[t.Name] = s.id
		}
	}
	return nil
}

// hasVolume is the status of t, which has to run with the volume of the manifest.
func (r *Runner) hasVolume(ctx context.Context, t Target) (admin.ReplicationLag, error) {
	lag, err := r.status(ctx, t)
	if err != nil {
		return lag, fmt.Errorf("%w: %s: %w", ErrOperator, t.Name, err)
	}
	if got := loaded(lag); got != r.Manifest.Volume {
		return lag, fmt.Errorf("%w: %s has volume %q, and the manifest names %s", ErrOperator, t.Name, got, r.Manifest.Volume)
	}
	return lag, nil
}

// roles has the leader say who is who, and whether a takeover could follow: a cluster that cannot come back is not powered off. It also writes
// down the last attempt that the leader knows, for that is none of this run.
func (r *Runner) roles(ctx context.Context) (admin.TakeoverFound, error) {
	leader := r.Manifest.leads()
	c, err := r.controller(ctx, leader)
	if err != nil {
		return admin.TakeoverFound{}, fmt.Errorf("%w: %s: %w", ErrOperator, leader.Name, err)
	}
	if c.State == "LOG_UNREADABLE" || c.Attempt != "" && !c.Over {
		return admin.TakeoverFound{}, fmt.Errorf("%w: %s does not say that no takeover is at work: %s %s", ErrOperator, leader.Name, c.State, c.Attempt)
	}
	r.Before = c.Attempt
	p, failed, err := r.settledPlan(ctx, leader)
	if err != nil {
		return p.Found, err
	}
	if len(p.Blocks) != 0 || failed != nil {
		return p.Found, errors.Join(fmt.Errorf("%w: no takeover could follow, so nothing is stopped: %+v", ErrWaiting, p.Blocks), failed)
	}
	return p.Found, r.haveRoles(p.Found, leader, r.Manifest.daemon(Sequencer).Node, r.Manifest.daemon(Partner).Node)
}

// settledPlan is takeoverPlan once nothing is in the way that passes by itself, and nothing else but names, or for as long as the limit of a daemon.
// One look at a disk can be too short for all its journals, and the next one goes on from there.
func (r *Runner) settledPlan(ctx context.Context, t Target, names ...string) (p admin.TakeoverPlan, failed, err error) {
	_, ended := r.until(ctx, r.left(r.Manifest.Limits.Daemon), func() bool {
		p, failed, err = r.takeoverPlan(ctx, t)
		p.Blocks = slices.DeleteFunc(p.Blocks, func(l admin.PlanLine) bool { return slices.Contains(names, l.Name) })
		return err != nil || len(p.Blocks) == 0 || slices.ContainsFunc(p.Blocks, func(l admin.PlanLine) bool { return !passes(l.Name) })
	})
	return p, failed, errors.Join(err, ended)
}

// passes says whether a block of a plan can be gone at the next one, without a hand of anybody.
func passes(block string) bool {
	return strings.HasPrefix(block, "WAITING(") || slices.Contains([]string{"DISK_HANGS", "ETCD_NO_ANSWER", "POLICY_CHANGED_MEANWHILE"}, block)
}

// takeoverPlan is what the daemon t says to a takeover with the names of the manifest. failed is that the command did not end well, as if something blocks.
func (r *Runner) takeoverPlan(ctx context.Context, t Target) (p admin.TakeoverPlan, failed, err error) {
	bounded, cancel := context.WithTimeout(ctx, seconds(r.Manifest.Limits.Daemon))
	defer cancel()
	raw, failed := r.Executor.Run(bounded, t, Plan)
	r.reviewed(failed)
	if err := json.Unmarshal(raw, &p); err != nil {
		return p, failed, fmt.Errorf("%w: %s gives no plan of a takeover: %w", ErrWaiting, t.Name, errors.Join(err, failed))
	}
	return p, failed, nil
}

// haveRoles holds that the plan made at the daemon t names these two nodes as the pair.
func (r *Runner) haveRoles(f admin.TakeoverFound, t Target, sequencer, partner string) error {
	if f.A == nil || f.B == nil || f.A.Node != sequencer || f.B.Node != partner || f.Node != t.Node || !f.Installed {
		return fmt.Errorf("%w: the roles are not those of the manifest: A %+v, B %+v, asked at %s", ErrOperator, f.A, f.B, f.Node)
	}
	return nil
}

// quiesces closes the clients. If the power went under them, there is no server any more that a mount could write to or end with: the clients are
// left as they are, and the power-off is no clean one.
func (r *Runner) quiesces(ctx context.Context) error {
	if r.Left {
		return nil
	}
	for _, t := range r.Manifest.of(Client) {
		if s := r.sameDaemons(ctx); len(s.gone) == 3 {
			return r.unclean(powerWent)
		}
		if _, err := r.brings(ctx, t, Stop, r.Manifest.Limits.Client); err != nil {
			return err
		}
	}
	return nil
}

const powerWent = "all daemons went down before the drain was complete"

// same are the daemons that run as they did at the beginning, those that are down, those in another launch, and those of which nobody can say.
type same struct {
	run                  []Target
	gone, other, unknown map[string]bool
}

func (r *Runner) sameDaemons(ctx context.Context) same {
	out := same{gone: map[string]bool{}, other: map[string]bool{}, unknown: map[string]bool{}}
	for _, t := range r.Manifest.of(Daemon) {
		switch s := r.observe(ctx, t); {
		case !s.known:
			out.unknown[t.Name] = true
		case !s.up:
			out.gone[t.Name] = true
		case s.id != r.Ran[t.Name]:
			out.other[t.Name] = true
		default:
			out.run = append(out.run, t)
		}
	}
	return out
}

// whole is nil if all three daemons run as they did at the beginning.
func (s same) whole() error {
	switch {
	case len(s.other) != 0:
		return fmt.Errorf("%w: %s: not the launch of the beginning", ErrOperator, names(s.other))
	case len(s.gone) != 0:
		return fmt.Errorf("%w: %s went down before the first stop, and others run: bring the volume back by a takeover first", ErrOperator, names(s.gone))
	case len(s.unknown) != 0:
		return fmt.Errorf("%w: nobody can say whether %s runs", ErrWaiting, names(s.unknown))
	}
	return nil
}

// drains waits for the cut. A daemon that went down by itself before it, with others that run, is a case for a takeover and not for a power-off:
// what they have is not to be ended on a guess. If all are down, the power went, and all that is left is to say so.
func (r *Runner) drains(ctx context.Context) error {
	if r.Left {
		return nil
	}
	r.Cut = nil // one of an earlier call says nothing about now
	if err := r.save(); err != nil {
		return err
	}
	if slices.Contains(r.Unclean, powerWent) {
		now := r.sameDaemons(ctx)
		if len(now.gone) == 3 {
			return nil
		}
		if len(now.run) == 3 { // they never went down: that look was wrong
			r.Unclean = slices.DeleteFunc(r.Unclean, func(s string) bool { return s == powerWent })
		}
	}
	if err := r.quiesces(ctx); err != nil { // a client that came back
		return err
	}
	now := r.sameDaemons(ctx)
	if len(now.gone) == 3 {
		return r.unclean(powerWent)
	}
	if a := r.Manifest.daemon(Sequencer).Name; now.gone[a] && len(now.run) == 2 && r.asked(Stop, a) {
		return r.unclean(a + " ended late, by a stop of an earlier call, and the drain behind that call was not complete")
	}
	if err := now.whole(); err != nil {
		return err
	}
	if err := r.room(r.Manifest.Limits.Drain, "the drain"); err != nil {
		return err
	}
	cut, held, err := r.settles(ctx, now.run)
	if err != nil {
		return err
	}
	if cut == nil {
		return fmt.Errorf("%w: not every write is on all three disks yet, and every daemon is left running: %v", ErrWaiting, held)
	}
	r.Cut = cut
	r.say("every write is on all three disks: %d journals", len(r.Cut.Tails)/2)
	return r.save()
}

// settles looks until two looks agree, two passes apart. Without a cut it gives what the last look had against one.
func (r *Runner) settles(ctx context.Context, daemons []Target) (found *Cut, held []string, err error) {
	var last map[string]look
	_, err = r.until(ctx, r.Manifest.Limits.Drain, func() bool {
		now := r.looks(ctx, daemons)
		if cut, ok := settled(last, now); ok {
			found = &cut
			return true
		}
		if last == nil || len(r.against(last))+len(r.against(now)) != 0 || !sameTails(last, now) {
			last = now // else the looks are too near to each other: the older one stays
		}
		return false
	})
	if found == nil {
		held = r.against(last)
	}
	return found, held, err
}

func sameTails(a, b map[string]look) bool {
	for node, l := range b {
		if !slices.Equal(a[node].tails, l.tails) {
			return false
		}
	}
	return true
}

// stopsStorage stops the sequencer first: without it nobody gets a new write confirmed, so the cut is the last one. Right before that stop all is
// looked at once more: no client is open, all three daemons run as at the beginning, and they say the same cut in new passes. Behind it there is no
// way back to a drain. A daemon that says something else then is stopped too, for its journal is on its disk, but the stop is no clean one.
func (r *Runner) stopsStorage(ctx context.Context) error {
	for _, role := range []string{Sequencer, Partner, Leader} {
		t := r.Manifest.daemon(role)
		is := r.observe(ctx, t)
		if is.known && !is.up {
			if role == Sequencer && r.Cut != nil && !r.asked(Stop, t.Name) { // it ended by itself
				now := r.sameDaemons(ctx)
				if len(now.gone) != 3 {
					return now.whole()
				}
				if err := r.unclean("all daemons went down behind the drain, before the last look at it"); err != nil {
					return err
				}
			}
			if role != Sequencer && len(r.Unclean) == 0 && !r.asked(Stop, t.Name) {
				if err := r.unclean(t.Name + " ended by itself behind the first stop, so nobody knows what it had last"); err != nil {
					return err
				}
			}
			if err := r.found(Stop, t, is); err != nil {
				return err
			}
			if err := r.leaves(); err != nil {
				return err
			}
			continue
		}
		switch {
		case !is.known:
			return fmt.Errorf("%w: nobody can say whether %s runs", ErrWaiting, t.Name)
		case is.id != r.Ran[t.Name]:
			return fmt.Errorf("%w: %s is not the launch of the beginning", ErrOperator, t.Name)
		}
		if role == Sequencer {
			if err := r.lastLook(ctx); err != nil {
				return err
			}
		} else if held := r.holdsCut(ctx); len(held) != 0 {
			if err := r.unclean(fmt.Sprintf("behind the first stop: %v", held)); err != nil {
				return err
			}
		}
		if _, err := r.brings(ctx, t, Stop, r.Manifest.Limits.Daemon); err != nil {
			return err
		}
		if err := r.leaves(); err != nil {
			return err
		}
	}
	return nil
}

// leaves is behind the first stop of a daemon of the volume.
func (r *Runner) leaves() error {
	if r.Left {
		return nil
	}
	r.Left = true
	return r.save()
}

// lastLook is right before the first stop. If anything went on since the drain, the drain begins again.
func (r *Runner) lastLook(ctx context.Context) error {
	now := r.sameDaemons(ctx)
	if err := now.whole(); err != nil {
		return err
	}
	if a := r.Manifest.daemon(Sequencer); r.asked(Stop, a.Name) { // by an earlier call: it can be about to end, and then it takes no part in a look
		answers, err := r.until(ctx, r.Manifest.Limits.Observe, func() bool { _, err := r.status(ctx, a); return err == nil })
		if err != nil {
			return err
		}
		if !answers {
			return r.unclean(a.Name + " was asked to end by an earlier call and gives no status, so nobody knows what went on since")
		}
	}
	if err := r.room(r.Manifest.Limits.Drain, "the last look before the first stop"); err != nil {
		return err
	}
	var again []string
	cut, held, err := r.settles(ctx, now.run)
	if err != nil {
		return err
	}
	if cut == nil || r.Cut == nil || !slices.Equal(cut.Tails, r.Cut.Tails) {
		again = append(held, "the journals went on")
	}
	for _, t := range r.Manifest.of(Client) { // behind the looks, so that a mount in between is seen
		if s := r.observe(ctx, t); !s.known || s.up {
			again = append(again, t.Name+" is "+s.String())
		}
	}
	if len(again) == 0 {
		return nil
	}
	r.Cut = nil
	if err := r.phase(Draining); err != nil {
		return err
	}
	return fmt.Errorf("%w: the drain begins again: %v", ErrWaiting, again)
}

// holdsCut is what the daemons that still run say other than the cut.
func (r *Runner) holdsCut(ctx context.Context) (held []string) {
	if r.Cut == nil {
		return nil // the power went before the drain, and that is said
	}
	now := r.sameDaemons(ctx)
	for _, name := range slices.Sorted(maps.Keys(now.other)) {
		held = append(held, name+" runs in another launch")
	}
	for _, name := range slices.Sorted(maps.Keys(now.unknown)) {
		held = append(held, name+": nobody can say whether it runs")
	}
	looks := r.looks(ctx, now.run)
	held = append(held, r.against(looks)...)
	for _, t := range now.run {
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

// allDown is the last look. A client that is open now can have writes that nobody took: that is no clean power-off.
func (r *Runner) allDown(ctx context.Context) error {
	for _, t := range r.Manifest.Targets {
		s := r.observe(ctx, t)
		switch {
		case s.known && !s.up:
		case t.Kind == Client:
			if err := r.each(func(v *Runner, _ context.Context) error {
				if !slices.ContainsFunc(v.Manifest.Targets, func(own Target) bool { return own.Name == t.Name }) {
					return nil
				}
				return v.unclean(t.Name + " is " + s.String() + " with the cluster down")
			})(ctx); err != nil {
				return err
			}
		default:
			return fmt.Errorf("%w: %s is %s", ErrOperator, t.Name, s)
		}
	}
	return nil
}
