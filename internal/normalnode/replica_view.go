package normalnode

// The committed view of the volume at one slot, rebuilt from the disk of this
// node alone, so that an inspection can say what this replica has
// (docs/design/Lab-mount.md, "The view of a replica at one slot"). It starts from the empty volume that every node can make
// for itself and repeats every write from slot 1 on. So it needs all journals
// from their first frame: no checkpoint, no trim, no resync. For a node that
// has a checkpoint there is rebuildReplica.
//
// Only one fact is not from this disk: that A published the slot. A copied
// journal shows what A selected, and only A's word says what it published.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"sync"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/ctxlock"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/replication/verify"
	"git.buetow.org/homelabfs/internal/storage"
)

// errViewBehind: A, asked just now, does not show the slot yet.
var errViewBehind = errors.New("normalnode: A has not published this slot as far as it told this node")

// errViewStart: the history that this node holds does not begin with the empty
// volume, or is of a kind that replicaView does not repeat.
var errViewStart = fmt.Errorf("normalnode: no rebuild from the empty volume: %w", fsapi.Unsupported)

// viewRuns lets one rebuild run at a time, with a budget for one view. The
// budget is that of the store too: while a store that replicaView returned is
// open, the next rebuild is refused with NoSpace.
type viewRuns struct {
	turn   sync.Mutex // held by the rebuild, taken with its context; guards the two below
	budget *admission.Budget
	// told is A's word that the last rebuild took. It holds as long as the
	// authority. A node that writes hears of each new cut before the copies
	// have its frames, so a retry must not go after a newer word each time.
	told *record.SelectedRef

	mu      sync.Mutex // guards running
	running *resyncRun
}

// begin registers the rebuild, which runs until end.
func (v *viewRuns) begin(ctx context.Context) (_ context.Context, end func()) {
	ctx, cancel := context.WithCancel(ctx)
	run := &resyncRun{cancel: cancel, done: make(chan struct{})}
	v.mu.Lock()
	v.running = run
	v.mu.Unlock()
	return ctx, func() {
		cancel()
		v.mu.Lock()
		v.running = nil
		v.mu.Unlock()
		close(run.done)
	}
}

// stop ends the rebuild that runs and waits for it: for one frame or one step
// of the replay at most.
func (v *viewRuns) stop() {
	v.mu.Lock()
	run := v.running
	v.mu.Unlock()
	if run != nil {
		run.cancel()
		<-run.done
	}
}

// viewBudgetFor is the budget of the rebuild: room for exactly one view of one
// volume with the limits of this node's roles, and no more in any class. With
// the limits of the lab, 64 writes and 64 KiB, that is 14 MiB for the view and
// 50 MiB for its recovery, which every view reserves. Nothing of a view that
// serves is in it.
func viewBudgetFor(l logicalview.Limits) (*admission.Budget, error) { return l.PrivateBudget() }

// viewTrust is the trust delegate of a rebuilt view: it may begin and be read.
// The evidence of each write is for verify and never comes here. That the
// baseline is the right one is checked with each grant, which names it.
type viewTrust struct{}

func (viewTrust) Check(ctx context.Context, c logicalview.Check) error {
	if (c.Phase == logicalview.Baseline || c.Phase == logicalview.ReadObservation) && len(c.Domains) == 0 {
		return ctx.Err()
	}
	return fmt.Errorf("normalnode: a rebuilt view allows no phase %d: %w", c.Phase, fsapi.Unsupported)
}

// replicaView rebuilds the volume's view at exactly slot from this node's own disk:
// its copies of the other nodes' journals and its own journal. It returns the
// view and the certificate of slot. The caller closes the view.
//
// It runs on every node of the volume, on A too. It changes nothing on the
// disk and holds no lock while it reads, so frames keep arriving. A second call
// waits for the first one, as long as ctx. A new authority ends it with
// ErrNotReady. A slot that A did not publish yet is errViewBehind. A frame
// that is not here, or not yet, is fsapi.Unavailable.
func (c *CatchUp) replicaView(ctx context.Context, slot uint64) (*logicalview.Store, record.SelectedRef, error) {
	if slot == 0 {
		return nil, record.SelectedRef{}, fmt.Errorf("normalnode: slots begin with 1: %w", fsapi.Invalid)
	}
	if err := ctxlock.Lock(ctx, &c.views.turn); err != nil {
		return nil, record.SelectedRef{}, err
	}
	defer c.views.turn.Unlock()
	run, end := c.views.begin(ctx)
	defer end()
	// Only now, so that the end of this round finds the rebuild.
	r, err := c.newViewRun(run)
	var s *logicalview.Store
	var cut record.SelectedRef
	if err == nil {
		s, cut, err = r.rebuild(run, slot)
	}
	if err != nil && ctx.Err() == nil && run.Err() != nil {
		err = fmt.Errorf("%w: the authority or this service ended during the rebuild: %w", ErrNotReady, err)
	}
	return s, cut, err
}

