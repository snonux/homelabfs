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
// is A. The third one is not asked, as it can be gone for good, and no launch of it had a right before one of the two had its record. It is an
// error if one of the two does not say all that it has.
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
		pair := slices.DeleteFunc(slices.Clone(a.Admitted), func(node record.UUID) bool { return node == lost })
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

// ErrNotNew: a guest that a person called new is not.
var ErrNotNew = errors.New("normalnode: the guest is not new")

// TakeoverSettleFloors gives this node a first floor of each guest of its allowlist that has none here, from what both other
// nodes keep. isNew is a person's word that a guest which no node has a floor of never had one. Without it that is an error: a
// control root that was taken away looks the same. A floor that anybody ever signed refuses the word. It is for a command, never
// for a start.
func (n *Node) TakeoverSettleFloors(r TakeoverRoute) func(ctx context.Context, isNew bool) error {
	return func(ctx context.Context, isNew bool) error {
		f, err := n.fenced()
		if err != nil {
			return err
		}
		a, _, ok := n.takeoverAuthority()
		if !ok || len(a.Admitted) != 3 || !slices.Contains(a.Admitted, f.self.Node) {
			return errors.New("normalnode: this node knows no authority of three nodes to ask")
		}
		var all error
		for _, t := range f.allow.Targets {
			if err := n.settleFloor(ctx, r, a, t.VM, isNew); err != nil {
				all = errors.Join(all, fmt.Errorf("guest %s: %w", t.Name, err))
			}
		}
		return all
	}
}

func (n *Node) settleFloor(ctx context.Context, r TakeoverRoute, a record.NormalAuthority, vm record.UUID, isNew bool) error {
	f := n.takeover.fence
	if _, err := f.floors.Floor(ctx, vm); !errors.Is(err, participant.ErrNoFloor) {
		return err // one is here, or a person has to see to it first
	}
	var kept [2][]byte
	none, i := 0, 0
	for _, node := range a.Admitted {
		if node == f.self.Node {
			continue
		}
		at, err := n.TakeoverFloors(r)(node)
		if err == nil {
			kept[i], err = at.Floor(ctx, vm)
		}
		if errors.Is(err, participant.ErrNoFloor) && isNew {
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
