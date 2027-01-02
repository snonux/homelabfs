package normalnode

// The join records at a node, and what else C3 of a takeover needs of each node to ask a fence broker (exclusion.Config; task
// ad5, T10 and T12; docs/spec/Takeover/11-broker-process.md, "The join record at the nodes").

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/vfs"
)

// FenceOptions are in TakeoverOptions. Allowlist are the exact bytes of codec.EncodeAllowlist, and Guest is the launch of
// the guest that this daemon runs in, as the host handed it in at this very boot (exclusion.ReadGuest).
type FenceOptions struct {
	Allowlist []byte
	Guest     codec.Target
	// Dir has the requests to the broker and the approvals. Empty: nobody asks how much is free there.
	Dir string
}

// ErrNoJoin refuses an install: this launch has no right under an authority before its join record is at this node and at
// another one of the authority.
var ErrNoJoin = errors.New("normalnode: the join record of this launch is not known to be at another node of the authority")

const joinsClosedCode = "JOINS_CLOSED"

// ErrJoinsClosed refuses the join record of a new launch of the lost node: this node has promised, for good, that the authority ends.
var ErrJoinsClosed = errors.New(joinsClosedCode + ": a takeover ends this authority, and the lost node can only come back under the successor")

// ErrFenceHangs: an ask about a join record or a floor is at a disk that does not return.
var ErrFenceHangs = errors.New("normalnode: an ask about a join record or a floor does not return")

// fenceSide is what a node with FenceOptions has.
type fenceSide struct {
	cluster record.UUID
	self    record.Launch
	guest   codec.Target
	allow   codec.Allowlist
	joins   *participant.JoinStore
	floors  *participant.FloorStore
	route   TakeoverRoute                                // to bring a record; a test sets another one
	closed  func(record.Hash, record.UUID) error         // Node.closedToJoins
	starts  func(context.Context) ([]record.UUID, error) // of this node, from its control root
	askTime time.Duration
	pause   time.Duration // between two tries to bring a record

	place chan struct{} // the one ask of another node that is at the stores
	ends  sync.Mutex    // guards ended
	ended bool          // end has the place for good
	life  context.Context
	stop  context.CancelFunc
	work  sync.WaitGroup // the records that are being brought

	mu        sync.Mutex
	over      bool // nothing is brought any more
	confirmed map[record.Hash]bool
	next      map[record.Hash]joinTry
	shut      map[record.Hash]error  // see shutOut
	first     map[record.Hash]bool   // see isFirst
	told      map[record.Launch]bool // launches without a record here that a controller was told of while they could still join
}

// joinTry is a try that failed.
type joinTry struct {
	at  time.Time // of the next one
	err error
}

// startFence opens the two stores. One that cannot be read refuses the start, as the answer store does.
func (n *Node) startFence(ctx context.Context, root *vfs.OS, of record.UUID, o *TakeoverOptions, pause time.Duration) (*fenceSide, error) {
	if o.Fence == nil {
		return nil, nil
	}
	allow, err := codec.DecodeAllowlist(o.Fence.Allowlist)
	if err != nil {
		return nil, fmt.Errorf("allowlist of the fence broker: %w", err)
	}
	id, g := n.lifetime.Identity(), o.Fence.Guest
	f := &fenceSide{cluster: of, self: record.Launch{Node: id.Node, Incarnation: id.Incarnation}, guest: g, allow: allow, askTime: n.askTime, pause: pause,
		route: TakeoverRoute{Dial: n.dialNode, NewID: randomAsk}, closed: n.closedToJoins, starts: func(ctx context.Context) ([]record.UUID, error) { return cluster.Launches(ctx, root) }, place: make(chan struct{}, 1), confirmed: map[record.Hash]bool{}, next: map[record.Hash]joinTry{}, shut: map[record.Hash]error{}, first: map[record.Hash]bool{}, told: map[record.Launch]bool{}}
	switch {
	case o.FrontEnd:
		return nil, errors.New("normalnode: a join record cannot say which views a mounted front end has: no fence broker beside one")
	case !g.Launch.Incarnation.Valid() || !g.Launch.Launch.Valid() || g.Launch.Node != id.Node || !f.enrolled(g):
		return nil, errors.New("normalnode: the launch of the guest is of no guest that the allowlist has for this node in this cluster")
	}
	if f.joins, err = participant.OpenJoinStore(ctx, root, of); err != nil {
		return nil, fmt.Errorf("join records: %w", err)
	}
	n.services = append(n.services, f.joins)
	if f.floors, err = participant.OpenFloorStore(ctx, root, of, ed25519.PublicKey(allow.AttestationKey[:])); err != nil {
		return nil, fmt.Errorf("floors of the guests: %w", err)
	}
	f.life, f.stop = context.WithCancel(context.WithoutCancel(ctx))
	n.services = append(n.services, f.floors, f)
	return f, nil
}