// viewRun is one rebuild under one install.
type viewRun struct {
	c     *CatchUp
	round *catchUpRound
	cfg   *RoleConfig
	a     record.NormalAuthority
	hash  record.Hash
}

func (c *CatchUp) newViewRun(ctx context.Context) (*viewRun, error) {
	a, hash, generation, ok := c.repl.installedAt()
	round := c.current()
	switch {
	case !ok || round == nil || round.generation != generation:
		return nil, fmt.Errorf("%w: no catch-up round runs under this install", ErrNotReady)
	case round.receiver == nil || round.own == nil:
		return nil, fmt.Errorf("%w: this node keeps no copies of the volume", ErrNotReady)
	case len(a.Volumes) != 1:
		return nil, fmt.Errorf("%w: %d volumes", errViewStart, len(a.Volumes))
	case c.repl.roles == nil || c.repl.roles.cfg.runs != nil:
		return nil, fmt.Errorf("%w: transactions and phase slots may be among the writes", errViewStart)
	}
	if err := nextview.CheckStated(a, c.repl.roles.cfg.NamelessEnd); err != nil {
		return nil, fmt.Errorf("%w: %w", errViewStart, err)
	}
	r := &viewRun{c: c, round: round, cfg: &c.repl.roles.cfg, a: a, hash: hash}
	return r, r.fitDisk(ctx)
}

// holds says that the install of the rebuild is still the present one, and that
// the disk is still fit for it.
func (r *viewRun) holds(ctx context.Context) error {
	_, hash, generation, ok := r.c.repl.installedAt()
	if !ok || hash != r.hash || generation != r.round.generation || r.c.current() != r.round {
		return fmt.Errorf("%w: another authority was installed during the rebuild", ErrNotReady)
	}
	return r.fitDisk(ctx)
}

// fitDisk refuses a node whose history begins with a checkpoint: one that it
// installed, or on A the one that CURRENT names. It also refuses a disk that
// once lost frames which this node confirmed, as RestoreInstalled does.
func (r *viewRun) fitDisk(ctx context.Context) error {
	b := r.c.journals.backend
	_, _, installed, err := receiver.InstalledManifest(ctx, b, r.a)
	if err != nil {
		return err
	}
	_, current, err := closurestore.ReadCurrentManifest(ctx, b, r.a.Cluster, r.a.Closure)
	if err != nil {
		return err
	}
	if installed || current {
		return fmt.Errorf("%w: this node has a checkpoint", errViewStart)
	}
	if _, err := b.Stat(ctx, receiver.LostRoot); !errors.Is(err, fs.ErrNotExist) {
		return errors.Join(fmt.Errorf("normalnode: this disk lost frames once, or cannot say: %w", fsapi.Unavailable), err)
	}
	return nil
}

func (r *viewRun) rebuild(ctx context.Context, slot uint64) (*logicalview.Store, record.SelectedRef, error) {
	var none record.SelectedRef
	baseline, hash, err := r.baseline(ctx)
	if err != nil {
		return nil, none, err
	}
	told, err := r.told(ctx, slot)
	if err != nil {
		return nil, none, err
	}
	// B's receipts in RAM are left out on purpose: they are not on the disk.
	history, err := newReplicaHistory(ctx, r.wholeCopy, r.round.own, nil)
	if err == nil {
		err = wholeJournal(r.round.own.OriginSource)
	}
	if err != nil {
		return nil, none, err
	}
	cut, err := fsservice.PublishedCut(ctx, told, slot, history)
	if err != nil {
		return nil, none, errors.Join(err, history.failed)
	}
	s, err := r.replay(ctx, cut, baseline, hash, history)
	if err != nil {
		return nil, none, errors.Join(err, history.failed)
	}
	return s, cut, nil
}

