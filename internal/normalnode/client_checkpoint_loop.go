package normalnode

// The loop of the checkpoint producer beside the clients, and the proof of what it
// published (task 9d5, slice 6c0; docs/design/Core-client-retirement.md). A later
// slice lets A's view forget what a checkpoint holds. For that a checkpoint must be
// readable and not only published, the loop must not sleep while the view fills up,
// and a pass that hangs must be heard of.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	ckpt "git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/journal/record"
)

const (
	// clientPassLimit is well above what a pass waits by itself (clientCutWait and
	// clientCopyWait): one that takes longer hangs on something else.
	clientPassLimit = 30 * time.Second
	// roomPoll spaces the looks at A's memory during a pause.
	roomPoll = time.Second
	// roomRetry is the pause after a failed disk while the view's room is low.
	roomRetry = 2 * time.Second
	// lateAgain spaces the reports of one pass that goes on hanging.
	lateAgain = time.Hour
)

var (
	errPassLate  = errors.New("normalnode: the checkpoint pass still runs, probably on a disk that does not answer")
	errNotProven = errors.New("normalnode: the current checkpoint cannot be read back")

	// ErrCheckpointLate is what ClientCheckpoints.Report gets of a pass that hangs:
	// once for each such pass, and again every hour that it lasts.
	ErrCheckpointLate = errPassLate
	// ErrCheckpointHealing is what it gets for each damaged file before it is replaced.
	ErrCheckpointHealing = closurestore.ErrHealing
)

// runBeside is the loop. A failure that began to write doubles the pause: each such
// try may leave a file that no checkpoint names, and nothing deletes one yet. Any
// other failure, such as a slot under way or a copy that is behind, left nothing
// and is over as soon as its cause is, so it keeps the plain interval.
func (p *checkpointer) runBeside(ctx context.Context, report func(error)) {
	defer close(p.done)
	p.report = report
	for failures := 0; p.rest(ctx, p.o.Interval<<min(failures, checkpointBackoff)); {
		err := p.timed(ctx)
		if errors.Is(err, errReturning) {
			failures, p.diskFailed = 0, false
			continue
		}
		p.diskFailed = err != nil && (p.began || errors.Is(err, errNotProven))
		if ctx.Err() != nil {
			return // stopped, which is no failure
		}
		if failures++; err == nil || !p.began {
			failures = 0
		}
	}
}

// rest waits for pause, or until the view's room runs low; false once ctx ended.
// While it is low a failed disk is tried again after roomRetry: a full view makes
// no new slot that would ask for it, and refuses every write until the disk works.
// Other failures keep the interval. A pass that waits for a copy holds the
// authority lease meanwhile, and in a quick row they would keep retention out.
// While a snapshot set holds the gate no turn begins, however long the pause was. The
// first one comes right behind its release: the set proved a checkpoint and retired nothing.
func (p *checkpointer) rest(ctx context.Context, pause time.Duration) bool {
	start := time.Now()
	for end := start.Add(pause); ; {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(max(0, min(time.Until(end), roomPoll))):
		}
		if p.setHolds() {
			p.owes.Store(true)
			end = time.Now().Add(roomPoll) // the next look
			continue
		}
		if p.owes.Swap(false) {
			return ctx.Err() == nil
		}
		if !time.Now().Before(end) || p.roomLow() {
			return ctx.Err() == nil
		}
		if _, low := p.unproven(); low && p.diskFailed && time.Since(start) >= roomRetry {
			return ctx.Err() == nil
		}
	}
}

// setHolds reports whether a snapshot barrier holds the gate.
func (p *checkpointer) setHolds() bool {
	return p.r.snapshot != nil && p.r.snapshot.held(holdBarrier)
}

// unproven returns A's newest published slot, and whether it is at least twice the
// slots that make a checkpoint due above the last proven one. The view keeps all of
// them, so its room depends on the next checkpoint, whatever failed before.
func (p *checkpointer) unproven() (serial uint64, low bool) {
	a, hash, _, ok := p.r.installedAt()
	if !ok || a.Sequencer != p.r.local {
		return 0, false
	}
	cl, err := p.r.roles.closureFor(hash)
	if err != nil {
		return 0, false
	}
	k, _ := cl.published.Newest()
	p.mu.Lock()
	defer p.mu.Unlock()
	proven := p.obs.ProvenCut
	if p.unretired {
		proven = p.before
	}
	return k.Slot.Serial, k.Slot.Serial >= proven+2*p.slots
}

// roomLow says once for each newest slot that the room is low.
func (p *checkpointer) roomLow() bool {
	serial, low := p.unproven()
	p.mu.Lock()
	defer p.mu.Unlock()
	if !low || serial == p.pressed {
		return false
	}
	p.pressed = serial
	return true
}

// timed runs one pass and reports its end. One that is still running after
// p.limit is reported then as well, and each lateAgain after it: a pass on a disk
// that hangs has no end.
func (p *checkpointer) timed(ctx context.Context) error {
	p.mu.Lock()
	p.obs.Since = time.Now()
	returns := p.returns
	p.mu.Unlock()
	ended := make(chan struct{})
	defer close(ended)
	go p.watch(ended)
	err := p.pass(ctx)
	// Under telling, so that no late report follows that of the end.
	p.telling.Lock()
	defer p.telling.Unlock()
	p.mu.Lock()
	p.obs.Since = time.Time{}
	p.mu.Unlock()
	if ctx.Err() == nil {
		p.passed(err, returns)
		p.tell(err)
	}
	return err
}

// watch reports the pass under way as late until ended is closed.
func (p *checkpointer) watch(ended <-chan struct{}) {
	for wait := p.limit; ; wait = lateAgain {
		select {
		case <-ended:
			return
		case <-time.After(wait):
		}
		if !p.tellLate() {
			return
		}
	}
}

