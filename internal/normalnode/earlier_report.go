package normalnode

// What the nodes tell A about their check for earlier data (task 9d5, slice 6a;
// docs/design/Core-client-io.md, "Restart and retirement"). A cannot see another
// node's disk. A session alone says nothing about it: a node without the client
// path installs an authority without the check. So a node that did look says so,
// and A grants nothing before every node that the authority names has.

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// The rules that a node reports: CheckEarlierData looks for the same with both, and the
// number says with which key the node looked. Each key must be on at every node or at none,
// so A counts only a node that has its own: the other one's requests are planned otherwise.
const (
	earlierRuleClients   uint8 = 1 // the client path
	earlierRuleSnapshots uint8 = 2 // the gated producer over the catch-up's copies, or the snapshot gate with the producer beside clients
	// Both together are 3.

	// earlierRulePhaseSlots goes beside them. The node has noted durably, before it said so, that
	// its journals may hold phase slots (Node.markPhaseSlots): a build that cannot know them will
	// not start there. An A with runs counts no node without it, and any other A passes over it.
	earlierRulePhaseSlots uint8 = 4
)

// earlierRule is what this node says of itself.
func (r *Replication) earlierRule() uint8 {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.phaseSlots {
		return r.earlierRuleLocked() | earlierRulePhaseSlots
	}
	return r.earlierRuleLocked()
}

func (r *Replication) earlierRuleLocked() uint8 {
	switch {
	case r.roles == nil || !r.roles.cfg.reserveSnapshots:
		return earlierRuleClients
	case r.roles.cfg.planner == nil:
		return earlierRuleSnapshots
	}
	return earlierRuleClients | earlierRuleSnapshots
}

// selfChecked keeps that this node's disk passed the check for the authority hash.
func (r *Replication) selfChecked(hash record.Hash) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.checked = hash
}

// tellsChecked reports whether this node tells peer of its check: it passed it
// for the installed authority, and peer is A.
func (r *Replication) tellsChecked(peer record.Launch) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.authority != nil && r.checked == r.hash && peer == r.authority.Sequencer
}

// peerChecked takes the word of the peer of session id. The Authorizer has bound
// it to that session, the peer's launch and the installed authority. A peer that looked
// under another rule stays one that did not say it (FirstWriteWait).
func (r *Replication) peerChecked(id fsapi.UUID, rule uint8) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, err := r.sessionLocked(id)
	if err != nil {
		return err
	}
	s.checked = rule&^earlierRulePhaseSlots == r.earlierRuleLocked() &&
		(rule&earlierRulePhaseSlots != 0 || r.roles == nil || r.roles.cfg.runs == nil)
	r.confirmLocked(s)
	if s.checked {
		r.claimLocked(s.peer)
	}
	return nil
}

// confirmLocked counts the peer of a READY session that said that it looked.
func (r *Replication) confirmLocked(s *session) {
	if !s.ready || !s.checked {
		return
	}
	if r.confirmed == nil {
		r.confirmed = map[fsapi.UUID]bool{}
	}
	r.confirmed[s.peer.Node] = true
}

// unconfirmed lists, on an A that looks itself (takeJournal) or has runs, the nodes the authority names
// that did not say yet that they looked for earlier data: absent ones have no
// READY session now, silent ones have one. A looks itself. Once a node said it,
// its later absence changes nothing.
func (r *Replication) unconfirmed() (absent, silent []fsapi.UUID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.authority == nil || r.local != r.authority.Sequencer || r.roles == nil || r.roles.cfg.planner == nil && r.earlier == nil && r.roles.cfg.runs == nil {
		return nil, nil
	}
	ready := []fsapi.UUID{r.local.Node}
	for _, s := range r.sessions {
		if s.ready {
			ready = append(ready, s.peer.Node)
		}
	}
	for _, node := range r.authority.Admitted {
		switch {
		case r.roles.succeeds(r.hash).without(node): // S4 proved what its disk could have said, and it may never come back
		case r.confirmed[node] || node == r.local.Node && r.checked == r.hash:
		case slices.Contains(ready, node):
			silent = append(silent, node)
		default:
			absent = append(absent, node)
		}
	}
	return absent, silent
}

// newStart is the way on for an authority that can never be complete, because it
// names a launch or a node that will not come back. authority-install does not do
// it: it cannot know that no daemon runs under the old authority any more.
const newStart = "Never replace or empty a node that refuses: it holds data. Nobody asks the disk of a replaced node; if the volume was ever written, it may hold the only copy. " +
	"Only if the volume was never written, and a node was restarted or is gone for good, so that it cannot join this authority: " +
	"stop the daemons on all nodes; put a replacement for a node that is gone into the cluster file; move the authority file away on every node, but no journal; " +
	"start the daemons; install a new authority with the next epoch and the new launches of A and B on every node. " +
	"authority-install replaces no file by itself. Each node that is left looks at its disk again"

// FirstWriteWait reports on A that it grants nothing yet, because a node has not
// said that it holds no earlier data, or nil. A cannot tell a node that refuses
// from one that is down: without an installed authority neither has a session.
func (r *Replication) FirstWriteWait() error {
	absent, silent := r.unconfirmed()
	if len(absent)+len(silent) == 0 {
		return nil
	}
	var why []string
	if len(silent) > 0 {
		why = append(why, fmt.Sprintf("connected, but did not say that they looked under A's key: %v (that key, all_origin_client_io, all_origin_snapshot_checkpoints or all_origin_snapshot_holder, is off there, or the software is older, or A runs transactions and the node has not noted that its journals may hold them; a node that is restarted to change that needs a new authority too)", silent))
	}
	if len(absent) > 0 {
		why = append(why, fmt.Sprintf("no session yet: %v (away, or refusing this authority because it holds data; A cannot tell which, only the log of that node does)", absent))
	}
	return fmt.Errorf("BLOCKED(missing-report): no write is granted until every node that the authority names said that its disk holds no earlier data; %s. %s", strings.Join(why, "; "), newStart)
}

// refuseFirst denies a request while a node is unconfirmed, and reports whether
// it did. It runs inside serial.Sequence. The request was never granted.
func (c *closure) refuseFirst(ctx context.Context, q sequencer.Request, unconfirmed bool) (sequencer.Event, bool, error) {
	if !unconfirmed || c.machine.InUse(q.Wire.Operation) {
		return sequencer.Event{}, false, nil
	}
	return c.unavailable(ctx, q)
}
