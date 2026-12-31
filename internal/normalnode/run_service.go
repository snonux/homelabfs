package normalnode

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/orderwire"
)

// This file is the transaction service over A's roles (r15 slice 4d-4c;
// docs/spec/Transactions/06-one-order-joining.md). Only RoleConfig.runs reaches it.

// runsConfig is RoleConfig.runs.
type runsConfig struct {
	// capacity is the installed replica resync policy for one authority.
	// The zero value allows no policy writes or checkpoint transfers.
	capacity replicaCapacity
	now      func() time.Time
	domains  []runDomain
	// cleanLimit is RunGateConfig.CleanLimit.
	cleanLimit time.Duration
	// phases is RunGateConfig.PhaseBytes. Only tests set it.
	phases int64
	// evidence is what was sealed before a new authority (run_recovery.go). Nil: a disk
	// with data of an earlier authority is refused. It is called with no lock held.
	evidence func(ctx context.Context, successor record.NormalAuthority) (runEvidence, error)
	// ownWrites lets the recovery read a chosen write of A's own (origintxn.RecoverInput.OwnWrites).
	// Only tests set it; the successor over one is still refused, by another name (slice 3a).
	ownWrites bool
	// othersWrites lets the recovery read a chosen ordinary write of another origin
	// (origintxn.RecoverInput.OthersWrites). Until slice 5b a history with one is refused.
	othersWrites bool
	// partnerPin is Limits.PartnerPin of this node: the bound in bytes of B's pin of its copy of
	// A's stream (run_partner_pin.go); 0: partnerPinDefault. It is here and not in the node's
	// Limits while only tests set runs: so no key and no daemon reaches it.
	partnerPin int64
	// cuts is what the current checkpoint of the installed closure on this node's disk covers
	// of each stream, for the ends of the pin; nil: it is read from the disk (closureCuts).
	cuts func(context.Context) ([]record.SourceCut, error)
	// takeovers is this node's store of what the authorities behind a takeover began from. Nil: it has none, and no takeover goes on
	// from one.
	takeovers takeovers
	// starts makes and proves the starts of a recovery while A runs (run_starts.go). Nil: none.
	starts *startsConfig
}

// runDomain is one cache domain of A's view: its word before a transaction, its half of the
// barrier in it, and the proof of what the barrier said (verify.Transactions.Domain), without
// which a decided COMMIT could never be shown. None may take a lock of the roles or of the
// Replication: they are asked under A's stream lock, or beside an install that has those.
// Held is called inside the view and may not call it. An install does not wait for Barrier
// to return, so the next service can ask a domain that is still in the old call.
type runDomain struct {
	RunDomain
	Barrier fsservice.TransactionBarrier
	Held    func(ctx context.Context, id record.TxnID, evidence record.Hash) error
}

func (r *runsConfig) check(c Carrier) error {
	if r == nil {
		return nil
	}
	if _, ok := c.(orderCarrier); !ok || r.now == nil {
		return fmt.Errorf("normalnode: runs without a clock or a carrier of the order: %w", fsapi.Invalid)
	}
	for _, d := range r.domains {
		if d.Clean == nil || d.Barrier == nil || d.Held == nil {
			return fmt.Errorf("normalnode: runs with a cache domain that gives no word, or has no barrier or no proof of it: %w", fsapi.Invalid)
		}
	}
	return nil
}

// inventory are the domains of the view. Without runs it has none.
func (r *runsConfig) inventory() (out []logicalview.Domain) {
	if r != nil {
		for _, d := range r.domains {
			out = append(out, d.Domain)
		}
	}
	return out
}

func (r *runsConfig) gates() (out []RunDomain) {
	for _, d := range r.domains {
		out = append(out, d.RunDomain)
	}
	return out
}

// held checks what the barrier of d said about the transaction id.
func (r *runsConfig) held(ctx context.Context, id record.TxnID, d logicalview.Domain, evidence record.Hash) error {
	for _, x := range r.domains {
		if x.Domain == d {
			return x.Held(ctx, id, evidence)
		}
	}
	return fmt.Errorf("normalnode: no such cache domain: %w", fsapi.Unsupported)
}

func (r *runsConfig) caches() (out []fsservice.TransactionCache) {
	for _, d := range r.domains {
		out = append(out, fsservice.TransactionCache{Domain: d.Domain, Barrier: d.Barrier})
	}
	return out
}

