package normalnode

// A snapshot set of a volume with transactions (or3; docs/spec/Transactions/24-a-set-with-transactions.md). No published checkpoint can hold a
// transaction. What takes its place is a start inside the authority (run_starts.go): A and B prove it of their own disks and keep it whole with
// its files, and so does each other node that is there. So their datasets with a control directory bring the files of the cut.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
)

// errCutRun holds a cut up: a run that was decided by an earlier authority has not gone through yet.
var errCutRun = errors.New("normalnode: a run of the authority before is not over")

// snapshotStop refuses each run while a snapshot barrier keeps admission closed, as snapshotGate.refuse does a request. A successor's
// first run goes through: it ends what was decided before, and the drain waits for it.
func (r *Replication) snapshotStop(first bool) error {
	if first || !r.snapshot.closed() {
		return nil
	}
	return fmt.Errorf("a snapshot of the volume holds all changes up; nothing was done, and the same can be asked again: %w", fsapi.Unavailable)
}

// runCapturer captures for the snapshot barrier of one install with transactions, whose gate the barrier holds: it waits until B and each node
// that has a session with A found the start at the last slot too. A node that is away is in no one's way, as for a checkpoint. Nothing is published, and the barrier names the digest of the start as its checkpoint.
type runCapturer struct {
	n          *Node
	generation uint64
}

// Capture implements barrier.Capturer. It ends with ctx at the latest, and the barrier asks again until its own time for the cut is over.
func (c runCapturer) Capture(ctx context.Context, id record.UUID) (out barrier.Capture, err error) {
	r := c.n.repl
	a, hash, generation, ok := r.installedAt()
	if !ok || generation != c.generation {
		return out, ErrSnapshotAuthority
	}
	starts := r.roles.cfg.runs.starts
	at, err := c.last(ctx, id)
	if err != nil {
		return out, err
	}
	lacks := []record.UUID{a.Sequencer.Node}
	for {
		if err := r.SnapshotCurrent(c.generation); err != nil {
			return out, err
		}
		if !r.snapshot.held(holdBarrier) {
			return out, errors.New("normalnode: the gate opened before the cut of the set was taken")
		}
		round := starts.round.Load()
		if round != nil && round.hash != hash {
			round = nil
		}
		kept, err := starts.store.KeptIn(hash)
		if err != nil {
			return out, err
		}
		if n := len(kept); n > 0 && kept[n-1].Serial > at.Slot.Serial {
			return out, fmt.Errorf("normalnode: a start at slot %d is kept, and the last slot is %d: %w", kept[n-1].Serial, at.Slot.Serial, fsapi.Stale)
		} else if n > 0 && kept[n-1].Serial == at.Slot.Serial {
			if lacks = r.lackStart(a, round, at.Slot.Serial); len(lacks) == 0 {
				return cutAt(ctx, starts.store, kept[n-1].Digest, at)
			}
		}
		if round != nil {
			round.wanted.Store(at.Slot.Serial)
		}
		select {
		case <-ctx.Done():
			return out, fmt.Errorf("normalnode: WAITING(start): nodes %v do not have the start at slot %d yet, which the set needs of them: %w", lacks, at.Slot.Serial, ctx.Err())
		case <-time.After(drainPoll):
		}
	}
}

// cutAt reads the start back whole.
func cutAt(ctx context.Context, store *keepstore.Starts, digest record.Hash, at record.SelectedRef) (out barrier.Capture, err error) {
	start, _, ok, err := store.LoadDigest(ctx, digest)
	if err != nil || !ok {
		return out, errors.Join(fmt.Errorf("normalnode: the start %x of the set cannot be read back", digest[:4]), err)
	}
	if start.Checkpoint.Manifest.Cut != at {
		return out, fmt.Errorf("normalnode: the start of slot %d is at another cut than the last one: %w", at.Slot.Serial, fsapi.Stale)
	}
	return barrier.FromStart(start.Checkpoint)
}

// lackStart are the nodes that A still waits for, which has the start at serial: B, and who else has a session with A. s is nil between two rounds of the catch-up.
func (r *Replication) lackStart(a record.NormalAuthority, s *startRound, serial uint64) (lacks []record.UUID) {
	for _, node := range a.Admitted {
		if node == a.Sequencer.Node || s != nil && s.has(node, serial) {
			continue
		}
		if _, there := r.SessionWith(node); there || node == a.OwnerPartner.Node {
			lacks = append(lacks, node)
		}
	}
	return lacks
}

// has is whether node said that its start at serial is that of A.
func (s *startRound) has(node record.UUID, serial uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.voices[node]
	return v != nil && !v.differs() && v.at >= serial
}

// last is the last slot at the closed gate, of a transaction or of a write. A Sync can come behind the drain, and is waited for.
func (c runCapturer) last(ctx context.Context, id record.UUID) (at record.SelectedRef, err error) {
	r := c.n.repl
	cl, err := r.snapshotClosure(c.generation, id)
	if err != nil {
		return at, err
	}
	for {
		busy := false
		if err := cl.serial.Sequence(ctx, func(context.Context) error {
			head := cl.machine.Head()
			switch busy = !cl.machine.Quiescent(); {
			case !r.snapshot.held(holdBarrier):
				return errors.New("normalnode: snapshot cut outside a closed gate")
			case busy:
			case cl.machine.Unfinished() != nil:
				return fmt.Errorf("%w: %w", errCutRun, cl.machine.Unfinished())
			case head == nil:
				return errNothingPublished
			default:
				at = *head
			}
			return nil
		}); err != nil || !busy {
			return at, err
		}
		select {
		case <-ctx.Done():
			return at, fmt.Errorf("normalnode: a Sync holds up the snapshot cut: %w", ctx.Err())
		case <-time.After(drainPoll):
		}
	}
}

// runConflict is why no start comes any more under this authority, or nil: a node found another one than A.
func (r *Replication) runConflict() error {
	starts := r.roles.cfg.runs.starts
	if starts == nil {
		return fmt.Errorf("normalnode: no starts of transactions, which a set needs: %w", fsapi.Unsupported)
	}
	s := starts.round.Load()
	if s == nil {
		return nil
	}
	for _, err := range s.differing() {
		return err
	}
	return nil
}

// startWanted: a set waits for the start at the last slot, and the last one that is kept lies before it.
func (s *startRound) startWanted(last uint64) bool { return s.wanted.Load() > last }
