package normalnode

// What this node says for D1 and D5 of a takeover (task ad5, T9, slice 9c;
// docs/spec/Takeover/18-building-the-controller.md, "9c. What a node says"): the facts of a plan, without etcd
// and without what only the operator or another node knows. It reads and changes nothing. The
// controller of this node asks for it, and that of the other one by a takeover session.

import (
	"cmp"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// TakeoverRoute is how a controller at this node asks another one: takeover.Question has the rest.
type TakeoverRoute struct {
	Dial  func(context.Context, record.UUID) (participant.Ends, participant.Carrier, error)
	NewID func() (record.UUID, error)
}

// TakeoverFacts is takeover.Config.Facts at this node. It answers for itself and asks every other node.
func (n *Node) TakeoverFacts(r TakeoverRoute) func(context.Context, record.UUID) (takeover.Facts, error) {
	return func(ctx context.Context, node record.UUID) (takeover.Facts, error) {
		switch {
		case n.takeover == nil:
			return takeover.Facts{}, ErrNoTakeover
		case node == n.lifetime.Identity().Node:
			return n.ownFacts(ctx, record.Launch{})
		}
		a, hash, ok := n.takeoverAuthority()
		if !ok {
			return takeover.Facts{}, errors.New("normalnode: this node knows no authority to ask about")
		}
		id, err := r.NewID()
		if err != nil {
			return takeover.Facts{}, err
		}
		return takeover.Question{ID: id, Node: node, Authority: hash, Closure: a.Closure, Dial: r.Dial}.Facts(ctx)
	}
}

// TakeoverEmergency is takeover.Config.Emergency at this node: nil in normal mode, an
// ErrEmergencyUnknown if the look failed, an ErrEmergencyChanged if one may have come and gone since the start, and any
// other error for an emergency that is there.
func (n *Node) TakeoverEmergency(context.Context) error { return n.emergencyOf(n.barred()) }

// emergencyOf puts an error of barred into its class.
func (n *Node) emergencyOf(err error) error {
	changed := n.takeover != nil && n.takeover.emergencyChanged != nil && n.takeover.emergencyChanged(err)
	switch {
	case err == nil || n.isEmergency(err):
		return err
	case changed:
		return fmt.Errorf("%w: %w", takeover.ErrEmergencyChanged, err)
	}
	return fmt.Errorf("%w: %w", takeover.ErrEmergencyUnknown, err)
}

func (n *Node) isEmergency(err error) bool {
	return errors.Is(err, ErrEmergencyActive) || n.takeover != nil && n.takeover.isEmergency != nil && n.takeover.isEmergency(err)
}

// takeoverAuthority is the authority that is installed, or else the one of this node's file.
func (n *Node) takeoverAuthority() (record.NormalAuthority, record.Hash, bool) {
	if a, hash, _, ok := n.repl.installedAt(); ok {
		return a, hash, true
	}
	return n.triedAuthority()
}

// tellFacts answers the question of another node. The transport knows it for a node of the registry; one that
// the authority here does not admit learns nothing but that.
func (n *Node) tellFacts(ctx context.Context, asker record.Launch) record.TakeoverFacts {
	id := n.lifetime.Identity()
	by, none := record.Launch{Node: id.Node, Incarnation: id.Incarnation}, record.UUID{}
	if a, _, ok := n.takeoverAuthority(); ok && !slices.Contains(a.Admitted, asker.Node) {
		return record.TakeoverFacts{State: record.FactsRefused, By: by}
	}
	f, err := n.ownFacts(ctx, asker)
	switch {
	case errors.Is(err, ErrPlanHangs):
		return record.TakeoverFacts{State: record.FactsBusy, By: by}
	case err != nil:
		return takeover.NotSaid(none, by, err)
	}
	return f.Message(none) // the session puts the ID of the question in
}

// ownFacts is one look at this node. It ends with ctx, also beside a disk that hangs. An error says nothing of
// the node; ErrPlanHangs is another look that still runs. asker is who wants to know it: the sequencer itself leads only an attempt in which it
// stays, and then its disk says what a partner would have had in memory.
func (n *Node) ownFacts(ctx context.Context, asker record.Launch) (takeover.Facts, error) {
	f := n.planNode(admin.TakeoverPlanRequest{}, PlanOptions{FrontEnd: n.takeover.frontEnd, Whole: true})
	out := takeover.Facts{By: f.self, Registry: f.registry, Asks: record.AsksLast}
	if g := n.EtcdGate(); g != nil {
		out.Gate, out.Etcd = true, g.saw.Load()
	}
	var l planLines
	if f.known {
		out.Authority, out.Spare = f.authority, n.spare(f.authority)
		if f.disk = n.factsDisk(ctx, f.authority, f.hash); f.disk.busy {
			return takeover.Facts{}, busyLook(f.disk.hangs)
		}
		if err := context.Cause(ctx); err != nil {
			return takeover.Facts{}, err
		}
		f.disk.runs.lost = f.disk.runs.lost && asker != f.authority.Sequencer
		out.Activated = f.disk.activated
		out.Room = f.disk.hangs == nil && f.disk.room == nil
		if f.disk.hangs == nil && f.disk.all() {
			out.Members = transition.Discover(f.disk.discovery(f.authority)).Members
		}
		out.Launches, out.Work, out.Space = n.factsLaunches(f), f.disk.works(), f.disk.told()
		out.Starts, out.Ends = f.disk.runs.starts, f.disk.ends()
		out.Epoch, out.Term = n.factsFloor(&l, f.authority)
		f.factsOfDisk(&l)
	}
	// After the gates of planNode and the floors: an attempt that stopped or closed them meanwhile is in the list and
	// no block.
	shut := n.factsShut(f)
	out.Answered = n.factsAnswered(&l, f.hash)
	n.factsOfNode(&l, f, shut.unless(out.Answered))
	for _, b := range l {
		out.Blocks = append(out.Blocks, takeover.Line{Name: b.Name, Reason: b.Reason, Needs: b.Needs})
	}
	return out, nil
}

// busyLook is err, and that another look runs, unless it is the end of the daemon that lets none begin.
func busyLook(err error) error {
	if errors.Is(err, ErrPlanHangs) {
		return fmt.Errorf("%w: %w", takeover.ErrLookRuns, err)
	}
	return err
}

// factsDisk is planDisk and what only a takeover asks, in the time that ctx has left: the answer has to leave
// before its end.
func (n *Node) factsDisk(ctx context.Context, a record.NormalAuthority, hash record.Hash) planDisk {
	ctx, stop, grace := n.lookTime(ctx)
	defer stop()
	return n.diskInTime(ctx, stop, grace, hash, func() planDisk {
		kept, keptErr := n.keptActivation()
		d := n.planDiskWithRoom(ctx, a, hash)
		d.activated, d.activatedErr = kept, keptErr
		d.launches, d.launchesErr = n.takeover.begun(ctx, a.Volumes[0].Volume, hash)
		if x := n.takeover.fence; x != nil {
			d.joinsOf, d.joinsClosed = n.joinsEndOf(a, hash)
			d.joined, _ = x.joins.Joins(ctx, hash) // C3 reads them itself, and has the error
		}
		return d
	})
}

// lookTime is what a look has of the time that ctx has left, and what it gets behind that.
func (n *Node) lookTime(ctx context.Context) (_ context.Context, stop context.CancelFunc, grace time.Duration) {
	left := planReads + planGrace
	if end, ok := ctx.Deadline(); ok {
		left = time.Until(end)
	}
	grace = min(cmp.Or(n.takeover.looks.grace, planGrace), left/4)
	ctx, stop = context.WithTimeout(ctx, left-grace-left/20)
	return ctx, stop, grace
}

const needsKept = "a person: compare what the other node keeps, the attempt logs and etcd. Never remove that file to go on: it is what tells an old copy of etcd from the present one"

// keptActivation is what this node keeps, nil for none.
func (n *Node) keptActivation() (*record.SeenActivation, error) {
	if n.takeover.successors == nil {
		return nil, nil // and there is no room either, which is a block
	}
	x, ok, err := n.takeover.successors.KeptActivation()
	if err != nil || !ok {
		return nil, err
	}
	return &x, nil
}

// floorShut is what the promise store alone says against the authority: nil, or why it is closed for good.
type floorShut struct {
	err error
	// by are the attempts whose promises about this very authority closed it. Empty with err: something else did.
	by []record.UUID
}

// factsShut asks the store now. What holds a node is of its last try to install, and a promise can be younger.
func (n *Node) factsShut(f planFacts) (s floorShut) {
	if !f.known {
		return s
	}
	if s.err = n.promises.Shut(f.authority); !errors.Is(s.err, promise.ErrClosed) {
		return s
	}
	for _, v := range f.authority.Volumes {
		lineage, _ := n.floorOf(f.authority, v)
		floor, err := n.promises.Floor(lineage)
		p, c := floor.Promise, floor.Counter
		switch {
		case err != nil:
			return floorShut{err: s.err}
		case p == nil && c == nil:
		case c != nil && c.Epoch > v.Epoch: // a grant above it: a successor was activated, or somebody else has the volume
			return floorShut{err: s.err}
		case p == nil || p.Epoch <= v.Epoch:
		case p.PredecessorAuthority != f.hash:
			return floorShut{err: s.err}
		default:
			s.by = append(s.by, p.Transition)
		}
	}
	return s
}

// unless is why the authority is closed, nil if only promises of attempts in answered did it: those stopped the node, as
// by any step, and a later attempt goes on from there. Every other closed floor stays a block.
func (s floorShut) unless(answered []record.UUID) floorShut {
	if len(s.by) > 0 && !slices.ContainsFunc(s.by, func(id record.UUID) bool { return !slices.Contains(answered, id) }) {
		return floorShut{by: s.by}
	}
	return floorShut{err: s.err}
}

// factsOfNode are the blocks of nodeBlocks, but that a takeover stopped the node is none: its attempts are in
// the list of the answered ones, and a later one goes on from there. shut is what unless left. A floor
// that is not complete yet is a wait, and factsFloor has it.
func (n *Node) factsOfNode(l *planLines, f planFacts, shut floorShut) {
	shutOut := n.takeover.fence.shutOut(f.hash)
	passes := func(reason string) bool {
		return byAttempt(reason) || reason == HeldClosed && len(shut.by) > 0 || reason == HeldJoin && shutOut != nil
	}
	if f.held != nil && shutOut != nil {
		l.add(takeover.BlockJoinsClosed, takeover.NeedsJoin, "this launch gets no right under the authority any more: %v", shutOut)
	}
	role := roleOf(f.authority, f.self.Node)
	if h, met := f.held, false; heldOnly(h, passes, &met) {
		if met { // the next try says all that holds the node
			l.add(BlockDiscovery, heldNeeds(HeldAsked, ""), "the last try to install met a step of a takeover or another install: %s", h.Error)
		}
		if f.held, f.installed = nil, true; shut.err != nil {
			reason := heldReason(shut.err)
			f.held = &admin.NotInstalled{Reason: reason, Error: cutText(shut.err.Error()), Needs: needsOf(reason, h.Floor, role, shut.err)}
		}
	} else if h != nil {
		f.held = heldMost(h, passes)
	}
	if s := f.stopped; s != nil && passes(s.Reason) {
		if f.stopped = nil; shut.err != nil {
			reason := heldReason(shut.err)
			f.stopped = &admin.HeldAlso{Reason: reason, Error: cutText(shut.err.Error()), Needs: needsOf(reason, "", role, shut.err)}
		}
	}
	switch err := n.emergencyOf(f.barred); {
	case errors.Is(err, takeover.ErrEmergencyUnknown):
		f.barred = nil
		l.add(takeover.BlockEmergencyUnknown, "see to the emergency registry of this node", "%v", err)
	case errors.Is(err, takeover.ErrEmergencyChanged):
		f.barred = nil
		l.add(takeover.BlockEmergencyChanged, takeover.NeedsChangedEmergency, "%v", err)
	}
	if err := n.takeover.answers.TakesAttempt(f.hash); errors.Is(err, participant.ErrFull) {
		l.add(BlockStopped, "a person: nothing makes room in the answer store of this node yet", "this launch can keep no further answer: %v", err)
	} else if err != nil {
		l.add(BlockStopped, needsOf(HeldStoreFailed, "", role, err), "this launch answers no step any more: %v", err)
	}
	f.nodeBlocks(l)
}

// heldOnly: nothing holds the node but what passes, a floor that is not complete, which has its own line, or the door, which a step
// or another install had at the last try (met).
func heldOnly(h *admin.NotInstalled, passes func(reason string) bool, met *bool) bool {
	if h == nil || h.Reason == HeldStartupFloor {
		return false
	}
	for _, reason := range append([]string{h.Reason}, alsoReasons(h)...) {
		switch {
		case reason == HeldAsked || reason == HeldInstalling:
			*met = true
		case !passes(reason) && reason != HeldStartupFloor:
			return false
		}
	}
	return true
}

// heldMost is h with the first reason that does not pass in front, as a block tells one reason only. A step of a takeover that is over
// has "only a successor helps", and what stands beside it can be a wait of moments.
func heldMost(h *admin.NotInstalled, passes func(reason string) bool) *admin.NotInstalled {
	counts := func(reason string) bool {
		return !passes(reason) && reason != HeldStartupFloor && reason != HeldAsked && reason != HeldInstalling
	}
	if counts(h.Reason) {
		return h
	}
	for _, a := range h.Also {
		if counts(a.Reason) {
			most := *h // Also stays whole: a loss record in it is a block of its own
			most.Reason, most.Error, most.Needs = a.Reason, a.Error, a.Needs
			return &most
		}
	}
	return h
}

func alsoReasons(h *admin.NotInstalled) (out []string) {
	for _, a := range h.Also {
		out = append(out, a.Reason)
	}
	return out
}

func byAttempt(reason string) bool { return reason == HeldGates || reason == HeldUnanswered }

// factsOfDisk are the blocks of diskBlocks. Of a disk that hangs only that is said: it can pass, and what a
// plan concludes from an unknown checkpoint would end an attempt.
func (f planFacts) factsOfDisk(l *planLines) {
	if err := f.disk.hangs; err != nil {
		l.add(BlockDiskHangs, "see to the disk of this node", "nothing on the disk of this node is known: %v", err)
		return
	}
	f.diskBlocks(l)
	if err := f.disk.activatedErr; err != nil {
		l.add(takeover.BlockKeptUnread, needsKept, "the activation that this node keeps cannot be used, and it can say that there is a successor: %v", err)
	}
	damage, asks := new(transition.DamagedLog), new(participant.Damaged)
	switch err := f.disk.launchesErr; {
	case errors.As(err, &damage): // the reason begins with what a person has to move, as it is cut for a message
		l.add(takeover.BlockAttemptLog, takeover.NeedsMoved(damage.Dir), "%s: %v", damage.Dir, damage.Unwrap())
	case errors.As(err, &asks):
		l.add(takeover.BlockAskLog, takeover.NeedsAsksMoved(asks.Path), "%s: %v", asks.Path, asks.Unwrap())
	case errors.Is(err, transition.ErrNoPair):
		l.add(BlockDiscovery, takeover.NeedsNoPair, "%v", err)
	case err != nil:
		l.add(BlockDiscovery, "see to the disk of this node", "the attempts that began at this node cannot be read: %v", err)
	}
}

// factsLaunches are the launches of the admitted nodes that this one knows under the authority: those of the attempts that began
// here, those that answered a step about it here, and those that have a session now. What it has forgotten nobody
// hears of, so the controller takes no list for the whole.
func (n *Node) factsLaunches(f planFacts) []record.Launch {
	out := slices.Clone(f.disk.launches)
	for _, t := range n.takeover.answers.Traces() {
		if t.Names(f.hash) {
			out = append(out, t.Launches...)
		}
	}
	for node, l := range f.peers {
		if slices.Contains(f.authority.Admitted, node) && n.takeover.fence.mayTell(l, f.disk) {
			out = append(out, l)
		}
	}
	return takeover.Distinct(out)
}

// factsFloor is the highest promise or grant that this node keeps for the volumes of a. One that is not
// complete can be lower than what etcd gave out.
func (n *Node) factsFloor(l *planLines, a record.NormalAuthority) (epoch, term uint64) {
	for _, v := range a.Volumes {
		lineage, state := n.floorOf(a, v)
		f, err := n.promises.Floor(lineage)
		if e, t := f.Effective(); e > epoch || e == epoch && t > term {
			epoch, term = e, t
		}
		switch {
		case err != nil:
			l.add(BlockStopped, "a person: see to the promise store of this node", "its promises cannot be used: %v", err)
		case state == FloorRefused: // and by what
			l.add(BlockStopped, "a person: see to the promise store of this node", "its promises cannot be used: %v", n.promises.Shut(a))
		case state != FloorComplete:
			l.add(BlockDiscovery, heldNeeds(HeldStartupFloor, state), "the promise floor of volume %s is not complete: %s", v.Volume, state)
		}
	}
	return epoch, term
}

// factsAnswered is every attempt that this node answered, and each for which this launch stopped its gates and
// kept no answer: that one had shown its right as well, and what it stopped is no block. An answer that cannot
// be read can be of an attempt that etcd has lost. Those that a disk-fill noted count too: this node may have
// answered them on the disk that is gone, and the promise that it took over for one of them closed the authority.
func (n *Node) factsAnswered(l *planLines, authority record.Hash) []record.UUID {
	var out []record.UUID
	unread, first := 0, participant.Trace{}
	for _, t := range n.takeover.answers.Traces() {
		if out = append(out, t.Attempt); t.Unread == nil {
			continue
		}
		if unread++; unread == 1 {
			first = t
		}
	}
	if unread > 0 {
		l.add(takeover.BlockAnswerUnread, needsOf(HeldAnswer, "", "", first.Unread), "%d stored answers cannot be read, the first of attempt %s: %v", unread, first.Attempt, first.Unread)
	}
	if err := n.takeover.filledErr; err != nil {
		l.add(takeover.BlockAnswerUnread, "see to the disk of this node", "the takeovers that a disk-fill noted here cannot be read: %v", err)
	}
	for _, id := range n.takeover.filled[hex.EncodeToString(authority[:])] {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}
