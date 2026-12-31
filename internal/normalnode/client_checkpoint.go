package normalnode

// The checkpoint producer beside the client path (task 9d5, slice 6b;
// docs/design/Core-client-io.md). It is the producer of checkpoint.go with
// another capture. That one closes a gate, and a client would see BUSY. This one
// refuses nobody: A's memory changes only under its stream lock, so one look at
// it between two slots gives a whole cut. Everything that reads or writes a disk
// comes after that look, outside the lock.
//
// It archives nothing and gives out no lease, so nothing is trimmed because of it, and no
// start reads what it wrote. With the key all_origin_retirement a pass ends with A's view
// giving up the claims that the checkpoint holds (client_retire.go).

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	ckpt "git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
)

// ClientCheckpoints configures the producer. It needs the promise floor and a
// running catch-up (StartCatchUp), which holds A's copies.
//
// Space asks for the free space of the file system that holds the journals and Backend: below
// the archive's limit no checkpoint is written (archive_room.go).
// Backend holds closurestore's directory. It must not share a lock with the
// journals' backend: vfs.OS holds one over each rename and directory sync, and a
// slow one here would stop A's next append. Interval spaces the looks (zero: one
// minute) and Slots is how many new slots make a checkpoint due (zero: 16).
// Report, if set, gets the end of every pass, nil for a good one, and before that
// what a pass finds damaged and that it takes longer than Late (zero: 30 s); it
// must not block.
type ClientCheckpoints struct {
	Backend  closurestore.Backend
	Space    SpaceSource
	Interval time.Duration
	Slots    uint64
	Late     time.Duration
	Report   func(error)
}

const (
	defaultClientCheckpointSlots = 16
	// clientCutWait bounds how long one pass waits for a moment between two
	// slots, and cutPoll spaces its own looks. No client waits for either.
	clientCutWait = 2 * time.Second
	cutPoll       = 5 * time.Millisecond
	// clientCopyWait is several delivery passes (awaitCopies).
	clientCopyWait = 10 * time.Second
	// checkpointBackoff limits the pause after failures to 2^6 intervals.
	checkpointBackoff = 6
	// keptLimit is how many passes in a row may keep the claims before that counts as a
	// failure (keptAgain): with the daemon's interval about five minutes.
	keptLimit = 5
)

var (
	errCutSlotOpen = errors.New("a slot is under way")
	errCutRuns     = fmt.Errorf("the closure had transaction slots, which no checkpoint can carry yet: %w", fsapi.Unsupported)
	errCutHandle   = fmt.Errorf("a read is under way: %w", fsapi.Busy)
	errLedger      = errors.New("normalnode: the claims do not name every slot up to the cut exactly once")
	errPromised    = errors.New("normalnode: a promise was made in this lineage, and its frame is not known here")
)

func (n *Node) startClientCheckpoints(c ReplicationConfig) error {
	if c.Promises == nil || c.Checkpoints != nil {
		return errors.New("the checkpoint producer beside clients needs the promise floor and excludes the gated one")
	}
	o := *c.Client.Checkpoints
	p, err := newClientCheckpointer(n.repl, o, func(context.Context, record.NormalAuthority) ([]CheckpointStream, error) {
		if catchUp := n.catchUp.Load(); catchUp != nil {
			return catchUp.inventory()
		}
		return nil, fmt.Errorf("%w: no catch-up runs", ErrNotReady)
	}, n.unpromised)
	if err != nil {
		return err
	}
	n.checkpoints = p
	n.services = append(n.services, p)
	go p.runBeside(p.ctx, o.Report)
	return nil
}

