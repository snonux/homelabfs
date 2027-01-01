package normalnode

// The fields of exclusion.Config that a node fills (docs/spec/Takeover/11-broker-process.md, "The join record at the nodes").

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// ErrNoFence: this node has no TakeoverOptions.Fence.
var ErrNoFence = errors.New("normalnode: " + participant.NoFence)

func (n *Node) fenced() (*fenceSide, error) {
	if n.takeover == nil || n.takeover.fence == nil {
		return nil, ErrNoFence
	}
	return n.takeover.fence, nil
}

// TakeoverRuns is exclusion.Config.Runs at this node: the launches with a join record at one of the two nodes that stay, B and C, or A and C if this
// is A. The third one is not asked, as it can be gone for good, and no launch of it had a right before one of the two had its record. Nor is one
// without a copy: two of the three with one had its record before it had a right (brings). It is an error if one of the two does not say all that it has.
func (n *Node) TakeoverRuns(r TakeoverRoute) func(context.Context, record.NormalAuthority) ([]exclusion.Run, error) {
	return func(ctx context.Context, a record.NormalAuthority) ([]exclusion.Run, error) {
		f, err := n.fenced()
		if err != nil {
			return nil, err
		}
		hash, err := record.NormalAuthorityHash(a)
		if err != nil {
			return nil, err
		}
		lost := a.Sequencer.Node
		if lost == f.self.Node { // it leads only an attempt that replaces its partner
			lost = a.OwnerPartner.Node
		}
		if err := takeover.KnowsCopies(a); err != nil {
			return nil, err
		}
		pair := slices.DeleteFunc(slices.Clone(a.Volumes[0].Replicas), func(node record.UUID) bool { return node == lost })
		self := slices.Index(pair, f.self.Node)
		if len(pair) != 2 || self < 0 {
			return nil, errors.New("normalnode: this node is not one of the two that a takeover of this authority leaves")
		}
		all, err := f.joins.Joins(ctx, hash)
		if err != nil {
			return nil, fmt.Errorf("the join records of this node: %w", err)
		}
		other := pair[1-self]
		raw, err := f.asks(ctx, r, other, hash, a.Closure, record.FenceAsk{What: record.FenceJoins})
		var theirs []participant.Join
		if err == nil {
			theirs, err = participant.DecodeJoins(f.cluster, hash, raw)
		}
		if err != nil {
			return nil, fmt.Errorf("the join records of node %v: %w", other, err)
		}
		return runsOf(append(all, theirs...))
	}
}

// runsOf has each launch once. Two records of one launch that differ are an error: one of them names the wrong guest, and nobody
// knows which.
func runsOf(all []participant.Join) (out []exclusion.Run, err error) {
	seen := map[record.Launch]participant.Join{}
	for _, j := range all {
		had, ok := seen[j.Daemon]
		if ok && had != j {
			return nil, fmt.Errorf("%w: launch %v of node %v has another one at the other node", participant.ErrJoinConflict, j.Daemon.Incarnation, j.Daemon.Node)
		}
		if !ok {
			seen[j.Daemon] = j
			out = append(out, exclusion.Run{Daemon: j.Daemon, Guest: j.Guest, Generations: []record.UUID{j.Generation}})
		}
	}
	return out, nil
}

// TakeoverEnded is exclusion.Config.Ended at this node: what fenceSide.endedHere says here, and at the other node of the pair by a message.
func (n *Node) TakeoverEnded(r TakeoverRoute) func(context.Context, record.NormalAuthority, record.UUID) ([]exclusion.Run, error) {
	return func(ctx context.Context, a record.NormalAuthority, node record.UUID) ([]exclusion.Run, error) {
		f, err := n.fenced()
		if err != nil {
			return nil, err
		}
		hash, err := record.NormalAuthorityHash(a)
		if err != nil {
			return nil, err
		}
		if node == f.self.Node {
			all, err := f.endedHere(ctx, hash)
			if err != nil {
				return nil, err
			}
			return runsOf(all)
		}
		raw, err := f.asks(ctx, r, node, hash, a.Closure, record.FenceAsk{What: record.FenceEnded})
		if err != nil {
			return nil, err
		}
		all, err := participant.DecodeJoins(f.cluster, hash, raw)
		if err != nil {
			return nil, err
		}
		return runsOf(all)
	}
}

// TakeoverCreators is exclusion.Config.Creators at this node. It goes on where the looks for a plan and for D1 stopped, so after
// those it reads only the new frames. What a release took is not looked at any more: this list is the second look, and the join
// records are the first.
func (n *Node) TakeoverCreators() func(context.Context, record.NormalAuthority) ([]record.Launch, error) {
	return func(ctx context.Context, a record.NormalAuthority) ([]record.Launch, error) {
		if _, err := n.fenced(); err != nil {
			return nil, err
		}
		hash, err := record.NormalAuthorityHash(a)
		if err != nil {
			return nil, err
		}
		look, stop, grace := n.lookTime(ctx)
		defer stop()
		d := n.diskInTime(look, stop, grace, hash, func() planDisk { return n.planDiskFrom(look, a, hash, &n.takeover.looks.kept) })
		if d.hangs != nil {
			return nil, busyLook(d.hangs)
		}
		return d.creatorsUnder(a)
	}
}