// tellLate reports the pass as late unless it ended meanwhile.
func (p *checkpointer) tellLate() bool {
	p.telling.Lock()
	defer p.telling.Unlock()
	p.mu.Lock()
	running := !p.obs.Since.IsZero()
	if running {
		p.obs.Err = errPassLate
	}
	p.mu.Unlock()
	if running {
		p.tell(errPassLate)
	}
	return running
}

func (p *checkpointer) tell(err error) {
	if p.report != nil {
		p.report(err)
	}
}

// prove reads the store's current checkpoint back from the disk as a reader would
// (readBaseline). Opening a store compares sizes only. Claim artifacts that this pass
// has read already are not read a second time: that is all but the new one, which is read
// here, after it was written. What the observation calls
// current comes from here too: after an uncertain rename the store knows better than
// the count of publications. The caller holds the authority lease.
func (p *checkpointer) prove(ctx context.Context, a record.NormalAuthority, store *closurestore.Store) error {
	p.back = freshRead{}
	current, ok, err := store.Current()
	if err != nil || !ok {
		return err
	}
	p.mu.Lock()
	p.obs.Current, p.obs.Proven, p.obs.ProvenCut = current.Digest, record.Hash{}, 0
	p.mu.Unlock()
	serial := current.Manifest.Cut.Slot.Serial
	b, err := readBaseline(ctx, a, store, current.Digest, &p.decoded)
	if err == nil || b.Ranged() { // also with a damaged claim artifact
		if err := p.understands(b); err != nil {
			return err
		}
	}
	if b.Ranged() {
		p.list = claimList{of: current.Digest, cut: b.Cut, ranges: b.Ranges}
	}
	if err == nil {
		err = store.Point(ctx) // last: a damaged pointer is written only to what is proven
	}
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err() // a stop, or another authority: no damage
		}
		return fmt.Errorf("%w, at slot %d: %w", errNotProven, serial, err)
	}
	if p.ranged() && b.Ranged() {
		if p.back, err = newFreshRead(current, b); err != nil {
			return err
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.obs.Proven, p.obs.ProvenCut = current.Digest, serial
	return nil
}

// readBack reads all of the current checkpoint d from the disk (readBaseline). The
// pointer comes last: d is known here from memory, and a later lifetime knows it from
// there alone.
func readBack(ctx context.Context, a record.NormalAuthority, store *closurestore.Store, d record.Hash) error {
	if _, err := readBaseline(ctx, a, store, d, &baseline.Decoded{}); err != nil {
		return err
	}
	return store.Named(ctx)
}

// readBaseline reads the manifest d, that of its predecessor and every byte of its
// baseline and of its claim artifacts from the disk, and verifies them. A manifest can
// only be verified beside its predecessor's: one that follows a damaged manifest is not
// proven either, but the one after it is. With an error for a claim artifact the baseline
// itself, which is whole, comes too.
func readBaseline(ctx context.Context, a record.NormalAuthority, store *closurestore.Store, d record.Hash, known *baseline.Decoded) (b baseline.Baseline, err error) {
	c, err := store.Checkpoint(ctx, d)
	if err != nil {
		return b, err
	}
	in := ckpt.Inputs{Authority: a}
	if before := c.Manifest.Predecessor; before != nil {
		p, err := store.Checkpoint(ctx, *before)
		if err != nil {
			return b, fmt.Errorf("the one before it: %w", err)
		}
		in.Predecessor = &p.Manifest
	}
	m, err := ckpt.VerifyObject(c.Object, d, in)
	if err != nil {
		return b, err
	}
	return readContent(ctx, store, m, known)
}

// readContent reads and verifies what m names: the baseline and its claim artifacts. known
// has those that were decoded before: of them the bytes are read and hashed, once in a pass.
func readContent(ctx context.Context, store *closurestore.Store, m record.ClosureCheckpoint, known *baseline.Decoded) (b baseline.Baseline, err error) {
	raw, err := store.Get(ctx, m.Baseline)
	if err != nil {
		return b, err
	}
	if b, err = baseline.Decode(m, raw); err != nil || !b.Ranged() {
		return b, err
	}
	return b, b.ClaimsFrom(store.Get).CheckClaims(ctx, known)
}

// proven reports whether prove succeeded for d in this lifetime.
func (p *checkpointer) proven(d record.Hash) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.obs.Proven == d
}

// disprove takes the proof of the current checkpoint d back, which was whole in this
// lifetime and is not any more, and tells it. Nobody may rest on it from now on.
func (p *checkpointer) disprove(d record.Hash, serial uint64, damage error) {
	p.mu.Lock()
	was := p.obs.Proven == d
	if was {
		p.obs.Proven, p.obs.ProvenCut = record.Hash{}, 0
	}
	p.mu.Unlock()
	if !was {
		return // the proof failed before, and that was told
	}
	p.telling.Lock()
	defer p.telling.Unlock()
	p.tell(fmt.Errorf("%w any more, at slot %d: %w", errNotProven, serial, damage))
}

// replaces decides about a current checkpoint at serial that could not be read
// back. A's view still has every claim, so the next checkpoint is whole without
// it: any newer slot makes one due. Without one the damage itself is the
// failure of the pass.
func (p *checkpointer) replaces(ctx context.Context, serial, newest uint64, damage error) (bool, error) {
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if newest <= serial {
		return false, damage
	}
	p.telling.Lock()
	defer p.telling.Unlock()
	p.tell(fmt.Errorf("%w; a checkpoint at slot %d is to replace it", damage, newest))
	return true, nil
}
