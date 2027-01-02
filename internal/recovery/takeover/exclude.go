package takeover

// C3 as the controller sees it (task ad5, T10; docs/spec/Takeover/11-broker-process.md, "C3 at the node"): which launches
// their own answers did not close, and who is asked to exclude them.

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// Case is what C3 has to know of an attempt. All of it comes from the logs of this node, etcd and what the nodes told.
type Case struct {
	Attempt   record.UUID
	Authority record.NormalAuthority // that ends
	Promise   []byte                 // of the attempt for it, as it was sent
	Pair      [2]record.Launch       // A' and B', which live. No stop may touch them.
	// Predecessors and Successors are the authority that ends and the one that was reserved, for each volume.
	Predecessors, Successors []record.Authority
	// Open are all rights and views of each launch that its own answers do not close as a whole.
	Open []fence.Domain
	// Cold: the operator said that all nodes were down (Command.Cold). Only then a restart of the host is proof of an end.
	Cold bool
}

// Excluder is the action of C3. A wait is an error of WaitFor.
type Excluder interface {
	// Exclude proves the end of each launch of c.Open that is of node. It sends no request that StoredBytes did not give
	// before: the INTENT has to name it first.
	Exclude(ctx context.Context, c Case, node record.UUID) (transition.Outcome, error)
	// StoredBytes are the digests of all requests that the attempt stored for a guest of node, rising.
	StoredBytes(ctx context.Context, attempt, node record.UUID) ([]record.Hash, error)
	// Again asks the broker once more, with a new nonce, about each stop that closes a launch of c.Open, and gives the evidence of its
	// answers. It asks for no stop. One attempt needs it once: an answer that is stored is given again (I5).
	Again(ctx context.Context, c Case) ([]transition.Evidence, error)
	// Verify reads the proofs again, also those of Again. It asks nobody. A zero node is every node.
	Verify(ctx context.Context, attempt, node record.UUID, ev []transition.Evidence) (bool, error)
}

// fences: what C3 could never do is said before anybody is stopped. At D1 it is a refusal, and at D5 the attempt waits or ends by it.
// Two things count only until D2: a launch that needs a recorded stop, and one without a join record. From the reservation on every
// node is closed for good, the broker or that launch may still help, and an attempt is the only way on. The first does not count at a cold
// start either: the volume is as good as closed, and that the broker has each stop is what the operator says and C3 asks.
func (c *Controller) fences(ctx context.Context, l *lines, cmd Command, own record.UUID, s seen) {
	cfg := c.cfg.Close
	if cfg == nil || cfg.Exclusion == nil || cfg.Exclusion.Look == nil || !s.pair[0].Node.Valid() {
		return
	}
	if cmd.OwnerStays {
		c.ranOnce(ctx, l, cmd.LostNode, s)
	}
	asked, _, _ := c.asked(own) // an error comes back with the next one that reads the log
	err := cfg.Exclusion.Look(ctx, s.authority, s.pair)
	if (cmd.Cold || cmd.StopsRecorded) && strings.HasPrefix(WaitReason(err), NoRecordedStop) { // the last thing that the look says, so nothing else is hidden by it
		err = nil
	}
	if err == nil && asked.Reserved == nil {
		err = c.allJoined(ctx, s)
	}
	if strings.HasPrefix(WaitReason(err), NoRecordedStop) || errors.Is(err, errNoJoinRecord) {
		if asked.Reserved != nil {
			return
		}
		switch e := ReadEtcd(ctx, c.cfg.Etcd, s.volume()); {
		case e.Err != nil:
			l.unread(e.Err)
			return
		case e.Live() != nil:
			return
		}
	}
	switch reason := WaitReason(err); {
	case err == nil:
	case errors.Is(err, errNoJoinRecord):
		l.add(BlockDiscovery, "if that launch still runs, see to why its join record is not at another node, and give the command again. If it is over, nothing in this version closes it. "+RestartCost, "%v", err)
	case reason == "discovery" || strings.HasPrefix(reason, FloorUnknown): // it can pass, and at D5 it must not end the attempt
		l.add(BlockDiscovery, "see to what that node cannot read", "what C3 needs is not known now (%s): %v", reason, err)
	case strings.HasPrefix(reason, NoRecordedStop):
		l.add(BlockCannotFence, "a person: look at the records of the fence broker (hfs-fence broker-show). If it recorded the stop of that launch, or its launch guard started that guest again since in the same boot of the host, give the command again with --stops-recorded. If neither, nothing in this version closes it. "+RestartCost, "C3 could not come to its end (%s): %v", reason, err)
	default:
		l.add(BlockCannotFence, "a person: see to the guest or the floor that reason names, before anything is stopped. "+RestartCost, "C3 could not come to its end (%s): %v", reason, err)
	}
}

