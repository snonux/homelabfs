package powercycle

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// The phases of the maintenance of one node, in their order. PLANNED, QUIESCING, DRAINING, RECOVERING, OPENING and RETURNING are as in a power-off
// and the start behind it.
const (
	NodeStopping Phase = "NODE_STOPPING"
	NodeDown     Phase = "NODE_DOWN"
	NodeStarting Phase = "NODE_STARTING"
	NodeWhole    Phase = "NODE_WHOLE"
)

var (
	errOne = errors.New("this manifest is for the maintenance of one node: node-down and node-up")
	errAll = errors.New("this manifest has no maintain: it is for power-off and power-on")
)

// step is one phase with its work.
type step struct {
	phase Phase
	do    func(context.Context) error
}

// walk does the steps from the phase of the run on. A phase is written before its first effect.
func (r *Runner) walk(ctx context.Context, last Phase, other string, steps []step) (Report, error) {
	at := slices.IndexFunc(steps, func(s step) bool { return s.phase == r.Phase })
	if at < 0 {
		return r.report(ctx, last, fmt.Errorf("%w: %s; %s", errPhase, r.Phase, other))
	}
	for _, s := range steps[at:] {
		if err := ctx.Err(); err != nil {
			return r.report(ctx, last, fmt.Errorf("%w: %w", ErrWaiting, err))
		}
		if err := r.phase(s.phase); err != nil {
			return r.report(ctx, last, err)
		}
		if err := s.do(ctx); err != nil {
			return r.report(ctx, last, err)
		}
	}
	return r.report(ctx, last, r.ends())
}

// Down takes the node of the manifest out of the cluster, and the two others serve on. If the node has a role, a takeover gives it to another one
// first: its clients move, the daemon ends in order, and the fence broker ends its guest. The third node has none, and only ends. A call that ended
// before NODE_DOWN is given again.
func (r *Runner) Down(ctx context.Context) (Report, error) {
	if r.Manifest.Maintain == "" {
		return Report{}, errAll
	}
	if err := r.begin(true); err != nil {
		return Report{}, err
	}
	steps := []step{{Planned, r.plansOne}, {Quiescing, r.each((*Runner).quiescesOne)}, {Draining, r.each((*Runner).drainsOne)}, {NodeStopping, r.stopsNode}}
	if !r.Manifest.views()[0].idle {
		steps = append(steps, step{Recovering, r.recovers}, step{Opening, r.each((*Runner).opensOne)})
	}
	return r.walk(ctx, NodeDown, "the maintenance of another node, or of this one again, needs a new run", append(steps, step{NodeDown, r.each((*Runner).oneIsDown)}))
}

// Back brings the node back once its maintenance is over, and ends when all three nodes have every write again. Before that no other node may go.
func (r *Runner) Back(ctx context.Context) (Report, error) {
	if r.Manifest.Maintain == "" {
		return Report{}, errAll
	}
	if err := r.begin(false); err != nil {
		return Report{}, err
	}
	if r.Phase == NodeDown && r.Done { // not looked at again: the guest may run by now, as the maintenance started it
		if err := r.phase(NodeStarting); err != nil {
			return r.report(ctx, NodeWhole, err)
		}
	}
	return r.walk(ctx, NodeWhole, "end the node-down first", []step{{NodeStarting, r.each((*Runner).startsOne)}, {Returning, r.each((*Runner).returnsOne)},
		{NodeWhole, r.each((*Runner).allWhole)}})
}

// takesOver says whether the node has a role that has to go to another one first.
func (r *Runner) takesOver() bool { return r.Manifest.gone().Role != Third }

// movers are the clients that have to go to another node.
func (m Manifest) movers() (out []Target) {
	for _, t := range m.of(Client) {
		if m.moves(t) {
			out = append(out, t)
		}
	}
	return out
}

// plansOne looks at everything before the first effect. All of it has to run, and every node has to be whole: only one node is ever away.
func (r *Runner) plansOne(ctx context.Context) error {
	if err := r.allRuns(ctx); err != nil {
		return err
	}
	if err := r.each((*Runner).isWhole)(ctx); err != nil {
		return err
	}
	r.Now = map[string]string{} // the guests run on in these launches, and the broker may end only this one of the node that goes
	for _, t := range r.Manifest.of(Guest) {
		r.Now[t.Name] = r.Ran[t.Name]
	}
	return r.room(r.Manifest.closing()+r.Manifest.stopping(), "all of it, from the first client to the takeover,")
}