// newClientCheckpointer builds the producer without its goroutine. streams and
// promised are CheckpointOptions.Streams and Promise.
func newClientCheckpointer(r *Replication, o ClientCheckpoints, streams func(context.Context, record.NormalAuthority) ([]CheckpointStream, error),
	promised func(context.Context, record.NormalAuthority) (*record.NormalRef, error)) (*checkpointer, error) {
	if r.roles == nil || o.Backend == nil || o.Space == nil || o.Interval < 0 || o.Late < 0 {
		return nil, errors.New("invalid configuration of the checkpoint producer beside clients")
	}
	if o.Interval == 0 {
		o.Interval = defaultCheckpointInterval
	}
	if o.Slots == 0 {
		o.Slots = defaultClientCheckpointSlots
	}
	if o.Late == 0 {
		o.Late = clientPassLimit
	}
	p := &checkpointer{o: CheckpointOptions{Backend: o.Backend, Space: o.Space, Streams: streams, Promise: promised, Interval: o.Interval, Drain: clientCutWait},
		r: r, slots: o.Slots, copyWait: clientCopyWait, limit: o.Late, done: make(chan struct{})}
	p.turn = p.besideClients
	p.ctx, p.cancel = context.WithCancel(context.Background())
	r.roles.producer.Store(p)
	return p, nil
}

// besideClients is one turn. A good one after which nothing is left to try has done all that
// it can for the view as it was when it began (roleState.makesRoom).
func (p *checkpointer) besideClients(ctx context.Context) error {
	if p.setHolds() { // the gate closed since the loop looked
		p.owes.Store(true)
		return errCheckpointIdle // CURRENT stays the checkpoint of the set until its release. It looked at nothing: a view that is full then gets room later
	}
	newest, _ := p.unproven()
	p.kept = nil
	err := p.beside(ctx)
	if p.kept != nil {
		return p.keptAgain(newest)
	}
	if err == nil || errors.Is(err, errCheckpointIdle) {
		p.mu.Lock()
		p.looked = newest
		p.mu.Unlock()
	}
	return err
}

// keptAgain ends a pass that did what it should and whose turn kept the claims. Usually a
// copy is a moment behind, and the next pass makes room. But the reason may stay: the frame
// that a copy lacks may be on a node that never comes back. So after keptLimit such passes
// over the same newest slot, which a full view does not leave, the pass counts as failed: a
// full view says NoSpace instead of "later", and log and status say why. The next passes
// go on trying, and one that takes the claims ends it: then only a new slot leaves claims.
func (p *checkpointer) keptAgain(newest uint64) error {
	if newest != p.keptAt {
		p.keptAt, p.keptPasses = newest, 0
	}
	if p.keptPasses++; p.keptPasses < keptLimit {
		return nil
	}
	return fmt.Errorf("%d passes or more over slot %d: %w", keptLimit, newest, p.kept)
}

// beside is that turn. A node that is not A has nothing to do. A turn publishes what
// is due, or reads the current checkpoint and the streams once more if only claims are left
// over from an earlier turn; then the view retires.
func (p *checkpointer) beside(ctx context.Context) error {
	p.back = freshRead{}
	a, hash, generation, ok := p.r.installedAt()
	if !ok || a.Sequencer != p.r.local {
		return errCheckpointIdle
	}
	cl, err := p.r.roles.closureFor(hash)
	if err != nil {
		return err
	}
	if p.contradiction != nil {
		return p.contradiction
	}
	p.decoded.Pass()
	defer p.decoded.Hold(nil) // between two passes only answerBytes is counted
	if p.store != nil {
		p.store.NextPass()
	}
	release, err := p.reservePass(a, cl)
	if err != nil {
		return err
	}
	defer release()
	due, left, err := p.due(ctx, a, generation, cl)
	if err != nil {
		return err
	}
	if !due && !left {
		return errCheckpointIdle
	}
	e, err := p.gather(ctx, a, generation)
	if err != nil {
		return err
	}
	if due {
		err = p.publishBeside(ctx, a, cl, e)
	} else {
		err = e.readAgain(ctx, cl)
	}
	if err != nil {
		return err
	}
	return p.retire(ctx, generation, e.leave)
}

