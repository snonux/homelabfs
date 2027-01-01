package normalnode

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// RunGate is the origintxn.Gate of a daemon (r15 slice 4d-4;
// docs/spec/Transactions/06-one-order-joining.md, item 7): what a run of the phase engine
// needs beside its turn and A's journals, for which the Machine asks itself. It is asked
// on the turn and before the first grant, it never waits, and it refuses by name. While
// the run has the closure nobody else takes what it found: no other write reaches the
// view or B's phase role, and the disk's room is held back from all that can wait.
//
// It answers for runs of A's own only. O is then A, whose frames are in A's journals, and
// M is B. A cannot see the stream of another origin, so a run with work of one is refused.
//
// No daemon makes one.
type RunGate struct {
	c       RunGateConfig
	disk    *diskRoom
	refused atomic.Pointer[error]
	// tight is the head of the order when the room for phases at B was half full or refused a run, else 0.
	tight atomic.Uint64
	// ctx ends with the roles (Close). Each word of a domain is asked with it.
	ctx context.Context
	end context.CancelFunc
	// open are the questions that a domain has not answered, by its place in c.Domains.
	// Only Enter reads and writes it, under A's stream lock.
	open []*cleanWord
}

// cleanLimit is how long a transaction waits for one domain's word if the config names no
// limit. A domain stopped and drained before the transaction was submitted, so its word is
// a look, not work; and all of A's writes wait behind the stream lock meanwhile.
const cleanLimit = time.Second

// cleanWord is one question to a cache domain. err is its answer once done is closed.
type cleanWord struct {
	done chan struct{}
	err  error
}

// RunGateConfig is what a RunGate asks. All of it but the word of a domain is called under
// A's stream lock and must not wait.
type RunGateConfig struct {
	View *logicalview.Store
	// Machine has written all that B's phase role retains (sequencer.Machine).
	Machine interface {
		RunBytes() int64
		Head() *record.SelectedRef
	}
	// PhaseBytes bounds what B's phase role may hold. Zero is phaseMemory.
	PhaseBytes int64
	// Domains has exactly one entry for each cache domain of the view.
	Domains []RunDomain
	// FirstWait says why nothing may be granted under this authority yet, or nil, as
	// Replication.FirstWriteWait does for a write. It may take no lock. Nil: nothing waits.
	FirstWait func() error
	// Space is the disk of A's journals, or nil if it has no floor, as without the client path.
	Space SpaceSource
	// Limits are the view's, which give the size of an ordinary write (write_floor.go).
	Limits logicalview.Limits
	// CleanLimit is how long a transaction waits for the word of one cache domain. Zero is
	// cleanLimit.
	CleanLimit time.Duration
	// Later says whether a full view will soon have room (publishingView). Nil: it will not.
	Later func() bool
	// StopAt is the last slot that a run may take before all nodes agree on a later start, or 0 (slotsStop). Nil: there is none.
	StopAt func() uint64
	// Snapshot says why a snapshot barrier lets no run begin now, or nil; first is that of a successor (Replication.snapshotStop). Nil: there is no barrier.
	Snapshot func(first bool) error
}

// RunDomain is one cache domain's word before a transaction: Clean is nil only if the
// domain has stopped new dirtying, and holds no dirty data, and stays so until the run
// ends. It stopped and drained before the transaction was submitted.
//
// Clean is asked beside A's stream lock, not under it, with a context that ends with the
// roles. It should return when the context ends, but the gate does not count on that (B2
// of the review of 4d-4d; docs/spec/Transactions/07-one-order-visible-cuts.md, item 8):
// a domain that has not answered in the gate's limit is not clean, and what it says later
// is thrown away. So Clean may be in a call still when the next gate asks it.
//
// A successor's first run waits for it, and until that run is over A refuses every write.
// So nobody can clean a domain then by writing through A: the node whose front end the
// domain is does it alone. The front end stops, and gives up what it did not write, which
// nobody was told is safe. A front end that holds nothing itself, as the NFS one, is clean
// once it stopped; what its guest has comes later, as new writes. A mount whose kernel
// keeps dirty pages must be unmounted there. Clean may not wait for A.
type RunDomain struct {
	Domain logicalview.Domain
	Clean  func(context.Context) error
}

