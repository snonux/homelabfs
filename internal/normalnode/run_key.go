package normalnode

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// TransactionsOptions turn transactions on (docs/spec/Transactions/17-the-key.md): A decides
// transactions beside the writes of all nodes, in one order. Every node of a cluster has them, or
// none: a node without them and one with them hold no session.
//
// Limits are those of the volume, as the baseline has them (EmptyBaseline.Limits).
// PartnerPin bounds in bytes what B keeps of its copy of A's stream until all nodes agree on a
// newer start; zero is partnerPinDefault.
type TransactionsOptions struct {
	Limits     storage.Limits
	PartnerPin int64
}

// TransactionsDirectory is the directory in the control directory that has what a node keeps for
// transactions beside its journals: the starts, and what each takeover began from.
const TransactionsDirectory = "transactions"

// errNoTransactions: this node takes no transactions now.
var errNoTransactions = fmt.Errorf("normalnode: this node takes no transactions, which only the node that orders the writes does, with the setting for them: %w", fsapi.Unsupported)

// startTransactions gives the roles what they need for transactions, before anything asks them.
// Without the option c is returned as it is.
func (n *Node) startTransactions(ctx context.Context, controlDir string, c ReplicationConfig) (_ ReplicationConfig, err error) {
	o := c.Transactions
	switch {
	case o == nil:
		return c, nil
	case c.Roles == nil || c.Client == nil || !c.Client.Retirement || c.Client.Space == nil:
		return c, errors.New("transactions need the roles and the client path with its free space and with retirement")
	case c.Roles.runs != nil || c.Client.Checkpoints != nil || c.Checkpoints != nil || c.SnapshotGate || c.OrderedReplica || c.Restored != nil || c.Roles.Resync || c.Roles.NamelessEnd:
		// A checkpoint of a stream with a transaction in it cannot be written yet (errCutRuns). The rest is not proven beside them.
		return c, errors.New("transactions exclude checkpoints, snapshots, a resync on request, ordered launches and the end of nameless files")
	case o.PartnerPin < 0:
		return c, errors.New("the bound of the partner's pin must not be negative")
	}
	if _, err := sharedJournals(c); err != nil {
		return c, err
	}
	dir := filepath.Join(controlDir, TransactionsDirectory)
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return c, err
	}
	disk, err := vfs.NewOS(ctx, dir)
	if err != nil {
		return c, err
	}
	n.services = append(n.services, disk) // closed after the stores in it
	took, err := keepstore.OpenTakeovers(ctx, disk, "takeovers", keepstore.Limits{})
	if err != nil {
		return c, fmt.Errorf("what the takeovers of this volume began from: %w", err)
	}
	n.services = append(n.services, took)
	starts, err := keepstore.OpenStarts(ctx, disk, "starts", keepstore.StartLimits{Images: o.Limits})
	if err != nil {
		return c, fmt.Errorf("the starts of this volume: %w", err)
	}
	n.services = append(n.services, starts)
	roles := *c.Roles
	roles.runs = &runsConfig{now: time.Now, ownWrites: true, othersWrites: true, partnerPin: o.PartnerPin, takeovers: took,
		starts: &startsConfig{store: starts, takeovers: took, old: took}}
	c.Roles = &roles
	n.repl.auth.AdmitOneOrder()
	return c, nil
}

// Transactions is the service that decides transactions of the installed authority. Only A has
// one. It ends with the authority, so a caller asks again after ErrNotReady or an answer that the
// service is closed.
func (n *Node) Transactions() (fsapi.TransactionService, error) {
	s, err := n.transactions()
	if err != nil {
		return nil, err
	}
	return askedTransactions{s, n.repl}, nil
}

// askedTransactions wakes the watch of A's slot behind each question that can bring A a run. The service only queues a run, and A's Machine
// takes it with its next step. Without other writes that is the look at the clock, up to half a second later (watchHolder).
type askedTransactions struct {
	*fsservice.TransactionService
	repl *Replication
}

func (s askedTransactions) wakes() {
	select {
	case s.repl.asked <- struct{}{}:
	default: // the look that is due comes behind this question too
	}
}

func (s askedTransactions) RegisterSession(q fsapi.SessionRequest) *fsapi.Completion[fsapi.SessionOutcome] {
	defer s.wakes()
	return s.TransactionService.RegisterSession(q)
}

func (s askedTransactions) Execute(q fsapi.ExecuteRequest) *fsapi.Completion[fsapi.TransactionOutcome] {
	defer s.wakes()
	return s.TransactionService.Execute(q)
}

func (s askedTransactions) Cancel(q fsapi.IdentityRequest) *fsapi.Completion[fsapi.TransactionOutcome] {
	defer s.wakes()
	return s.TransactionService.Cancel(q)
}

func (s askedTransactions) RetireSession(q fsapi.RetirementRequest) *fsapi.Completion[fsapi.SessionOutcome] {
	defer s.wakes()
	return s.TransactionService.RetireSession(q)
}

func (n *Node) transactions() (*fsservice.TransactionService, error) {
	if n.repl == nil {
		return nil, errNoTransactions
	}
	n.repl.mu.Lock()
	hash, s, a, self := n.repl.hash, n.repl.roles, n.repl.authority, n.repl.local
	n.repl.mu.Unlock()
	switch {
	case s == nil || s.cfg.runs == nil:
		return nil, errNoTransactions
	case a == nil:
		return nil, fmt.Errorf("%w: no authority for transactions", ErrNotReady)
	case a.Sequencer != self:
		return nil, errNoTransactions
	}
	cl, err := s.closureFor(hash)
	if err != nil {
		return nil, err
	}
	if cl.runs == nil || cl.runs.service == nil {
		return nil, errNoTransactions
	}
	return cl.runs.service, nil
}