// publishBeside publishes a checkpoint of the newest slot and proves it. Below the archive's
// limit it writes none: then a view that retires claims fills up, and A refuses writes.
func (p *checkpointer) publishBeside(ctx context.Context, a record.NormalAuthority, cl *closure, e *checkpointEvidence) error {
	if err := p.askRoom(ctx, 0); err != nil {
		return err
	}
	cut, err := p.awaitCut(ctx, a, cl)
	if err != nil {
		return err
	}
	_, err = barrier.ClosureCapturer{Publish: e.Publish, View: func(ctx context.Context, _ record.UUID) (ckpt.View, ckpt.Meta, error) {
		e.leave = p.leaving(cl, cut.Cut)
		return e.captureBeside(ctx, cut)
	}}.Capture(ctx, a.Closure)
	if err != nil {
		return err
	}
	return p.prove(ctx, a, e.store)
}

// due reports whether A published enough since the current checkpoint, or
// anything if that one cannot be read back. Before the first one is due nothing
// touches the disk.
//
// left says that the view still has claims that the current checkpoint holds, whether
// another one is due or not (Z1). If none is due the current one is proven in this very
// pass, and healed before if it is damaged: a retirement rests on nothing older, and what
// it takes away can heal nothing any more.
func (p *checkpointer) due(ctx context.Context, a record.NormalAuthority, generation uint64, cl *closure) (due, left bool, err error) {
	k, ok := cl.published.Newest()
	enough := p.dueAfter(cl)
	if !ok || k.Slot.Serial < enough {
		return false, false, nil
	}
	if err := p.r.SnapshotCurrent(generation); err != nil {
		return false, false, err // a closed authority writes nothing
	}
	store, err := p.open(ctx, a)
	if err != nil {
		return false, false, err
	}
	current, ok, err := store.Current()
	if err != nil || !ok || current.Manifest.Authority != cl.hash {
		return true, false, err // another authority's: gather refuses it, or the first of this one follows it
	}
	serial := current.Manifest.Cut.Slot.Serial
	due, left = k.Slot.Serial >= serial+enough, p.leaving(cl, current.Manifest.Cut) != nil
	if !p.proven(current.Digest) || left && !due {
		err := p.prove(ctx, a, store)
		if errors.Is(err, errRetirementKey) || errors.Is(err, errNamelessKey) {
			return false, false, err
		}
		if err != nil {
			err = p.heal(ctx, a, cl, store, err)
		}
		if err != nil {
			due, err = p.replaces(ctx, serial, k.Slot.Serial, err)
			return due, false, err
		}
	}
	return due, left, nil
}

// clientCut is what a capture takes from A's memory, all of one moment: the
// newest published cut, the durable coverage behind it, the end of A's own stream
// and the view's state.
type clientCut struct {
	SnapshotCut
	next  uint64
	state logicalview.RecoveryState
}

// cutWish is a capture that waits for a cut. Only the holder of the stream lock
// sends on taken, which has room for one.
type cutWish struct {
	authority record.NormalAuthority
	taken     chan clientCut
}

// offerCut gives a waiting capture its cut. pump calls it between two slots,
// under the stream lock: behind a full queue the next slot opens in the same
// step, so the capture's own looks would never find that moment.
func (c *closure) offerCut(ctx context.Context) {
	if w := c.wish.Load(); w != nil {
		_ = w.take(ctx, c) // the capture asks why itself
	}
}

// take takes the cut if A is between two slots. It runs inside serial.Sequence
// and copies memory only, at most the view's own bounds.
func (w *cutWish) take(ctx context.Context, c *closure) error {
	if len(w.taken) > 0 {
		return nil
	}
	if !c.machine.Between() {
		return errCutSlotOpen
	}
	if c.gaveRun() {
		return errCutRuns
	}
	k, ok := c.published.Newest()
	if !ok {
		return errCheckpointIdle
	}
	state, err := c.view.CheckpointState(ctx, k)
	if err != nil {
		return err
	}
	if len(state.Handles) > 0 {
		return errCutHandle // it ends with the read; a checkpoint would keep it for ever
	}
	w.taken <- clientCut{SnapshotCut: SnapshotCut{Authority: w.authority, Cut: k, Own: ckpt.Stream{Stream: c.serial.Stream()}, Covered: c.machine.Coverage()},
		next: c.serial.Next(), state: state}
	return nil
}