// phaseMemory bounds the frames that B's phase role may retain under one authority. It
// drops them below a start on which all nodes agree, and without starts none, so a closure
// that reaches this then takes no transaction until a new authority.
const phaseMemory = 64 << 20

// NewRunGate checks that every cache domain of the view has its word.
func NewRunGate(c RunGateConfig) (*RunGate, error) {
	if c.View == nil || c.Machine == nil {
		return nil, fmt.Errorf("normalnode: incomplete gate for runs: %w", fsapi.Invalid)
	}
	inventory := c.View.Domains()
	for i, d := range c.Domains {
		if d.Clean == nil || !slices.Contains(inventory, d.Domain) || slices.ContainsFunc(c.Domains[:i], func(x RunDomain) bool { return x.Domain == d.Domain }) {
			return nil, fmt.Errorf("normalnode: a cache domain that the view does not have, twice, or without its word: %w", fsapi.Invalid)
		}
	}
	if len(c.Domains) != len(inventory) {
		return nil, fmt.Errorf("normalnode: a cache domain without its word before a transaction: %w", fsapi.Invalid)
	}
	c.Domains, c.PhaseBytes = slices.Clone(c.Domains), cmp.Or(c.PhaseBytes, phaseMemory)
	g := &RunGate{c: c, disk: newDiskRoom(c.Space, c.Limits), open: make([]*cleanWord, len(c.Domains))}
	g.ctx, g.end = context.WithCancel(context.Background())
	return g, nil
}

// Enter implements origintxn.Gate. It never says false without an error.
func (g *RunGate) Enter(r origintxn.RunRequest) (bool, error) {
	if err := g.enter(r); err != nil {
		err = fmt.Errorf("normalnode: WAITING(run-room): %w", err)
		g.refused.Store(&err)
		return false, err
	}
	g.refused.Store(nil)
	return true, nil
}

func (g *RunGate) enter(r origintxn.RunRequest) error {
	if r.Slots == 0 {
		return nil // it writes nothing
	}
	if g.c.Snapshot != nil {
		if err := g.c.Snapshot(r.First); err != nil {
			return err
		}
	}
	if g.c.FirstWait != nil {
		if err := g.c.FirstWait(); err != nil {
			return fmt.Errorf("%w: %w", err, fsapi.Unavailable)
		}
	}
	if r.Remote {
		return fmt.Errorf("a run with work of another node, whose room A does not see: %w", fsapi.Unsupported)
	}
	if held := g.measure(); held+int64(r.Bytes) > g.c.PhaseBytes {
		g.tighten()
		why := fsapi.NoSpace
		if held > 0 && g.c.Later != nil && g.c.Later() {
			why = fsapi.Unavailable
		}
		return fmt.Errorf("node B holds %d bytes of phases and the run needs %d more: %w", held, r.Bytes, why)
	}
	if err := g.stops(r); err != nil {
		return err
	}
	if r.Transaction {
		err := g.c.View.RoomForTransaction()
		receipts := errors.Is(err, logicalview.ErrReceipts)
		if (receipts || errors.Is(err, logicalview.ErrFull)) && g.c.Later != nil && g.c.Later() {
			return fmt.Errorf("the view has no room yet: %w", fsapi.Unavailable)
		} else if err != nil && !receipts { // with receipts it may still fit
			return fmt.Errorf("the view: %w", err)
		}
		for i := range g.c.Domains {
			if err := g.clean(i); err != nil {
				return err
			}
		}
	}
	return g.disk.holdRun(context.Background(), r.Slots*sequencer.FramesPerSlot, r.Bytes)
}