func (f *fenceSide) enrolled(t codec.Target) bool {
	return slices.ContainsFunc(f.allow.Targets, func(x codec.EnrolledTarget) bool {
		return x.VM == t.VM && x.Node == t.Launch.Node && x.Cluster == f.cluster
	})
}

// end lets no other node at the stores any more, and waits for the one that is there until then.
func (f *fenceSide) end(then time.Time) error {
	if f == nil {
		return nil
	}
	f.stop()
	f.ends.Lock()
	defer f.ends.Unlock()
	if f.ended {
		return nil
	}
	t := time.NewTimer(time.Until(then))
	defer t.Stop()
	select {
	case f.place <- struct{}{}:
		f.ended = true
		return nil
	case <-t.C:
		return ErrFenceHangs
	}
}

// Close waits for the records that are being brought, which end with it.
func (f *fenceSide) Close() error {
	f.stop()
	f.mu.Lock()
	f.over = true
	f.mu.Unlock()
	f.work.Wait()
	return nil
}

// mayHaveRights is nil once the record of this launch under an authority is where every controller finds it. Every install asks.
func (f *fenceSide) mayHaveRights(authority record.Hash) error {
	if f == nil {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.confirmed[authority] {
		return ErrNoJoin
	}
	return nil
}

// shutOut is why this launch gets no right under authority any more, nil if it has one or can still get one: another node said in one of the tries
// that it is closed to joins. That comes as text. It stays said until the record is there, as the next try can fail for another reason.
func (f *fenceSide) shutOut(authority record.Hash) error {
	if f == nil {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.shut[authority]
}

// launchesOf are self and each other launch of its node with a join record under authority.
func (f *fenceSide) launchesOf(ctx context.Context, authority record.Hash, self record.Launch) ([]record.Launch, error) {
	out := []record.Launch{self}
	if f == nil {
		return out, nil
	}
	all, err := f.joins.Joins(ctx, authority)
	if err != nil {
		return nil, err
	}
	for _, j := range all {
		if l := j.Daemon; l.Node == self.Node && !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	return out, nil
}

// endedHere are the join records under authority of the launches of this node that ended before this one, in the launch of the guest that it runs in
// itself. This one has the lock of the control root, which a launch has until its process ends or all that it had is drained (Node.Close), and
// each start is in that root before it does anything else. So one that is there and is not this one is over. A record of a launch that is not
// there says that somebody ran the node on another control root: that one can still live.
func (f *fenceSide) endedHere(ctx context.Context, authority record.Hash) (out []participant.Join, err error) {
	all, err := f.joins.Joins(ctx, authority)
	if err != nil {
		return nil, err
	}
	starts, err := f.starts(ctx)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(starts, f.self.Incarnation) {
		return nil, fmt.Errorf("the control directory does not have the start of this launch %v", f.self.Incarnation)
	}
	for _, j := range all {
		if j.Daemon != f.self && j.Daemon.Node == f.self.Node && j.Guest == f.guest && slices.Contains(starts, j.Daemon.Incarnation) {
			out = append(out, j)
		}
	}
	return out, nil
}

// join writes the join record of this launch under a, here first, and brings it to the other nodes with a copy. It returns nil once two of
// these three have it, this node counted. A controller is at B or C and reads both of them: a launch of A is at the one that has it, and a launch of
// B or C at its own node too. To wait for both others would let one node that is away keep every other one out.
func (n *Node) join(ctx context.Context, a record.NormalAuthority, by record.Hash) error {
	f := n.takeover.fence
	if f == nil || f.mayHaveRights(by) == nil {
		return nil
	}
	f.mu.Lock()
	last, tried := f.next[by]
	f.mu.Unlock()
	if tried && time.Now().Before(last.at) {
		return last.err
	}
	err := f.brings(ctx, a, by)
	f.mu.Lock()
	defer f.mu.Unlock()
	if err == nil {
		f.confirmed[by] = true
		delete(f.next, by)
		delete(f.shut, by)
		return nil
	}
	err = fmt.Errorf("%w: %w", ErrNoJoin, err)
	if strings.Contains(err.Error(), joinsClosedCode) {
		f.shut[by] = err
	}
	if ctx.Err() == nil {
		f.next[by] = joinTry{time.Now().Add(f.pause), err}
	}
	return err
}

func (f *fenceSide) brings(ctx context.Context, a record.NormalAuthority, by record.Hash) error {
	if !slices.Contains(a.Admitted, f.self.Node) {
		return errors.New("the authority does not admit this node")
	}
	if err := takeover.KnowsCopies(a); err != nil {
		return err
	}
	j := f.record(by)
	if err := f.joins.Keep(ctx, j, nil); err != nil { // no right comes of it alone
		return err
	}
	raw, err := participant.EncodeJoin(f.cluster, j)
	if err != nil {
		return err
	}
	copies := a.Volumes[0].Replicas
	others := slices.DeleteFunc(slices.Clone(copies), func(node record.UUID) bool { return node == f.self.Node })
	left := 1
	if len(others) == len(copies) { // this node keeps no copy, and no controller asks it: two others are in every pair that a takeover leaves
		left = 2
	}
	said := make(chan error, len(others))
	if !f.goes(others, func(ctx context.Context, node record.UUID) {
		_, err := f.asks(ctx, f.route, node, by, a.Closure, record.FenceAsk{What: record.FenceJoin, Bytes: raw})
		if err != nil {
			err = fmt.Errorf("node %v: %w", node, err)
		}
		said <- err
	}) {
		return errors.New("this node ends")
	}
	var all error
	for range others {
		select {
		case err := <-said:
			if err != nil {
				all = errors.Join(all, err)
			} else if left--; left == 0 {
				return nil
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return all
}

// record is the join record of this launch. The launch is its own serving generation: it is fixed before any right, no other launch has it, and it
// ends with this one.
func (f *fenceSide) record(by record.Hash) participant.Join {
	return participant.Join{Authority: by, Daemon: f.self, Guest: f.guest, Generation: f.self.Incarnation}
}

// goes runs one for each node by itself: the slower one is not waited for, and goes on.
func (f *fenceSide) goes(nodes []record.UUID, one func(context.Context, record.UUID)) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.over {
		return false
	}
	for _, node := range nodes {
		f.work.Go(func() {
			ctx, end := context.WithTimeout(f.life, f.askTime)
			defer end()
			one(ctx, node)
		})
	}
	return true
}

func (f *fenceSide) asks(ctx context.Context, r TakeoverRoute, node record.UUID, authority record.Hash, closure record.UUID, ask record.FenceAsk) ([]byte, error) {
	id, err := r.NewID()
	if err != nil {
		return nil, err
	}
	return takeover.Question{ID: id, Node: node, Authority: authority, Closure: closure, Dial: r.Dial}.Fence(ctx, ask)
}

// dialNode opens a takeover session for this node itself, at the port that it listens on. A join comes before anything else has a route.
func (n *Node) dialNode(ctx context.Context, peer record.UUID) (participant.Ends, participant.Carrier, error) {
	if n.endpoint == nil {
		return participant.Ends{}, nil, errors.New("this node does not listen yet")
	}
	own, err := n.endpoint.Address()
	if err != nil {
		return participant.Ends{}, nil, err
	}
	to, ok := n.registry.Node(peer)
	if !ok || len(to.Addresses) == 0 {
		return participant.Ends{}, nil, fmt.Errorf("node %v has no address in the registry", peer)
	}
	c, err := n.endpoint.DialTakeover(ctx, peer, netip.AddrPortFrom(to.Addresses[0], own.Port()))
	if err != nil {
		return participant.Ends{}, nil, err
	}
	return n.takeoverEnds(c), c, nil
}

func randomAsk() (id record.UUID, err error) {
	_, err = rand.Read(id[:])
	id[6], id[8] = id[6]&0x0f|0x40, id[8]&0x3f|0x80
	return id, err
}

// tellFence answers another node. Who is no node of the authority that is known here learns nothing but that. One ask at a time
// is at the stores: beside a disk that hangs every other one ends in its time.
func (n *Node) tellFence(ctx context.Context, h record.ControlHeader, ask record.FenceAsk) record.FenceSaid {
	f := n.takeover.fence
	if a, _, ok := n.takeoverAuthority(); ok && !slices.Contains(a.Admitted, h.Sender.Node) {
		return record.FenceSaid{State: record.FenceRefused}
	}
	if f == nil {
		return record.FenceSaid{State: record.FenceNotSaid, Detail: participant.NoFence}
	}
	late := record.FenceSaid{State: record.FenceNotSaid, Detail: "the disk of this node did not answer in time, or this node ends"}
	select {
	case f.place <- struct{}{}:
	case <-f.life.Done():
		return late
	case <-ctx.Done():
		return late
	}
	out := make(chan record.FenceSaid, 1)
	go func() {
		defer func() { <-f.place }()
		out <- f.says(ctx, h, ask)
	}()
	select {
	case said := <-out:
		return said
	case <-ctx.Done():
		return late
	}
}

func (f *fenceSide) says(ctx context.Context, h record.ControlHeader, ask record.FenceAsk) record.FenceSaid {
	var raw []byte
	var err error
	switch ask.What {
	case record.FenceJoin:
		err = f.keepJoin(ctx, h, ask.Bytes)
	case record.FenceJoins:
		var all []participant.Join
		if all, err = f.joins.Joins(ctx, h.Authority); err == nil {
			raw, err = participant.EncodeJoins(f.cluster, all)
		}
	case record.FenceEnded:
		var all []participant.Join
		if all, err = f.endedHere(ctx, h.Authority); err == nil {
			raw, err = participant.EncodeJoins(f.cluster, all)
		}
	case record.FenceFloor:
		raw, err = f.floors.Floor(ctx, *ask.VM)
	case record.FenceKeepFloor:
		err = f.floors.Keep(ctx, *ask.VM, ask.Bytes)
	}
	if err == nil {
		return record.FenceSaid{State: record.FenceTold, Bytes: raw}
	}
	out := record.FenceSaid{State: record.FenceNotSaid, Detail: plainText(err.Error(), record.MaxReportText)}
	switch {
	case errors.Is(err, participant.ErrNoFloor):
		out.State = record.FenceNever
	case errors.Is(err, participant.ErrFloorLost):
		out.State = record.FenceLost
	case errors.Is(err, participant.ErrFloorConflict), errors.Is(err, participant.ErrJoinConflict):
		out.State = record.FenceConflict
	}
	return out
}

// closedToJoins is why no new launch of node may join under authority any more, nil if it may. C1 is behind the promises of both nodes that
// stay, so whatever is read of their records behind it has every launch of the lost one that can ever have a right, and of one that keeps no copy,
// which is excluded as well. The two that stay are let in still: a later attempt needs the record of a C that was started again, and a new launch of either ends the attempt anyway.
func (n *Node) closedToJoins(authority record.Hash, node record.UUID) error {
	kept, err := n.keptActivation()
	if err != nil {
		return fmt.Errorf("whether a successor is active is not known here: %w", err)
	}
	if kept != nil && slices.Contains(kept.Lineage, authority) {
		return ErrJoinsClosed
	}
	a, hash, ok := n.takeoverAuthority()
	if !ok {
		return nil // without an authority there is no promise
	}
	for _, v := range a.Volumes {
		lineage, _ := n.floorOf(a, v)
		f, err := n.promises.Floor(lineage)
		if err != nil {
			return err
		}
		if f.Promise == nil || f.Promise.PredecessorAuthority != authority {
			continue
		}
		lost, err := n.lostIn(a, authority, f.Promise.Transition)
		if err != nil {
			return err
		}
		if hash != authority || node == lost || slices.Contains(survey.NoCopy(a), node) {
			return ErrJoinsClosed
		}
	}
	return nil
}

// lostIn is the node that attempt ends the authority a without: B or the third node if A stays (takeover.Command.OwnerStays), else A. So a
// node that promised such an attempt lets the lost one in again once it promised a later one, a cold start behind the loss of A too.
func (n *Node) lostIn(a record.NormalAuthority, authority record.Hash, attempt record.UUID) (record.UUID, error) {
	self := n.lifetime.Identity().Node
	var by transition.Trigger
	if t := n.takeover; t != nil && t.answers != nil {
		var err error
		if by, err = t.answers.Staying(attempt, self, authority); err != nil {
			return record.UUID{}, fmt.Errorf("which node attempt %s gives up is not known here: %w", attempt, err)
		}
	}
	switch third, ok := takeover.Third(a); {
	case by == transition.TriggerThird && !ok:
		return record.UUID{}, fmt.Errorf("attempt %s gives up the third node, and the authority has %d nodes", attempt, len(a.Admitted))
	case by == transition.TriggerThird:
		return third, nil
	case by.Stays(), self == a.Sequencer.Node: // that one promises only an attempt that it leads itself
		return a.OwnerPartner.Node, nil
	}
	return a.Sequencer.Node, nil
}

// joinsEndOf is the node whose new launches may not join under a any more, and why; no reason if there is none yet.
func (n *Node) joinsEndOf(a record.NormalAuthority, authority record.Hash) (record.UUID, error) {
	beside := []record.UUID{a.OwnerPartner.Node}
	if third, ok := takeover.Third(a); ok {
		beside = append(beside, third)
	}
	for _, node := range beside {
		if err := n.closedToJoins(authority, node); errors.Is(err, ErrJoinsClosed) && n.closedToJoins(authority, a.Sequencer.Node) == nil {
			return node, err
		}
	}
	return a.Sequencer.Node, n.closedToJoins(authority, a.Sequencer.Node)
}

// mayTell is whether a controller hears of a launch that only a session names, by the look d at this disk. One of the lost node that has no
// record here and gets none any more never has a right, and an attempt that heard of it would wait for its record for good. One that was told
// gets its record all the same. A look at a disk that hangs is a wait, and the next one tells what this one leaves out.
func (f *fenceSide) mayTell(l record.Launch, d planDisk) bool {
	if f == nil || slices.ContainsFunc(d.joined, func(j participant.Join) bool { return j.Daemon == l }) {
		return true
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.told[l] && (d.hangs != nil || d.joinsClosed != nil && (l.Node == d.joinsOf || slices.Contains(survey.NoCopy(d.authority), l.Node))) {
		return false
	}
	f.told[l] = true
	return true
}

func (f *fenceSide) refuses(authority record.Hash, l record.Launch) error {
	f.mu.Lock()
	told := f.told[l]
	f.mu.Unlock()
	if told {
		return nil
	}
	return f.closed(authority, l.Node)
}

// keepJoin takes only the record of the launch that brings it, about the authority of the header. One of a guest that this node
// does not know would later stop every takeover here.
func (f *fenceSide) keepJoin(ctx context.Context, h record.ControlHeader, raw []byte) error {
	j, err := participant.DecodeJoin(f.cluster, raw)
	switch {
	case err != nil:
		return err
	case j.Daemon != h.Sender || j.Authority != h.Authority:
		return errors.New("a join record of another launch or another authority")
	case !f.enrolled(j.Guest):
		return errors.New("the allowlist of this node does not have the guest of the join record")
	}
	return f.joins.Keep(ctx, j, func() error { return f.refuses(j.Authority, j.Daemon) })
}