// awaitCut waits for a cut, for at most clientCutWait: a holder that keeps its
// slot leaves none. Clients go on meanwhile.
func (p *checkpointer) awaitCut(ctx context.Context, a record.NormalAuthority, cl *closure) (clientCut, error) {
	w := &cutWish{authority: a, taken: make(chan clientCut, 1)}
	cl.wish.Store(w)
	defer cl.wish.Store(nil)
	end := time.Now().Add(p.o.Drain)
	for {
		err := cl.serial.Sequence(ctx, func(ctx context.Context) error { return w.take(ctx, cl) })
		if err == nil {
			return <-w.taken, nil // of this look, or of pump before it
		}
		if errors.Is(err, ErrGateStopped) {
			return clientCut{}, err // no moment comes any more
		}
		if !time.Now().Before(end) {
			return clientCut{}, fmt.Errorf("normalnode: no moment between two slots within %v: %w", p.o.Drain, err)
		}
		select {
		case <-ctx.Done():
			return clientCut{}, ctx.Err()
		case <-time.After(cutPoll):
		}
	}
}

// captureBeside reads the streams behind cut and names the artifacts. A's frames
// below the cut's end, and a copy's, never change. No frame is kept that the manifest
// does not need.
func (e *checkpointEvidence) captureBeside(ctx context.Context, cut clientCut) (view ckpt.View, meta ckpt.Meta, err error) {
	if e.p.ranged() {
		err = e.newClaims(ctx, cut.state, cut.Cut)
	} else {
		e.state, err = e.wholeLedger(ctx, cut.state, cut.Cut)
	}
	if err != nil {
		return view, meta, err
	}
	if err := e.awaitCopies(ctx, cut.Covered); err != nil {
		return view, meta, err
	}
	var others []ckpt.Stream
	if others, cut.Own, err = e.readStreams(ctx, e.reader(cut), cut.next); err != nil {
		return view, meta, err
	}
	if view, err = cut.View(others); err != nil {
		return view, meta, err
	}
	meta, err = e.Meta(ctx, view)
	return view, meta, err
}

// awaitCopies waits until A's disk holds what the cut rests on. A write is
// acknowledged from its origin's disk and A's memory; the copy on A's disk
// follows with the next delivery. A checkpoint of what only A's memory holds
// would name frames that A cannot show after a restart. After copyWait the
// capture is given up (SnapshotCut.View names the stream).
func (e *checkpointEvidence) awaitCopies(ctx context.Context, covered []record.SourceCoverage) error {
	behind := func() bool {
		return slices.ContainsFunc(e.others, func(s CheckpointStream) bool {
			instances, end := s.Source.Instances(), uint64(0)
			if n := len(instances); n > 0 {
				end = instances[n-1].Last
			}
			return slices.ContainsFunc(covered, func(c record.SourceCoverage) bool { return c.Stream == s.Stream && c.Through > end })
		})
	}
	for end := time.Now().Add(e.p.copyWait); behind() && time.Now().Before(end); {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(cutPoll):
		}
	}
	return nil
}

// wholeLedger returns state with exactly one resolved claim for each slot from 1
// to k. A retirement takes claims out of the view and keeps only their IDs; those
// are carried over from the current checkpoint. A slot that neither has refuses
// the checkpoint: whoever retired it had no proof of it. This is version 1; newClaims does
// the same for version 2.
func (e *checkpointEvidence) wholeLedger(ctx context.Context, state logicalview.RecoveryState, k record.SelectedRef) (logicalview.RecoveryState, error) {
	claims, err := claimsUpTo(state.Claims, k)
	if err != nil {
		return state, err
	}
	if uint64(len(claims)) < k.Slot.Serial {
		if err := e.carryRetired(ctx, claims, state.Identities, k.Slot); err != nil {
			return state, err
		}
	}
	if err := everySlot(claims, 1, k); err != nil {
		return state, err
	}
	state.Claims = state.Claims[:0:0]
	for _, c := range claims {
		state.Claims = append(state.Claims, c)
	}
	slices.SortFunc(state.Claims, func(a, b logicalview.Claim) int { return bytes.Compare(a.Stage.Claim[:], b.Stage.Claim[:]) })
	return state, nil
}