// ranOnce: each successor stands on the proven end of a launch of the lost node. The third node can have none under this authority, if it was away
// since the takeover that made it: then there is nothing to exclude, and no successor could be told from a wrong one.
func (c *Controller) ranOnce(ctx context.Context, l *lines, lost record.UUID, s seen) {
	joined, err := c.cfg.Close.Exclusion.Domains(ctx, s.authority, s.pair)
	switch {
	case err != nil: // Look asks once more, and may be lucky
		l.add(BlockDiscovery, "see to what that node cannot read, and give the command again", "whether node %s ever joined this authority is not known now: %v", lost, err)
	case !slices.ContainsFunc(joined, func(d fence.Domain) bool { return d.Launch.Node == lost }):
		l.add(BlockNeverJoined, "bring that node to this authority once (takeover-base; with --new-disk if its disk is gone), on any host that is enrolled as its guest. After that it can be given up again",
			"no launch of node %s ever joined this authority, so there is no end to prove, and a new authority would have nothing new to stand on", lost)
	}
}

var errNoJoinRecord = errors.New("no join record names it")

// allJoined: C4 waits for the join record of each launch that a node told of or a log names, for good if that is over (inventory).
func (c *Controller) allJoined(ctx context.Context, s seen) error {
	hash, err := record.NormalAuthorityHash(s.authority)
	if err != nil || len(c.told[hash]) == 0 {
		return err
	}
	joined, err := c.cfg.Close.Exclusion.Domains(ctx, s.authority, s.pair)
	if err != nil {
		return WaitFor("discovery", err)
	}
	for _, l := range c.told[hash] {
		if !slices.ContainsFunc(joined, func(d fence.Domain) bool { return d.Launch == l }) {
			return WaitFor("discovery", fmt.Errorf("launch %s of node %s is known to have been there, and %w: C4 would wait for that with the volume closed", l.Incarnation, l.Node, errNoJoinRecord))
		}
	}
	return nil
}

// WaitFor is an error that ends nothing: the attempt waits by the name reason, and err is what it shows.
func WaitFor(reason string, err error) error { return &passing{reasonText(reason), err} }

// WaitReason is the name of a wait, empty if err is none.
func WaitReason(err error) string {
	if p := new(passing); errors.As(err, &p) {
		return p.reason
	}
	return ""
}

// need is a Case with what C4 needs beside it.
type need struct {
	Case
	promises  []record.TransitionPromise
	inventory []fence.Domain
	own       []fence.Reply // the answers of C2 that count
}