// creatorsUnder is an error unless every frame was read. A journal of another epoch is of another authority, with its own records.
func (d planDisk) creatorsUnder(a record.NormalAuthority) (out []record.Launch, err error) {
	if !d.all() {
		return nil, fmt.Errorf("not every frame of this node was read: %w", d.doubt())
	}
	for _, s := range d.streams {
		if slices.ContainsFunc(a.Volumes, func(v record.NormalVolume) bool {
			return v.Volume == s.stream.Volume && v.Generation == s.stream.Generation && v.Configuration == s.stream.Configuration && v.Epoch == s.stream.Epoch
		}) {
			out = append(out, s.facts.creators...)
			if s.cut != nil { // its first frame can be the cut one
				if l, known, err := s.cut.Creator(); err != nil {
					return nil, err
				} else if known {
					out = append(out, l)
				}
			}
		}
	}
	return takeover.Distinct(out), nil
}

// TakeoverFloors is exclusion.Config.Floors at this node: its own floors, and those of another node by messages.
func (n *Node) TakeoverFloors(r TakeoverRoute) func(record.UUID) (exclusion.Floors, error) {
	return func(node record.UUID) (exclusion.Floors, error) {
		f, err := n.fenced()
		switch {
		case err != nil:
			return nil, err
		case node == f.self.Node:
			return f.floors, nil
		}
		a, hash, ok := n.takeoverAuthority()
		if !ok {
			return nil, errors.New("normalnode: this node knows no authority to ask about")
		}
		return farFloors{f, r, node, hash, a.Closure}, nil
	}
}

// farFloors are the floors of another node.
type farFloors struct {
	f         *fenceSide
	r         TakeoverRoute
	node      record.UUID
	authority record.Hash
	closure   record.UUID
}

func (x farFloors) Floor(ctx context.Context, vm record.UUID) ([]byte, error) {
	return x.f.asks(ctx, x.r, x.node, x.authority, x.closure, record.FenceAsk{What: record.FenceFloor, VM: &vm})
}

func (x farFloors) Keep(ctx context.Context, vm record.UUID, signed []byte) error {
	_, err := x.f.asks(ctx, x.r, x.node, x.authority, x.closure, record.FenceAsk{What: record.FenceKeepFloor, VM: &vm, Bytes: signed})
	return err
}

// FloorWords are what only a person knows about the floors.
type FloorWords struct {
	// New: a guest that no node which answers has a floor of never had one. Without it that is an error: a control root that was taken away looks
	// the same. A floor that anybody ever signed refuses the word.
	New bool
	// Gone is the one other node whose disk is gone for good, zero if both answer. Its floor can have been the higher one. That costs no proof: a
	// launch that was stopped never comes back, so what a lower floor lets in is still true. It costs the notice that the store of the
	// broker was put back to between the two.
	Gone record.UUID
}

var (
	// ErrNotNew: a guest that a person called new is not.
	ErrNotNew = errors.New("normalnode: the guest is not new")
	// ErrNotGone: a node that a person called gone is not.
	ErrNotGone = errors.New("normalnode: the node is not gone")
)

// TakeoverSettleFloors gives this node a first floor of each guest of its allowlist that has none here, from what both other
// nodes keep, but for what a person says. It is for a command, never for a start.
func (n *Node) TakeoverSettleFloors(r TakeoverRoute) func(context.Context, FloorWords) error {
	return func(ctx context.Context, words FloorWords) error {
		f, err := n.fenced()
		if err != nil {
			return err
		}
		a, _, ok := n.takeoverAuthority()
		if !ok {
			return errors.New("normalnode: this node knows no authority of three nodes to ask")
		}
		if err := takeover.KnowsCopies(a); err != nil {
			return err
		}
		if !slices.Contains(a.Volumes[0].Replicas, f.self.Node) {
			return errors.New("normalnode: this node keeps no copy of the volume, so it can lead no takeover, and needs no floor of a guest")
		}
		if gone := words.Gone; gone != (record.UUID{}) {
			if gone == f.self.Node || !slices.Contains(a.Volumes[0].Replicas, gone) {
				return fmt.Errorf("%w: %v is not one of the two others", ErrNotGone, gone)
			}
			if f.answers(ctx, r, gone) {
				return fmt.Errorf("%w: %v answers, so ask it", ErrNotGone, gone)
			}
		}
		var all error
		for _, t := range f.allow.Targets {
			if err := n.settleFloor(ctx, r, a, t.VM, words); err != nil {
				all = errors.Join(all, fmt.Errorf("guest %s: %w", t.Name, err))
			}
		}
		return all
	}
}

// answers: a daemon of node takes a session. That it does not is no proof of anything, but a node that does is not gone.
func (f *fenceSide) answers(ctx context.Context, r TakeoverRoute, node record.UUID) bool {
	ctx, end := context.WithTimeout(ctx, f.askTime)
	defer end()
	_, c, err := r.Dial(ctx, node)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

func (n *Node) settleFloor(ctx context.Context, r TakeoverRoute, a record.NormalAuthority, vm record.UUID, words FloorWords) error {
	f := n.takeover.fence
	if _, err := f.floors.Floor(ctx, vm); !errors.Is(err, participant.ErrNoFloor) {
		return err // one is here, or a person has to see to it first
	}
	var kept [2][]byte
	none, i := 0, 0
	for _, node := range a.Volumes[0].Replicas {
		if node == f.self.Node || node == words.Gone {
			continue
		}
		at, err := n.TakeoverFloors(r)(node)
		if err == nil {
			kept[i], err = at.Floor(ctx, vm)
		}
		if errors.Is(err, participant.ErrNoFloor) && words.New {
			none, err = none+1, nil
		}
		if err != nil {
			return fmt.Errorf("node %v: %w", node, err)
		}
		i++
	}
	if none > 0 && len(kept[0])+len(kept[1]) > 0 {
		return fmt.Errorf("%w: one node has a floor of it that the broker signed, and another one lost its own", ErrNotNew)
	}
	return f.floors.Settle(ctx, vm, kept)
}