// claimsUpTo returns the claims of a view by slot. Each must be resolved, of a slot up to k,
// and there once.
func claimsUpTo(all []logicalview.Claim, k record.SelectedRef) (map[uint64]logicalview.Claim, error) {
	claims := map[uint64]logicalview.Claim{}
	for _, c := range all {
		slot := c.Stage.Slot
		if _, twice := claims[slot.Serial]; twice || !resolvedUpTo(c, k.Slot) {
			return nil, fmt.Errorf("%w: slot %d is in doubt, above the cut or there twice", errLedger, slot.Serial)
		}
		claims[slot.Serial] = c
	}
	return claims, nil
}

// everySlot wants a claim for each slot from first to k, the last one for k's very cut.
func everySlot(claims map[uint64]logicalview.Claim, first uint64, k record.SelectedRef) error {
	for serial := first; serial <= k.Slot.Serial; serial++ {
		if _, ok := claims[serial]; !ok {
			return fmt.Errorf("%w: slot %d is missing", errLedger, serial)
		}
	}
	if claims[k.Slot.Serial].Evidence.Selected != k {
		return fmt.Errorf("%w: the last claim is of another cut", errLedger)
	}
	return nil
}

// claimRetired is the identity state of a retired claim (logicalview.Retire).
const claimRetired = 3

// carryRetired adds the current checkpoint's claims that the view retired.
func (e *checkpointEvidence) carryRetired(ctx context.Context, claims map[uint64]logicalview.Claim, ids []logicalview.RecoveryIdentity, k record.OrderedSlot) error {
	if e.current == nil {
		return nil // the caller names the first one that is missing
	}
	raw, err := e.store.Get(ctx, e.current.Manifest.Baseline)
	if err != nil {
		return err
	}
	before, err := baseline.Decode(e.current.Manifest, raw)
	if err != nil {
		return err
	}
	return carry(claims, before.State.Claims, ids, k)
}

// carry adds to claims those of before that the view retired, as ids says.
func carry(claims map[uint64]logicalview.Claim, before []logicalview.Claim, ids []logicalview.RecoveryIdentity, k record.OrderedSlot) error {
	retired := map[fsapi.UUID]bool{}
	for _, id := range ids {
		retired[id.ID] = id.State == claimRetired
	}
	for _, c := range before {
		serial := c.Stage.Slot.Serial
		if now, ok := claims[serial]; ok {
			if now.Stage.Claim != c.Stage.Claim {
				return fmt.Errorf("%w: slot %d has another claim than in the checkpoint before", errLedger, serial)
			}
			continue
		}
		if retired[c.Stage.Claim] && resolvedUpTo(c, k) {
			claims[serial] = c
		}
	}
	return nil
}

// resolvedUpTo reports whether c is the selected and published claim of a slot of
// k's lineage, at or below k.
func resolvedUpTo(c logicalview.Claim, k record.OrderedSlot) bool {
	s := c.Stage.Slot
	return c.Evidence != nil && c.Evidence.Selected.Slot == s && s.Authority == k.Authority && s.Sequencer == k.Sequencer && s.Serial >= 1 && s.Serial <= k.Serial
}

// unpromised is CheckpointOptions.Promise of a node that cannot name a promise's
// frame: nil without one, else a refusal. Only a transition makes a promise. The promise that a came of closes nothing of a. It is no
// frame of any journal, and the authority itself names its attempt.
func (n *Node) unpromised(_ context.Context, a record.NormalAuthority) (*record.NormalRef, error) {
	for _, v := range a.Volumes {
		floor, err := n.promises.Floor(promise.Lineage{Cluster: a.Cluster, Generation: a.RecoveryGeneration, Volume: v.Volume})
		if err != nil {
			return nil, err
		}
		if floor.Promise == nil {
			continue
		}
		hash, err := record.NormalAuthorityHash(a)
		if err != nil {
			return nil, err
		}
		if n.repl == nil || n.repl.roles.succeeds(hash) == nil || floor.Promise.PredecessorAuthority == hash || n.promises.Closed(a) != nil {
			return nil, errPromised
		}
	}
	return nil, nil
}