// closing is how long everything before the first stop of a daemon can take, and stopping what comes behind it: nothing ends without the time to have
// its role given to another one, for until then the volume serves nobody.
func (m Manifest) closing() (n int) {
	for _, v := range m.views() {
		n += len(v.movers())*m.Limits.Client + m.Limits.Drain
	}
	return n
}

func (m Manifest) stopping() (n int) {
	idle := false
	for _, v := range m.views() {
		if n += m.Limits.Daemon; v.gone().Role != Third {
			n += m.Limits.Daemon // the start of the takeover
		}
		idle = v.idle
	}
	if idle {
		return n + m.Limits.Guest
	}
	return n + m.Limits.Recover
}

// isWhole is for one volume.
func (r *Runner) isWhole(ctx context.Context) error {
	for _, t := range r.Manifest.of(Daemon) {
		lag, err := r.hasVolume(ctx, t)
		if err != nil {
			return err
		}
		if lag.Transactions != nil && !r.Manifest.WritesStop {
			return fmt.Errorf("%w: %s joins transactions, and such a volume can take no writes while a node is away: set writes_stop if its users know", ErrOperator, t.Name)
		}
	}
	found, err := r.roles(ctx)
	if err != nil {
		return err
	}
	if !r.takesOver() && !found.TakenOver {
		return fmt.Errorf("%w: no takeover ever gave the roles of this volume, and until then a second start of %s gets none: maintain another node first", ErrOperator, r.Manifest.gone().Name)
	}
	return r.noneIsIll(ctx)
}

// noneIsIll holds that no node has anything against it, and that both that stay would have a part in the takeover. The leader alone says nothing of
// what stands against it at the other one, and that would show only once the node is down and nobody serves.
func (r *Runner) noneIsIll(ctx context.Context) error {
	if held := r.ill(ctx); len(held) != 0 {
		return fmt.Errorf("%w: a node is not whole, so no other one goes: %v", ErrWaiting, held)
	}
	if !r.takesOver() {
		return nil
	}
	leader := r.Manifest.leads()
	for _, t := range r.Manifest.pair() {
		if t.Node == leader.Node {
			continue // roles has asked it
		}
		if err := r.couldTakeOver(ctx, t, takeover.BlockLostNode); err != nil { // B is the lost node, and a plan that is not made at A is about A
			return err
		}
	}
	return nil
}

// couldTakeOver holds that nothing stands against a takeover at t, but for these blocks, which are only about the names in the command. What passes by
// itself, as a session that is new, gets a little time.
func (r *Runner) couldTakeOver(ctx context.Context, t Target, names ...string) error {
	var is error
	_, err := r.until(ctx, r.left(r.Manifest.Limits.Observe), func() bool {
		is = r.blocksNothing(ctx, t, names)
		return !errors.Is(is, ErrWaiting)
	})
	return errors.Join(is, err)
}

func (r *Runner) blocksNothing(ctx context.Context, t Target, names []string) error {
	p, failed, err := r.takeoverPlan(ctx, t)
	if err != nil {
		return err
	}
	if p.Found.Node != t.Node {
		return fmt.Errorf("%w: the plan of %s is one of node %q", ErrOperator, t.Name, p.Found.Node)
	}
	against := slices.DeleteFunc(slices.Clone(p.Blocks), func(l admin.PlanLine) bool { return slices.Contains(names, l.Name) })
	if len(against) != 0 || len(p.Blocks) == 0 && failed != nil {
		return errors.Join(fmt.Errorf("%w: %s could have no part in a takeover: %+v", ErrWaiting, t.Name, against), failed)
	}
	return nil
}

// ill is what stands against taking a node away now, whatever the clients write meanwhile.
func (r *Runner) ill(ctx context.Context) (held []string) {
	for _, t := range r.Manifest.of(Daemon) {
		lag, err := r.status(ctx, t)
		if err != nil {
			held = append(held, t.Name+": it gives no status")
			continue
		}
		for _, h := range r.illness(lag, t) {
			held = append(held, t.Name+": "+h)
		}
	}
	return held
}