// baseline is the empty volume that A's view of this authority began from, and
// the hash by which its grants name it.
func (r *viewRun) baseline(ctx context.Context) (storage.Snapshot, record.Hash, error) {
	if r.c.repl.roles.succeeds(r.hash) != nil {
		return storage.Snapshot{}, record.Hash{}, fmt.Errorf("%w: this authority came of a takeover, and began with the files of the one before", errViewStart)
	}
	empty, ok := r.cfg.Committed.(EmptyBaseline)
	if !ok || !empty.Shared {
		return storage.Snapshot{}, record.Hash{}, fmt.Errorf("%w: only A knows the baseline", errViewStart)
	}
	snapshot, limits, err := empty.BaselineFor(ctx, r.a)
	if err != nil {
		return storage.Snapshot{}, record.Hash{}, err
	}
	hash, err := baselineHash(snapshot, limits)
	return snapshot, hash, err
}

// told returns a cut at slot or behind it that A said is published: the one that
// the last rebuild took, if that will do.
func (r *viewRun) told(ctx context.Context, slot uint64) (record.SelectedRef, error) {
	told, err := r.heard(ctx, slot)
	if err != nil {
		return record.SelectedRef{}, err
	}
	before := r.c.views.told
	if before != nil && before.Slot.Authority != r.hash {
		before = nil
	}
	if _, err := laterCut(before, &told); err != nil { // the two contradict each other
		return record.SelectedRef{}, err
	}
	if before != nil && before.Slot.Serial >= slot {
		return *before, nil
	}
	r.c.views.told = &told
	return told, nil
}

// heard is A's newest word. It asks A only if what A said before does not
// reach slot.
func (r *viewRun) heard(ctx context.Context, slot uint64) (record.SelectedRef, error) {
	told, err := r.c.repl.heardPublished(r.a, r.hash)
	if err != nil {
		return record.SelectedRef{}, err
	}
	short := func() bool { return told == nil || told.Slot.Serial < slot }
	if short() && r.c.self != r.a.Sequencer {
		asked := r.c.repl.askPublished(ctx)
		if told, err = r.c.repl.heardPublished(r.a, r.hash); err != nil {
			return record.SelectedRef{}, err
		}
		if asked != nil && short() {
			return record.SelectedRef{}, fmt.Errorf("normalnode: A did not say how far it published, and slot %d is not known to be: %w", slot, asked)
		}
	}
	switch {
	case told == nil:
		return record.SelectedRef{}, fmt.Errorf("%w: slot %d, and A published none", errViewBehind, slot)
	case told.Slot.Serial < slot:
		return record.SelectedRef{}, fmt.Errorf("%w: slot %d, and A is at %d", errViewBehind, slot, told.Slot.Serial)
	}
	return *told, nil
}

// wholeCopy is the copy of a stream from its first frame on.
func (r *viewRun) wholeCopy(s record.OriginStream) (*segment.OriginSource, error) {
	src, err := r.round.receiver.Copy(s)
	if err != nil {
		return nil, err
	}
	return src, wholeJournal(src)
}

// wholeJournal refuses a journal that a trim or a resync gave another start.
func wholeJournal(src *segment.OriginSource) error {
	if kept := src.Instances(); len(src.Anchors()) != 0 || len(src.LowerInstances()) != 0 || len(kept) != 0 && kept[0].First != 1 {
		return fmt.Errorf("%w: a journal does not begin with its first frame", errViewStart)
	}
	return nil
}

func (r *viewRun) replay(ctx context.Context, cut record.SelectedRef, baseline storage.Snapshot, hash record.Hash, history fsservice.ReplicaHistory) (*logicalview.Store, error) {
	limits := r.cfg.Limits.WithDefaults()
	suffix, err := fsservice.GenesisSuffix(hash, cut, limits.Claims, history)
	if err != nil {
		return nil, err
	}
	check, err := fsservice.CheckGenesisPublications(r.a, hash, history)
	if err != nil {
		return nil, err
	}
	verifier, err := verify.New(verify.Config{Authority: r.a, Frames: history, Delegate: viewTrust{}, Journals: history})
	if err != nil {
		return nil, err
	}
	if r.c.views.budget == nil {
		if r.c.views.budget, err = viewBudgetFor(limits); err != nil {
			return nil, err
		}
	}
	generation, err := newCorrelation()
	if err != nil {
		return nil, err
	}
	return logicalview.ReplayGenesis(ctx, logicalview.Config{Authority: r.a, Generation: generation, Baseline: []storage.Snapshot{baseline},
		Budget: r.c.views.budget, Verifier: verifier, Limits: limits, NamelessEnd: r.cfg.NamelessEnd}, logicalview.GenesisReplay{Suffix: suffix, Check: check, Confirm: r.holds})
}