// stops refuses a run that could end more slots behind the last agreed start than a takeover takes.
// A successor's first run comes before any slot of its authority: there is no head then, and it has to go through, however large it is.
func (g *RunGate) stops(r origintxn.RunRequest) error {
	head := g.c.Machine.Head()
	if g.c.StopAt == nil || head == nil {
		return nil
	}
	at := g.c.StopAt()
	if at == 0 || head.Slot.Serial+uint64(r.Slots) <= at { //nolint:gosec // a count
		return nil
	}
	why := fsapi.NoSpace
	if g.c.Later != nil && g.c.Later() {
		why = fsapi.Unavailable
	}
	return fmt.Errorf("the run needs up to %d slots behind slot %d, and before all nodes agree on a later start slot %d is the last one that a takeover would take: %w", r.Slots, head.Slot.Serial, at, why)
}

// measure is what B may hold of phases. The caller has A's stream lock, here and in tighten.
func (g *RunGate) measure() int64 {
	held := g.c.Machine.RunBytes()
	g.tight.Store(0)
	if held > g.c.PhaseBytes/2 {
		g.tighten()
	}
	return held
}

// tighten asks for a start (CatchUp.crowded).
func (g *RunGate) tighten() {
	if head := g.c.Machine.Head(); head != nil {
		g.tight.Store(head.Slot.Serial)
	}
}

// clean asks domain i for its word and waits for it, for the end of the roles or for the
// limit. Only an answer that came in that time, and that says so, makes the domain clean.
// One that did not answer is not asked again before it has: it is refused at once, so a
// silent domain costs each transaction no more than the first, and has one call at most.
func (g *RunGate) clean(i int) error {
	d := g.c.Domains[i]
	if w := g.open[i]; w != nil {
		select {
		case <-w.done: // late, and about a time before: thrown away, a clean word too
			g.open[i] = nil
		default:
			return fmt.Errorf("cache domain %v has not answered whether it is clean since an earlier transaction asked; it is not taken as clean: %w", d.Domain.ID, fsapi.Unavailable)
		}
	}
	if g.ctx.Err() != nil {
		return fmt.Errorf("the roles of this authority ended: %w", fsapi.Unavailable)
	}
	w := &cleanWord{done: make(chan struct{})}
	go func() {
		defer close(w.done)
		w.err = d.Clean(g.ctx)
	}()
	limit := g.c.CleanLimit
	if limit <= 0 {
		limit = cleanLimit
	}
	t := time.NewTimer(limit)
	defer t.Stop()
	select {
	case <-w.done:
		if w.err != nil {
			return fmt.Errorf("cache domain %v is not clean; the node of its front end must stop it and give up what it did not write, or unmount it, and write nothing through A for that: %w", d.Domain.ID, w.err)
		}
		return nil
	case <-g.ctx.Done():
		g.open[i] = w
		return fmt.Errorf("cache domain %v did not answer whether it is clean before the roles of this authority ended: %w", d.Domain.ID, fsapi.Unavailable)
	case <-t.C:
		g.open[i] = w
		return fmt.Errorf("cache domain %v did not answer in %v whether it is clean; it is not taken as clean, and what it says later does not count. The node of its front end must make it answer: %w", d.Domain.ID, limit, fsapi.Unavailable)
	}
}

// Close ends the gate with the roles: a transaction that waits for a domain's word is
// refused, and none is asked any more. It takes no lock, so the release of the roles calls
// it before it waits for A's stream lock, which that transaction has.
func (g *RunGate) Close() { g.end() }

// Leave implements origintxn.Gate.
func (g *RunGate) Leave(origintxn.RunRequest) { g.disk.dropRun() }

// Refused says by name why the last run that asked was refused, or nil. It takes no lock.
func (g *RunGate) Refused() error {
	if err := g.refused.Load(); err != nil {
		return *err
	}
	return nil
}