// illness is what the status of t says against it, whatever goes on meanwhile. Only the node that is the third one now may be one that never leads
// again in this launch. It also has the journals of each launch since the last takeover, more than a status has room for after some of them. What is not
// CURRENT comes first there, so if all that it shows is, the rest is too.
func (r *Runner) illness(lag admin.ReplicationLag, t Target) []string {
	if r.isThird(t) && len(lag.Entries) != 0 && !slices.ContainsFunc(lag.Entries, func(e admin.LagEntry) bool { return e.State != "CURRENT" }) {
		lag.Omitted = 0
	}
	if r.isThird(t) && lag.Takeover != nil && lag.Takeover.Restart != "" {
		its := *lag.Takeover
		its.Restart = ""
		lag.Takeover = &its
	}
	holds := sick(lag)
	if !lag.Enabled || lag.Stopped != "" {
		holds = append(holds, "it delivers nothing: "+lag.Stopped)
	}
	return holds
}

func (r *Runner) isThird(t Target) bool {
	_, _, third := roleNow(r.Manifest, r.Phase)
	return t.Node == third.Node
}

// closed is what a status says against a node that goes on while another one is away.
func closed(lag admin.ReplicationLag) (holds []string) {
	if !lag.Enabled || lag.Stopped != "" {
		holds = append(holds, "it delivers nothing: "+lag.Stopped)
	}
	if lag.NotInstalled != nil {
		holds = append(holds, "no authority: "+lag.NotInstalled.Reason)
	}
	if lag.EtcdGate == nil || lag.EtcdGate.State != "OPEN" {
		holds = append(holds, "its etcd gate is not open")
	}
	if lag.Takeover == nil || lag.Takeover.Stopped != nil {
		holds = append(holds, "a takeover has stopped it, or it knows of none")
	}
	return holds
}

// quiescesOne closes the clients that move. The others stay, and wait at most while the pair is stopped.
func (r *Runner) quiescesOne(ctx context.Context) error {
	if r.Left {
		return nil
	}
	for _, t := range r.Manifest.movers() {
		if err := r.sameDaemons(ctx).whole(); err != nil {
			return err
		}
		if _, err := r.brings(ctx, t, Stop, r.Manifest.Limits.Client); err != nil {
			return err
		}
	}
	return nil
}

// drainsOne waits until all that was written up to now is on all three disks, so also every write that was confirmed to a client that moves. What
// the other clients write meanwhile is on two disks when they hear of it, as always.
func (r *Runner) drainsOne(ctx context.Context) error {
	if r.Left {
		return nil
	}
	r.Cut = nil
	if err := r.save(); err != nil {
		return err
	}
	if t, now := r.Manifest.gone().Name, r.sameDaemons(ctx); now.gone[t] && len(now.run) == 2 && r.asked(Stop, t) { // no way back: it gets no role again
		if err := r.unclean(t + " ended late, by a stop of an earlier call, and the drain behind that call was not complete"); err != nil {
			return err
		}
		return r.leaves()
	}
	if err := r.quiescesOne(ctx); err != nil { // a client that came back
		return err
	}
	if err := r.sameDaemons(ctx).whole(); err != nil {
		return err
	}
	if err := r.room(r.Manifest.Limits.Drain, "the drain"); err != nil {
		return err
	}
	cut, held, err := r.reaches(ctx, r.Manifest.of(Daemon), r.Manifest.Limits.Drain)
	if err != nil {
		return err
	}
	if cut == nil {
		return fmt.Errorf("%w: not every write is on all three disks yet, and every daemon is left running: %v", ErrWaiting, held)
	}
	r.Cut = cut
	r.say("all that was written is on all three disks")
	return r.save()
}

