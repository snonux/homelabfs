package daemoncli

// Transactions through the distributed core (r15; key all_origin_transactions, off by default;
// docs/spec/Transactions/17-the-key.md). With the key A orders transactions beside the writes of
// all nodes, B keeps what A does in one, and every node keeps the starts that they agree on. The
// command homelabfs transaction asks for one at A. A mount (all_origin_nfs_lab_mount) goes beside
// them: its changes are ordinary writes, and it sees what a transaction did.

import (
	"cmp"
	"errors"
	"time"

	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// checkTransactions keeps the key to what transactions were tried with. A checkpoint of a stream
// with a transaction in it cannot be written yet, so everything that needs one is excluded, and
// all_origin_retirement with it: the key brings the same retirement, over the agreed starts.
func checkTransactions(c Config) error {
	switch {
	case !c.AllOriginTransactions:
		return nil
	case !c.AllOriginClientIO || !c.AllOriginRetention:
		return errors.New("all_origin_transactions requires all_origin_client_io and all_origin_retention")
	case c.AllOriginCheckpoints || c.AllOriginRetirement || c.AllOriginSnapshotHolder != "" || c.AllOriginSnapshotCheckpoints || c.AllOriginNFSLabRestart:
		return errors.New("all_origin_transactions excludes all_origin_checkpoints, _retirement, _snapshot_holder, _snapshot_checkpoints and _nfs_lab_restart: no checkpoint can hold a transaction yet")
	case hasLabNFSKey(c) && !c.AllOriginNFSLabMount || c.AllOriginNFSLabTakeover || c.AllOriginNFSLabLarge:
		return errors.New("all_origin_transactions takes the all_origin_nfs_lab keys only with all_origin_nfs_lab_mount and without _takeover and _large: numbered requests exclude transactions, nobody could tell a mount behind a takeover what became of its calls, and the starts of a larger volume were not tried")
	case c.AllOriginTransition || c.AllOriginAcceptLoss || c.AllOriginEmergency || c.AllOriginPlacement || c.AllOriginReplicaInspect || c.AllOriginRestored || c.Trim:
		return errors.New("all_origin_transactions excludes all_origin_transition, _accept_loss, _emergency, _placement, _replica_inspect, _restored and trim: nobody has shown yet that they go with transactions")
	}
	return nil
}

// transactionsOf is what the key gives the node, or nil.
func transactionsOf(c Config) *normalnode.TransactionsOptions {
	if !c.AllOriginTransactions {
		return nil
	}
	return &normalnode.TransactionsOptions{Limits: serveStoreLimits}
}

// trimPause is the time between two passes of the trim that the key brings. What goes needs three of them: the word that all nodes keep a
// start, a release, and the word of the other nodes about that. Until then it counts for a takeover, so the pause is short.
const trimPause = 5 * time.Second

// withTrim turns the trim below the agreed starts on in o. A test that brings a trim of its own has that one.
func (s *replicationServe) withTrim(c Config, o *normalnode.CatchUpOptions) {
	if c.AllOriginTransactions && o.Retention == nil {
		o.BelowStarts = cmp.Or(s.opts.trimPause, trimPause)
	}
}

// journalLimits are the limits of the journals and copies of this node. With transactions they are left early, or a trim, which
// takes whole instances, would leave too much.
func journalLimits(c Config, limits segment.OriginLimits) segment.OriginLimits {
	if c.AllOriginTransactions && limits.Roll == 0 {
		limits.Roll = normalnode.JournalRoll
	}
	return limits
}