// needs is made anew at each try, as the nodes can have told of another launch since.
func (a *Attempt) needs(ctx context.Context) (n need, err error) {
	if n.promises, err = a.decoded(); err != nil {
		return n, err
	}
	stored, err := a.c.cfg.Asks.Promises(a.id)
	if err != nil || len(stored) != 1 || a.reserved == nil {
		return n, errors.Join(err, fmt.Errorf("takeover: C3 with %d promises, and a reservation: %t", len(stored), a.reserved != nil))
	}
	if n.inventory, err = a.inventory(ctx); err != nil {
		return n, err
	}
	if n.own, err = a.answers(ctx); err == nil {
		n.own, err = promised(n.own, n.promises)
	}
	if err == nil {
		n.own, err = a.withEnded(ctx, n.inventory, n.own)
	}
	if err != nil {
		return n, err
	}
	n.Case = Case{Attempt: a.id, Authority: a.seen.authority, Promise: stored[0].Promise, Pair: a.seen.pair, Cold: a.cmd.Cold}
	for _, l := range launchesOf(n.inventory) {
		if _, whole := answersOf(l, n.inventory, n.own); !whole {
			n.Open = append(n.Open, slices.DeleteFunc(slices.Clone(n.inventory), func(d fence.Domain) bool { return d.Launch != l })...)
		}
	}
	old, next := a.seen.etcd.Grant.Grant.History, a.reserved.Attempt.Reserved[0].History
	n.Predecessors = vectors(n.Authority, n.Authority.Sequencer, n.Authority.OwnerPartner, old)
	n.Successors = vectors(n.Authority, n.Pair[0], n.Pair[1], next)
	return n, nil
}

// vectors is an authority as a request to the broker names it. There is one volume, as the look allows no more.
func vectors(a record.NormalAuthority, sequencer, partner record.Launch, h cluster.History) (out []record.Authority) {
	for _, v := range a.Volumes {
		out = append(out, record.Authority{Volume: v.Volume, Generation: v.Generation, Configuration: h.Configuration, Epoch: h.Epoch, Owner: sequencer.Node, Partner: partner.Node,
			Members: v.Replicas, CoordinatorTerm: h.CoordinatorTerm, OwnerIncarnation: sequencer.Incarnation, PartnerIncarnation: partner.Incarnation})
	}
	return out
}

// endsFor ends the attempt for an error of needs that does not pass by itself.
func (a *Attempt) endsFor(ctx context.Context, err error) (out transition.Outcome, ended bool, _ error) {
	reason := ""
	if errors.Is(err, coord.ErrNotFound) {
		reason = reasonRestored
	}
	if damage := new(transition.DamagedLog); errors.As(err, &damage) {
		reason = reasonDamaged
	}
	if reason == "" {
		return out, false, nil
	}
	out, err = a.stop(ctx, participant.AskNeedsOperator, reason)
	return out, true, err
}

// excludedNodes are the nodes of which a launch is open. The lost node is one of them for sure.
func (a *Attempt) excludedNodes(ctx context.Context) (out []record.UUID, err error) {
	n, err := a.needs(ctx)
	if _, ended, bad := a.endsFor(ctx, err); ended {
		return nil, errors.Join(bad, WaitFor("discovery", err)) // the next look at the attempt finds that it is over
	}
	if err != nil {
		// What is missing can be of a node that was started again, and that ends the attempt. Nobody else would look.
		_, bad := a.recheck(ctx)
		return nil, errors.Join(bad, err)
	}
	for _, d := range n.Open {
		if !slices.Contains(out, d.Launch.Node) {
			out = append(out, d.Launch.Node)
		}
	}
	if !slices.Contains(out, a.cmd.LostNode) {
		err = fmt.Errorf("takeover: the lost node counts as closed, and nobody asked it (%s)", hex.EncodeToString(a.cmd.Authority[:4]))
	}
	return out, err
}

// excludes is C3 at one node. No guest is stopped for an attempt that can go no further, as after a restart of B or C.
func (a *Attempt) excludes(ctx context.Context, r transition.Request) (transition.Outcome, error) {
	if out, err := a.recheck(ctx); err != nil || out.Hold != transition.Running || out.Superseded {
		return out, err
	}
	n, err := a.needs(ctx)
	if out, ended, err := a.endsFor(ctx, err); ended {
		return out, err
	}
	if err != nil {
		return transition.Outcome{}, err
	}
	return a.c.cfg.Close.Exclusion.Step.Exclude(ctx, n.Case, *r.Instance)
}