// chain builds the service: c has all but its log. It is the successor over what was
// recovered, or the one of an authority without a history (newChain).
func (s *roleState) chain(a record.NormalAuthority, src *segment.OriginSource, c fsservice.TransactionConfig, h *runStart) (*fsservice.TransactionService, error) {
	if h.history == nil {
		return s.newChain(a, src, c)
	}
	c.Log, c.Gate = runLog{own: src}, noAdmissionGate{}
	return fsservice.ResumeTransactionService(c, h.history)
}

// newChain builds the service of an authority that has no history. One on this node's disk
// refuses it, of this epoch here and of any other where the install began
// (roleState.begin). What the other nodes hold is asked before the first run
// (Replication.everyNodeLooked).
func (s *roleState) newChain(a record.NormalAuthority, src *segment.OriginSource, c fsservice.TransactionConfig) (*fsservice.TransactionService, error) {
	journals, ok := s.cfg.Journals.(*SharedJournals)
	if !ok {
		return nil, fmt.Errorf("normalnode: runs without this node's earlier journals: %w", fsapi.Unsupported)
	}
	earlier, err := journals.Earlier(context.Background(), a, s.local.Node, s.cfg.Journal)
	if err != nil {
		return nil, err
	}
	log := runLog{own: src}
	for _, j := range earlier {
		log.earlier = append(log.earlier, j.OriginSource)
	}
	c.Log, c.FreshHistory, c.Gate = log, true, noAdmissionGate{}
	return fsservice.NewTransactionService(c)
}

// noAdmissionGate: runs beside the snapshot barrier are refused (machineWithRuns), and an
// install ends the service.
type noAdmissionGate struct{}

func (noAdmissionGate) Closed() bool { return false }

// runLog is A's journal as the log of its own phase frames. The Machine has written and
// synced each before the engine gives it to the log, in the one stream with everything else.
type runLog struct {
	own     *segment.OriginSource
	earlier []*segment.OriginSource // of this node's earlier lifetimes under the same epoch
}

var _ fsservice.TransactionLog = runLog{}

// Append checks that frame is in the journal, byte by byte: there an append of a frame that
// it has reads it back, and one of a new frame, which would go around the Machine, is refused.
func (l runLog) Append(frame []byte) error {
	ref, err := record.NormalReference(frame)
	if err != nil {
		return err
	}
	if ref.Sequence >= l.own.Next() {
		return fmt.Errorf("normalnode: a phase frame at %d that the Machine did not write: %w", ref.Sequence, fsapi.IO)
	}
	_, err = l.own.Append(context.Background(), frame)
	return err
}

// Sync reports a write that failed since: every frame before it was synced on its own.
func (l runLog) Sync() error { return l.own.Err() }

// Empty reports that no frame of any phase slot is there. Frames of ordinary writes and of
// this node as a replica are no history of transactions.
func (l runLog) Empty() (bool, error) {
	found, err := l.find(func([]byte) (bool, error) { return true, nil })
	return !found && err == nil, err
}

// Holds implements fsservice.TransactionLog.
func (l runLog) Holds(authority record.Hash) (bool, error) {
	return l.find(func(frame []byte) (bool, error) { return origintxn.HoldsAuthority([][]byte{frame}, authority) })
}

// find looks for a phase frame. A journal whose beginning was trimmed cannot tell.
func (l runLog) find(is func(frame []byte) (bool, error)) (bool, error) {
	ctx := context.Background()
	for _, src := range append([]*segment.OriginSource{l.own}, l.earlier...) {
		cursor, err := src.Cursor(ctx, nil)
		if err != nil {
			return false, err
		}
		for at := uint64(1); ; at++ {
			frame, _, err := cursor.Next(ctx)
			if errors.Is(err, io.EOF) {
				if at != src.Next() {
					return false, fmt.Errorf("normalnode: a journal that was trimmed does not tell its history of transactions: %w", fsapi.Unsupported)
				}
				break
			}
			if err != nil {
				return false, err
			}
			if !orderwire.Phase(frame) {
				continue
			}
			if found, err := is(frame); found || err != nil {
				return found, err
			}
		}
	}
	return false, nil
}

// errNotLooked is what a run hears before A asked for the first time.
var errNotLooked = fmt.Errorf("BLOCKED(missing-report): no run is granted before every node said that its disk holds no earlier data: %w", ErrNotReady)

// everyNodeLooked is nil once every node that the installed authority names said that its
// disk holds no earlier data (FirstWriteWait), and that authority is hash. It takes r.mu, so
// never under the stream lock.
func (r *Replication) everyNodeLooked(hash record.Hash) error {
	r.mu.Lock()
	installed := r.authority != nil && r.hash == hash
	r.mu.Unlock()
	if !installed {
		return fmt.Errorf("%w: another authority is installed", ErrNotReady)
	}
	return r.FirstWriteWait()
}