// reaches waits until all that these daemons had when it began is at every other node. The first look only says when that is: a pass that was on its
// way then may have read a journal before its last frame. So the ends that count are those of a look two passes later.
func (r *Runner) reaches(ctx context.Context, daemons []Target, limit int) (cut *Cut, held []string, err error) {
	var first, ends map[string]look
	_, err = r.until(ctx, limit, func() bool {
		now := map[string]look{}
		held = nil
		for _, t := range daemons {
			lag, err := r.status(ctx, t)
			if err != nil {
				held = append(held, t.Name+": it gives no status")
				continue
			}
			now[t.Node] = r.lookAtOne(lag, t)
			for _, h := range now[t.Node].holds {
				held = append(held, t.Name+": "+h)
			}
		}
		switch {
		case len(held) != 0:
			return false
		case first == nil:
			first = now
		case ends == nil && passed(first, now):
			ends = now
		}
		if ends == nil {
			held = []string{"no two passes yet"}
			return false
		}
		if held = behind(ends, now); len(held) == 0 {
			cut = &Cut{}
			for _, node := range slices.Sorted(maps.Keys(now)) {
				cut.Tails = append(cut.Tails, now[node].tails...)
			}
		}
		return cut != nil
	})
	return cut, held, err
}

// lookAtOne is what t says of the journals of its own, and where they end. A third node that only keeps copies can have none.
func (r *Runner) lookAtOne(lag admin.ReplicationLag, t Target) look {
	l := look{passes: lag.Passes, owed: map[Tail]uint64{}, holds: r.illness(lag, t)}
	at := map[string]bool{}
	for _, e := range lag.Entries {
		if e.State == "CONFLICT" || e.State == "LOST" { // else it is only behind, or about to be
			l.holds = append(l.holds, fmt.Sprintf("journal %s at %s is %s", e.StreamJournal, e.ReplicaNode, e.State))
		}
		if e.StreamOrigin == t.Node {
			at[e.ReplicaNode] = true
		}
		l.tails = append(l.tails, Tail{Origin: e.StreamOrigin, Journal: e.StreamJournal, At: e.ReplicaNode, Through: e.Through})
		l.owed[Tail{Origin: e.StreamOrigin, Journal: e.StreamJournal, At: e.ReplicaNode}] = e.OwedTail
	}
	for _, o := range r.Manifest.of(Daemon) {
		if o.Node != t.Node && !at[o.Node] && (!r.isThird(t) || len(at) != 0) {
			l.holds = append(l.holds, "it names nothing that "+o.Node+" has of it")
		}
	}
	slices.SortFunc(l.tails, compareTails)
	return l
}

func passed(before, now map[string]look) bool {
	for node, l := range now {
		if b, ok := before[node]; !ok || l.passes < b.passes+2 {
			return false
		}
	}
	return true
}

// behind names each journal that has not come to its end in ends everywhere. One that is not named any more counts as behind.
func behind(ends, now map[string]look) (held []string) {
	for _, node := range slices.Sorted(maps.Keys(ends)) {
		has := map[Tail]uint64{}
		for _, t := range now[node].tails {
			has[Tail{Origin: t.Origin, Journal: t.Journal, At: t.At}] = t.Through
		}
		for _, t := range ends[node].tails {
			key := Tail{Origin: t.Origin, Journal: t.Journal, At: t.At}
			if want := ends[node].owed[key]; has[key] < want {
				held = append(held, fmt.Sprintf("%s has %d of %d frames of journal %s", t.At, has[key], want, t.Journal))
			}
		}
	}
	return held
}

// stopsNode ends the daemons of the node, and then its guest, unless the fence broker has to. One that ends by itself proves nothing to a takeover.
// Right before the first stop every volume is looked at once more, so that none is closed while another one cannot follow.
func (r *Runner) stopsNode(ctx context.Context) error {
	if err := r.each((*Runner).lastLookAtOne)(ctx); err != nil {
		return err
	}
	if err := r.each((*Runner).stopsOne)(ctx); err != nil {
		return err
	}
	v := r.Manifest.views()[0]
	if !v.idle {
		return nil
	}
	g := v.guest(v.gone().Node)
	if s := r.observe(ctx, g); s.known && s.up && s.id != r.Ran[g.Name] {
		return fmt.Errorf("%w: %s runs in launch %s, and began in %s: somebody started it", ErrOperator, g.Name, s.id, r.Ran[g.Name])
	}
	if err := r.each((*Runner).pairServes)(ctx); err != nil { // another node may have gone since, and then this guest is the one that is needed
		return err
	}
	_, err := r.brings(ctx, g, Stop, r.Manifest.Limits.Guest)
	return err
}

