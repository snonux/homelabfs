package takeover

// The look: everything that has to be true before D2, at both nodes that are not A, in etcd and
// in the logs of this node. It writes nothing. A command makes it once before there is an attempt, D1
// makes it again, and so does D5.

import (
	"bytes"
	"context"
	"errors"
	"slices"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// Command is what the operator says. It names what is to end, so that nobody ends another thing.
type Command struct {
	Volume    record.UUID
	LostNode  record.UUID
	Authority record.Hash
	// Supersedes are the live attempts that this one takes the place of.
	Supersedes []record.UUID
	// NodesGone are the nodes of which the operator says that no controller runs there any more.
	NodesGone []record.UUID
	// OwnerStays: B alone is lost, or the third node alone, and A lives. The attempt is led by A, which stays the sequencer. The third node
	// becomes the partner, or B stays it (partner.go).
	OwnerStays bool
	// OnB: the operator wants the controller at the node of B, though C is the better place.
	OnB bool
	// Cold: B is over too, and the operator says that the fence broker can prove the end of every launch before the present ones.
	Cold bool
	// StopsRecorded: the operator says that the fence broker recorded the stop of each earlier launch of a guest, or the later start behind it
	// in the same boot of the host. The look cannot see that, and C3 asks the broker, whose word alone counts. If it has none, the attempt waits there with the volume closed.
	StopsRecorded bool
	// Admit is a node that the successor takes in beside those of the authority, and CopyTo one that keeps a copy from then on in the place of
	// LostNode; zero for none (admit.go).
	Admit, CopyTo record.UUID
}

// Facts is what one node says of itself, of one look. What it does not know it has to name as a
// block: unknown is never "no block".
type Facts struct {
	By        record.Launch          // the launch that looked, and that will be asked
	Authority record.NormalAuthority // the one that it runs under
	Members   []record.UUID          // the volumes that depend on one another as far as it can tell, none if it cannot
	// Blocks are what a plan at that node would name. That it is stopped is one only if no attempt of
	// Answered stopped it.
	Blocks   []Line
	Gate     bool   // it closes its gate at the first look at etcd that fails or finds an attempt (all_origin_etcd_gate)
	Etcd     uint64 // the ID of the etcd that this gate saw at its last look, 0 if that failed. No takeover reads it
	Room     bool   // for one more successor beside its authority file (normalnode.SuccessorFiles.Room)
	Registry uint64 // the revision of its registry
	Epoch    uint64 // the floor of its promises for the closure, with Term (promise.Floor.Effective)
	Term     uint64
	Answered []record.UUID // every attempt over the closure that it gave an answer to
	// Launches are those under the authority that its logs, its answers and its sessions know, of any node. C4 needs a
	// close of each.
	Launches []record.Launch
	// Work is how much it has of each journal, its own ones and its copies.
	Work []record.JournalWork
	Asks uint8 // the highest one of S1 to V1 that it knows (record.ReportAsk), 0 for a build from before that is said
	// Activated is the activation that it keeps on its disk (normalnode.SuccessorFiles.KeepActivation), nil for none. One that it
	// cannot read is a block.
	Activated *record.SeenActivation
	// Space is what its disks have room for, nil if it does not know all of its journals now: then a block of its own says so.
	Space *record.FactsSpace
	// Starts are those that it can begin a recovery at, nil without transactions, or if it cannot say it: then so too.
	Starts *record.FactsStarts
	// Ends show a disk that was set back (setBack), nil if it does not know all of its journals and starts, or for a build from before that is said.
	Ends *record.FactsEnds
	// Spare is a node that has a place prepared and is not admitted yet, zero for none or for a build from before that is said (Command.Admit).
	Spare record.UUID
}

// seen is what a look without a line found.
type seen struct {
	authority  record.NormalAuthority
	launches   [2]record.Launch // that said something, also if lines stand against them
	pair       [2]record.Launch // A' and B'
	etcd       Etcd
	supersedes []record.UUID // every attempt that has the volume in etcd or in the log of this node
}

func (s seen) volume() record.UUID { return s.authority.Volumes[0].Volume }

// lookAtBegun: C4 reads the logs of all earlier attempts for their launches. One that cannot be read, or does not name its pair,
// has to be known before a node is stopped, and before A is. An attempt begins with what they say too, so an earlier directory
// that is moved away is not missed.
func (c *Controller) lookAtBegun(ctx context.Context, l *lines, volume record.UUID, old record.Hash) error {
	known, err := c.begun(ctx, volume, old)
	switch {
	case err == nil:
		c.tells(old, known)
	case errors.Is(err, transition.ErrNoPair):
		l.add(BlockDiscovery, NeedsNoPair, "%v", err)
	case !l.damaged(err):
		return errors.Join(err, ctx.Err())
	}
	return nil
}

// look gives every line that it finds. own is the attempt that looks, zero before there is one. An
// error is the end of ctx or of a log.
func (c *Controller) look(ctx context.Context, cmd Command, own record.UUID) (s seen, l lines, err error) {
	lost := c.asksLost(ctx, cmd)
	here, err := c.cfg.Facts(ctx, c.self().Node)
	if err != nil {
		l.facts(err, BlockDiscovery, "see to this node", "this node")
		return s, l, ctx.Err()
	}
	other, ok := l.shape(cmd, here, c.self())
	if !ok {
		return s, l, nil
	}
	s.authority = here.Authority
	c.tells(cmd.Authority, here.Launches)
	there, err := c.cfg.Facts(ctx, other)
	if err == nil && there.By.Node != other {
		err = errors.New("the answer is of another node")
	}
	if err != nil {
		l.facts(err, BlockPartner, "start the daemon of that node and see to the network between the two", "node "+other.String())
		l.succeeded(ReadEtcd(ctx, c.cfg.Etcd, s.volume()), cmd.Authority) // B can be gone since a takeover activated its authority
		return s, l, ctx.Err()
	}
	s.launches = [2]record.Launch{here.By, there.By}
	if hash, err := record.NormalAuthorityHash(there.Authority); err == nil && hash == cmd.Authority { // else it tells about another one
		c.tells(hash, there.Launches)
	}
	switch {
	case cmd.OwnerStays:
		s.pair = [2]record.Launch{here.By, there.By}
	case cmd.Cold:
		l.coldPair(&s, here, there)
	default:
		l.launches(&s, here, there)
	}
	l.together(append([]record.UUID{own}, cmd.Supersedes...), here, there)
	l.rooms(here, there)
	c.setBack(ctx, &l, here, there)
	c.setBackByLost(ctx, &l, lost(), here, there)
	l.starts(here, there)
	l.preferC(cmd, s.authority, c.self().Node, other)
	for _, f := range []Facts{here, there} {
		if c.cfg.Close == nil || c.cfg.Close.Survey == nil { // such an attempt ends before there is a successor to serve
			f.Blocks = slices.DeleteFunc(slices.Clone(f.Blocks), func(b Line) bool { return b.Name == BlockCannotServe })
		}
		// An attempt that gave this node up closed the joins for it, and the promise of this one, which names that attempt, opens them: then another
		// node is the lost one. A takeover gives its launch no right from its record either: that is on its own disk, where the survey reads it.
		if cmd.Cold || len(cmd.Supersedes) != 0 {
			f.Blocks = slices.DeleteFunc(slices.Clone(f.Blocks), func(b Line) bool { return b.Name == BlockJoinsClosed })
		}
		l.node(cmd, f)
	}
	if there.Registry != here.Registry || here.Registry != c.cfg.Ask.Revision {
		l.add(BlockRegistry, "a person: find out which one is wrong; "+noRaise, "node %s has registry revision %d, node %s %d, and this controller %d", c.self().Node, here.Registry, other, there.Registry, c.cfg.Ask.Revision)
	}
	l.selected(ctx, c.cfg.Close, s.authority, cmd.LostNode)
	if err := c.lookAtBegun(ctx, &l, s.volume(), cmd.Authority); err != nil {
		return s, l, err
	}
	c.fences(ctx, &l, cmd, own, s) // with all launches that are known by now
	l.admits(cmd.Admit, s.authority, here, there)
	l.copiesTo(cmd, s.authority)
	l.emergency(c.cfg.Emergency(ctx))
	// After the nodes, or a promise of a later attempt would look like an old copy of etcd.
	s.etcd = ReadEtcd(ctx, c.cfg.Etcd, s.volume())
	l = append(l, s.etcd.Blocks(s.authority, cmd.Authority, here.Registry)...)
	l.policyAdmits(cmd.Admit, s.authority, s.etcd)
	if s.etcd.Err == nil {
		err = errors.Join(c.kept(ctx, &l, s), c.committedBefore(ctx, &l, s, here, there), c.restored(ctx, &l, s, here, there), c.live(ctx, &l, &s, cmd, own, there))
	}
	c.behindASuccessor(ctx, &l, s)
	return s, l, errors.Join(err, ctx.Err())
}

// shape is what the command and the authority of this node come to alone. other is the third node.
func (l *lines) shape(cmd Command, f Facts, self record.Launch) (other record.UUID, ok bool) {
	const name = "make a plan, and name exactly what is to end"
	a := f.Authority
	if hash, err := record.NormalAuthorityHash(a); err != nil || hash != cmd.Authority {
		l.add(BlockAuthority, name, "authority %x is named, but this node has %x (%v)", cmd.Authority[:], hash[:], err)
		return other, false
	}
	if len(a.Volumes) != 1 {
		l.add(BlockVolumes, "none: the first version takes over one volume only", "the closure has %d volumes", len(a.Volumes))
		return other, false
	}
	if v := a.Volumes[0]; v.Volume != cmd.Volume {
		l.add(BlockVolume, name, "volume %s is named, but the authority has %s", cmd.Volume, v.Volume)
	} else if err := KnowsCopies(a); err != nil {
		l.add(BlockCopies, NeedsCopies, "%v", err)
	}
	switch {
	case cmd.OwnerStays:
		l.ownerStays(cmd, a, self)
	default:
		if a.Sequencer.Node != cmd.LostNode {
			l.add(BlockLostNode, name, "node %s is named, but the sequencer A is %s", cmd.LostNode, a.Sequencer.Node)
		}
		if a.Sequencer.Node == self.Node {
			l.add(BlockOnA, "give it on one of the other two nodes; if another node is the lost one and this one is well, say so (--owner-stays)", "this node is A, the one that a takeover replaces")
		}
	}
	if !slices.Contains(a.Volumes[0].Replicas, self.Node) {
		l.add(BlockNotInS, "give it on a node of the authority that keeps a copy of the volume", "this node is not one of the nodes with a copy")
	}
	if f.By != self {
		l.add(BlockOwnLaunch, "a person: this is a fault in the daemon. "+RestartCost, "the facts of this node are of launch %s, and it runs as %s", f.By.Incarnation, self.Incarnation)
	}
	if len(*l) > 0 {
		return other, false
	}
	rest := slices.DeleteFunc(slices.Clone(a.Volumes[0].Replicas), func(n record.UUID) bool { return n == cmd.LostNode || n == self.Node })
	return rest[0], true
}

// launches finds the pair (docs/spec/Takeover/03-fr3-promotion-and-admission.md, "Choosing the
// prospective pair"): B, in the launch that has the RAM of the old authority, and the third node.
func (l *lines) launches(s *seen, here, there Facts) {
	b := s.authority.OwnerPartner
	const over = NeedsCold
	switch {
	case here.By == b:
		s.pair = [2]record.Launch{here.By, there.By}
	case there.By == b:
		s.pair = [2]record.Launch{there.By, here.By}
	case here.By.Node == b.Node:
		l.add(BlockOwnLaunch, over, "this node runs as launch %s, but the authority names %s as B", here.By.Incarnation, b.Incarnation)
	default:
		l.add(BlockOtherLaunch, over, "node %s runs as launch %s, but the authority names %s as B", there.By.Node, there.By.Incarnation, b.Incarnation)
	}
}

// together: S2 brings each node what the other has, and then each has to report all of it. Of one node alone its own blocks
// say it. The margin is for what is written up to C1: little, once both have answered a step of one of attempts, which are those
// against this authority.
func (l *lines) together(attempts []record.UUID, here, there Facts) {
	most := uint64(record.MaxReportWork)
	if slices.ContainsFunc(attempts, func(id record.UUID) bool {
		return slices.Contains(here.Answered, id) && slices.Contains(there.Answered, id)
	}) {
		most += record.ReportWorkMargin - record.ReportWorkUnderWay
	}
	if n := together(here.Work, there.Work); n > most {
		l.add(BlockReport, "none: one takeover takes no more, and no trim runs beside all_origin_retirement. A copy into a new volume keeps the files",
			"the two nodes together have %d MiB of frames, each with 1 KiB more, and a report behind C1 reads %d: then the volume would stay closed", n>>20, most>>20)
	}
}

// preferC refuses a command at B unless the operator asks for it. An attempt whose controller is there can only be
// replaced there, so the way stays open.
func (l *lines) preferC(cmd Command, a record.NormalAuthority, self, other record.UUID) {
	if a.OwnerPartner.Node != self || cmd.OnB || cmd.Cold || cmd.OwnerStays { // behind a cold start neither node has anything in RAM
		return
	}
	l.add(BlockOnB, "give it on node "+other.String()+", which is C: if the daemon with the controller ends there, a later command can still go on, and at B none can, at no node. Only if the attempt that you name was begun here, or C cannot do it, say so (--on-b)",
		"this node is B, and a controller here ends the takeover for good if its daemon ends")
}

// node is what the facts of one node alone say.
func (l *lines) node(cmd Command, f Facts) {
	at := f.By.Node
	for _, b := range f.besideRooms() {
		b.Reason = "node " + at.String() + ": " + b.Reason
		*l = append(*l, b)
	}
	if hash, err := record.NormalAuthorityHash(f.Authority); err != nil || hash != cmd.Authority {
		l.add(BlockAuthority, "none yet: nothing hands an authority to a node that missed it", "node %s runs under authority %x (%v)", at, hash[:], err)
	}
	switch {
	case slices.Equal(f.Members, []record.UUID{cmd.Volume}):
	case len(f.Members) == 0:
		l.add(BlockDiscovery, "see to what that node cannot read", "node %s cannot say which volumes depend on one another", at)
	default:
		l.add(BlockVolumes, "none: the first version takes over one volume only", "node %s ties %d volumes together", at, len(f.Members))
	}
	if !f.Gate {
		l.add(BlockNoGate, NeedsGate, "node %s runs without the etcd gate: nothing would stop its calls while the attempt goes on", at)
	}
	if f.Asks < record.AsksLast {
		l.add(BlockOlderBuild, "a person: C can be started with the build of this node, and then the command given again. "+RestartCost, "node %s runs a build that knows the asks of a takeover up to %d, and this one needs %d: behind C1 it could not go on, with the volume closed", at, f.Asks, record.AsksLast)
	}
	hangs := slices.ContainsFunc(f.Blocks, func(b Line) bool { return b.Name == BlockDiskHangs }) // then nobody could count
	if !f.Room && !hangs {
		l.add(BlockRoom, "a person: one can go only if etcd does not name it and no attempt goes on that may still activate it", "node %s has no room for one more successor authority", at)
	}
}

// kept is the registry revision that an earlier attempt of this node was refused for.
func (c *Controller) kept(ctx context.Context, l *lines, s seen) error {
	f, err := c.cfg.Asks.Highest(ctx, []record.UUID{s.volume()})
	if err == nil && f.Revision > c.cfg.Ask.Revision {
		l.add(BlockKept, noRaise, "node %s keeps a promise of registry revision %d, and this node has %d", f.Node, f.Revision, c.cfg.Ask.Revision)
	}
	return err
}

const needsRestored = "a person, and there is no way out yet: etcd was restored from an old copy, so nothing that it gives can be trusted"

// restored finds the traces of an etcd that was set back (F12): counters that somebody has already,
// and attempts that were reserved once and are not there. Nothing in transitions/ is ever deleted.
func (c *Controller) restored(ctx context.Context, l *lines, s seen, nodes ...Facts) error {
	epoch, term := s.etcd.Next(s.volume())
	above := func(who string, e, t uint64) {
		if s.etcd.Policy != nil && (epoch <= e || term <= t) {
			l.add(BlockRestored, needsRestored, "a reservation would get epoch %d and term %d, and %s has %d and %d", epoch, term, who, e, t)
		}
	}
	reserved := map[record.UUID]int64{} // 0 is any revision
	for _, f := range nodes {
		above("a promise of node "+f.By.Node.String(), f.Epoch, f.Term)
		for _, id := range f.Answered {
			reserved[id] = 0
		}
	}
	asked, err := c.cfg.Asks.Attempts()
	for _, a := range asked {
		if a.Reserved != nil && slices.Contains(a.Found.Members, s.volume()) {
			above("attempt "+a.Attempt.String(), a.Reserved.Epoch, a.Reserved.Term)
			reserved[a.Attempt] = int64(a.Reserved.Revision)
		}
	}
	for _, id := range sortedKeys(reserved) {
		rec, readErr := c.cfg.Etcd.GetAttempt(ctx, id)
		switch want := reserved[id]; {
		case errors.Is(readErr, coord.ErrNotFound):
			l.add(BlockRestored, needsRestored, "attempt %s was reserved, and etcd does not have it", id)
		case readErr != nil:
			l.unread(readErr)
			return err
		case want != 0 && rec.Revision != want:
			l.add(BlockRestored, needsRestored, "attempt %s was reserved at revision %d, and etcd has it at %d", id, want, rec.Revision)
		}
	}
	return err
}

// live finds the attempts that have the volume. One that is not the active authority is given up only
// by name, and that of another node only if the operator says that nobody runs it there.
func (c *Controller) live(ctx context.Context, l *lines, s *seen, cmd Command, own record.UUID, there Facts) error {
	alive := map[record.UUID]bool{}
	take := func(id record.UUID, what string) {
		if id == own {
			return
		}
		if s.supersedes = append(s.supersedes, id); s.etcd.Activation != nil && s.etcd.Activation.Activation.Attempt == id {
			return // it made the active authority, so it is over
		}
		if alive[id] = true; !slices.Contains(cmd.Supersedes, id) {
			l.add(BlockAttempt, "let that attempt go on, or name it to give it up", "attempt %s has the volume %s", id, what)
		}
	}
	if r := s.etcd.Reservation; r != nil {
		take(r.Reservation.Attempt, "in etcd")
		if alive[r.Reservation.Attempt] {
			c.controllerOf(ctx, l, *s, cmd, r.Reservation.Attempt, there)
		}
	}
	owner, ok, err := c.cfg.Attempts.Owner(ctx, s.volume())
	if l.damaged(err) {
		return nil
	}
	if ok && !slices.Contains(s.supersedes, owner) {
		take(owner, "in the log of this node")
	}
	slices.SortFunc(s.supersedes, func(a, b record.UUID) int { return bytes.Compare(a[:], b[:]) })
	for _, id := range cmd.Supersedes {
		if own == (record.UUID{}) && !alive[id] {
			l.add(BlockNotLive, "make a plan, and name what it shows", "attempt %s is named, but it does not have the volume", id)
		}
	}
	return err
}

// damaged adds the one directory that a person has to move, and is false if err is of no damaged log. Of two the first is
// named, and the next command names the other one.
func (l *lines) damaged(err error) bool {
	var damage *transition.DamagedLog
	if !errors.As(err, &damage) {
		return false
	}
	if !slices.ContainsFunc(*l, func(x Line) bool { return x.Name == BlockAttemptLog }) {
		l.add(BlockAttemptLog, NeedsMoved(damage.Dir), "%v", err)
	}
	return true
}

// NeedsMoved is what helps against a damaged log of attempts at this node.
func NeedsMoved(dir string) string {
	return "a person: with no command at work, move the directory " + dir + ", and no other, out of the control root and keep it; then give the command again, naming the attempt that etcd has. " + RestartCost
}

// NeedsAsksMoved is what helps against a damaged log of the asks at a node that says it in its facts.
func NeedsAsksMoved(dir string) string {
	return "a person: with no command at work at that node, move the directory " + dir + ", and no other, out of its control root and keep it. Then give a takeover-end there, also for no attempt: it opens the log again. " + RestartCost
}

// controllerOf is about the node whose attempt has the volume. This one runs no other command now.
func (c *Controller) controllerOf(ctx context.Context, l *lines, s seen, cmd Command, id record.UUID, there Facts) {
	rec, err := c.cfg.Etcd.GetAttempt(ctx, id)
	if err != nil {
		if errors.Is(err, coord.ErrNotFound) {
			l.add(BlockRestored, "a person, and there is no way out yet: etcd lost a record", "attempt %s has the volume, and etcd does not have it", id)
			return
		}
		l.unread(err)
		return
	}
	switch owner := record.Launch(rec.Attempt.Controller); {
	case owner.Node == c.self().Node:
	case owner == there.By:
		l.add(BlockControllerUp, controllerUp(s, owner), "attempt %s is of node %s, and exactly that launch answers", id, owner.Node)
	case !slices.Contains(cmd.NodesGone, owner.Node):
		l.add(BlockOtherNode, "find out that no controller runs there, and say so with the command", "attempt %s is of node %s, launch %s", id, owner.Node, owner.Incarnation)
	}
}

// controllerUp is what a person can do while the launch lives that has the attempt.
func controllerUp(s seen, owner record.Launch) string {
	if owner == s.authority.OwnerPartner {
		return "give the command on that node, naming the attempt; that is the only way. It is B. " + RestartCost
	}
	return "give the command on that node, naming the attempt. " + RestartCost
}

func sortedKeys(m map[record.UUID]int64) []record.UUID {
	var out []record.UUID
	for id := range m {
		out = append(out, id)
	}
	slices.SortFunc(out, func(a, b record.UUID) int { return bytes.Compare(a[:], b[:]) })
	return out
}

// found is what D1 leaves for D5, in the log of the asks.
func (c *Controller) found(cmd Command, s seen) participant.AskFound {
	return participant.AskFound{Controller: c.self(), Revision: c.cfg.Ask.Revision, Trigger: cmd.trigger(s.authority), Members: []record.UUID{s.volume()},
		Predecessors: []record.Hash{cmd.Authority}, Pair: s.pair, Activations: []uint64{uint64(s.etcd.Activation.Revision)}}
}
