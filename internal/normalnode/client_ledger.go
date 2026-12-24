package normalnode

// A's ledger of operation IDs and objects as the node sees it (task 9d5, slice 6c3;
// docs/design/Core-client-ledger.md): what it says to the operator, and the budget of
// the answers table, which the ledger bounds. The ledger itself is in logicalview.

import (
	"context"
	"fmt"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// answerBytes is what one published slot costs at most for as long as the closure lives: its
// entry in the answers table with its places in the two maps, and what the checkpoint
// producer keeps of its claim (baseline.Decoded; measured, TestAnswerBytes).
const answerBytes = 512

// reserveAnswers counts the answers table against the budget before its first entry.
// Each slot has an ID of its own in the view's ledger and no entry is ever dropped, so
// the ledger's limit is the table's. Without the client path the table has bare cuts
// and stays uncounted, as before.
func (c *closure) reserveAnswers(a record.NormalAuthority) (err error) {
	if !c.clients {
		return nil
	}
	cost := uint64(c.view.Ledger().Limit) * answerBytes
	c.answers, err = c.budget.Reserve(admission.Request{Peer: a.Sequencer.Node.String(), Volume: a.Volumes[0].Volume.String(), Closure: a.Closure.String(),
		Class: admission.Memory, Cost: admission.Resources{Bytes: cost, OwnerRAM: cost, Operations: 1}})
	if err != nil {
		return fmt.Errorf("normalnode: the answers table: %w: %w", fsapi.NoSpace, err)
	}
	return nil
}

// LedgerWarning is the percentage from which the status warns.
const LedgerWarning = 90

// LedgerState is what the status says about the use of a ledger.
func LedgerState(u logicalview.LedgerUse) string {
	switch p := u.Percent(); {
	case p >= 100:
		return "STOPPED(ledger-full)"
	case p >= LedgerWarning:
		return "WARNING(ledger)"
	}
	return "OK"
}

// Ledger returns on A the use of its view's ledger and which view that is. ok is false
// on every other node and without a permanent ledger (logicalview.Limits.Ledger).
func (r *Replication) Ledger() (use logicalview.LedgerUse, view fsapi.UUID, ok bool) {
	cl := r.clientClosure()
	if cl == nil || r.roles.cfg.Limits.Ledger == 0 {
		return use, view, false
	}
	return cl.view.Ledger(), cl.view.Generation(), true
}

// keyMissingFor reports whether the newest checkpoint of a's closure on this node's disk
// needs the key all_origin_retirement, which is not set. A daemon reads its keys only when
// it starts, and an A that starts again refuses its authority for the data on its disk
// (refuseEarlierData). So its producer never runs, and nobody else would name the key.
// This only reads. A checkpoint that cannot be read says nothing about the key.
func (n *Node) keyMissingFor(ctx context.Context, a record.NormalAuthority) bool {
	if n.repl == nil || n.repl.roles == nil || n.repl.roles.cfg.Limits.Ledger > 0 {
		return false
	}
	m, raw, err := closurestore.ReadCurrent(ctx, n.journal, a.Cluster, a.Closure)
	if err != nil || raw == nil {
		return false
	}
	b, err := baseline.Decode(m, raw)
	return err == nil && b.Ranged()
}

// adminLedger is Ledger for the admin socket, or nil. An A whose store needs the ledger,
// and that has none, says so: it publishes nothing. So does a node that installed no
// authority over such a store.
func (r *Replication) adminLedger() *admin.Ledger {
	u, _, ok := r.Ledger()
	if !ok {
		if r.keyMissing.Load() && (r.clientClosure() != nil || !r.Installed()) {
			return &admin.Ledger{State: "MISSING(all_origin_retirement)"}
		}
		return nil
	}
	return &admin.Ledger{State: LedgerState(u), IDs: u.IDs, Objects: u.Objects, Limit: u.Limit, Percent: u.Percent(), WithoutEffect: u.WithoutEffect}
}