// stopsOne ends the daemon of the node.
func (r *Runner) stopsOne(ctx context.Context) error {
	t := r.Manifest.gone()
	is := r.observe(ctx, t)
	switch {
	case !is.known:
		return fmt.Errorf("%w: nobody can say whether %s runs", ErrWaiting, t.Name)
	case !is.up && !r.asked(Stop, t.Name):
		r.note(t.Name + " ended by itself behind the drain")
		if err := r.save(); err != nil {
			return err
		}
	case is.up && is.id != r.Ran[t.Name]:
		return fmt.Errorf("%w: %s is not the launch of the beginning", ErrOperator, t.Name)
	case is.up:
		if err := r.othersStay(ctx); err != nil {
			return err
		}
	}
	if _, err := r.brings(ctx, t, Stop, r.Manifest.Limits.Daemon); err != nil {
		return err
	}
	return r.leaves()
}

// lastLookAtOne holds that the clients that move are closed, that both others run as at the beginning, that a takeover could follow, and that there is
// time for it.
func (r *Runner) lastLookAtOne(ctx context.Context) error {
	t := r.Manifest.gone()
	if is := r.observe(ctx, t); is.known && !is.up { // no way back. That a stop was asked for says nothing: it may never have come there
		return nil
	}
	if err := r.sameDaemons(ctx).whole(); err != nil {
		return err
	}
	if _, err := r.roles(ctx); err != nil {
		return err
	}
	if err := r.noneIsIll(ctx); err != nil {
		return err
	}
	if err := r.othersStay(ctx); err != nil {
		return err
	}
	return r.room(r.whole.stopping(), "the stop and what follows it")
}

// othersStay is the last of it, right before the stop.
func (r *Runner) othersStay(ctx context.Context) error {
	if err := r.restUp(ctx); err != nil {
		return err
	}
	for _, t := range r.Manifest.movers() {
		if s := r.observe(ctx, t); !s.known || s.up {
			r.Cut = nil
			if err := r.phase(Draining); err != nil {
				return err
			}
			return fmt.Errorf("%w: the drain begins again: %s is %s", ErrWaiting, t.Name, s)
		}
	}
	return nil
}

// restUp holds that the coordination and the two nodes that stay run as they did.
func (r *Runner) restUp(ctx context.Context) error {
	for _, t := range r.Manifest.of(Coordination) {
		if s := r.observe(ctx, t); !s.known || !s.up {
			return fmt.Errorf("%w: %s is %s", ErrWaiting, t.Name, s)
		}
	}
	if err := r.pairLives(ctx); err != nil {
		return err
	}
	for _, d := range r.Manifest.pair() { // while another node is away, a guess is not enough
		for _, t := range []Target{r.Manifest.guest(d.Node), d} {
			if s := r.observe(ctx, t); !s.known || !s.up {
				return fmt.Errorf("%w: %s is %s", ErrWaiting, t.Name, s)
			}
		}
	}
	return nil
}

// opensOne lets the clients in that had to move, once the pair serves. One that is mounted already, and not by this run, is still at its old node.
func (r *Runner) opensOne(ctx context.Context) error {
	if err := r.pairServes(ctx); err != nil {
		return err
	}
	for _, t := range r.Manifest.movers() {
		if s := r.observe(ctx, t); s.known && s.up && !r.asked(Start, t.Name) {
			return fmt.Errorf("%w: %s is %s, and this run did not open it: unmount it, so that it comes to the right node", ErrOperator, t.Name, s)
		}
	}
	return r.lets(ctx, r.Manifest.movers())
}

func (r *Runner) pairServes(ctx context.Context) error {
	if err := r.restUp(ctx); err != nil {
		return err
	}
	for _, t := range r.Manifest.pair() {
		lag, err := r.status(ctx, t)
		if err != nil {
			return fmt.Errorf("%w: %s: %w", ErrWaiting, t.Name, err)
		}
		if held := closed(lag); len(held) != 0 {
			return fmt.Errorf("%w: %s does not serve: %v", ErrWaiting, t.Name, held)
		}
	}
	return nil
}

// roleNow is who has which role now: until the takeover of this run has finished, those of the manifest.
func roleNow(m Manifest, at Phase) (sequencer, partner, third Target) {
	gone := m.gone()
	pair := m.pair()
	if gone.Role == Third || slices.Contains([]Phase{Planned, Quiescing, Draining, NodeStopping, Recovering}, at) {
		return m.daemon(Sequencer), m.daemon(Partner), m.daemon(Third)
	}
	return pair[0], pair[1], gone
}

// oneIsDown is the last look of node-down. The daemons themselves have to say the new roles.
func (r *Runner) oneIsDown(ctx context.Context) error {
	t := r.Manifest.gone()
	for _, down := range []Target{t, r.Manifest.guest(t.Node)} {
		if s := r.observe(ctx, down); !s.known || s.up {
			return fmt.Errorf("%w: %s is %s, and nobody works on that node before it is down", ErrOperator, down.Name, s)
		}
	}
	if err := r.stays(ctx); err != nil {
		return err
	}
	if !r.takesOver() {
		return nil
	}
	p, _, err := r.takeoverPlan(ctx, r.Manifest.leads()) // its names are those of the old authority, so that it blocks now says nothing
	if err != nil {
		return err
	}
	s, b, _ := roleNow(r.Manifest, r.Phase)
	return r.haveRoles(p.Found, r.Manifest.leads(), s.Node, b.Node)
}

// stays holds that what had to go on did: the pair serves, and each client that ran at the beginning runs.
func (r *Runner) stays(ctx context.Context) error {
	if err := r.pairServes(ctx); err != nil {
		return err
	}
	for _, t := range r.Manifest.of(Client) {
		if s := r.observe(ctx, t); (!s.known || !s.up) && (r.Ran[t.Name] != "" || r.Manifest.moves(t)) {
			return fmt.Errorf("%w: %s is %s", ErrOperator, t.Name, s)
		}
	}
	return nil
}

// startsOne starts the guest in a new launch, or takes one as it is that the maintenance started. Its daemon has to be off until it has its files.
func (r *Runner) startsOne(ctx context.Context) error {
	if err := r.restUp(ctx); err != nil {
		return err
	}
	t := r.Manifest.gone()
	if s := r.observe(ctx, t); s.known && s.up && !r.asked(Start, t.Name) {
		return fmt.Errorf("%w: %s runs, and this run did not start it: end it, so that it gets what it needs first", ErrOperator, t.Name)
	}
	return r.boots(ctx, t)
}

// returnsOne starts the daemon as one that keeps copies, and waits until it has all that the pair has now.
func (r *Runner) returnsOne(ctx context.Context) error {
	t := r.Manifest.gone()
	if err := r.restUp(ctx); err != nil {
		return err
	}
	if err := r.joins(ctx, t); err != nil {
		return err
	}
	if err := r.hasItsPart(ctx, t); err != nil {
		return err
	}
	cut, held, err := r.reaches(ctx, r.Manifest.pair(), r.left(r.Manifest.Limits.Copies))
	if err != nil {
		return err
	}
	if cut == nil {
		return errors.Join(fmt.Errorf("%w: not every copy is there yet: %v", ErrWaiting, held), r.pairLives(ctx))
	}
	r.say("%s has every write again", t.Name)
	return nil
}

// allWhole is the last look of node-up. The node has to be one that could have a part in the next takeover, as another one may go now.
func (r *Runner) allWhole(ctx context.Context) error {
	t := r.Manifest.gone()
	for _, up := range []Target{r.Manifest.guest(t.Node), t} {
		if s := r.observe(ctx, up); !s.known || !s.up {
			return fmt.Errorf("%w: %s is %s", ErrOperator, up.Name, s)
		}
	}
	lag, err := r.hasVolume(ctx, t)
	if err != nil {
		return err
	}
	if held := r.illness(lag, t); len(held) != 0 {
		return fmt.Errorf("%w: %s: %v", ErrWaiting, t.Name, held)
	}
	var old []string // the command has the names of the authority before the takeover
	if r.takesOver() {
		old = []string{takeover.BlockLostNode, takeover.BlockAuthority}
	}
	if err := r.couldTakeOver(ctx, t, old...); err != nil {
		return err
	}
	return r.stays(ctx)
}
