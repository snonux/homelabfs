package normalnode

// Where the view of a replica (replica_view.go) begins: at the checkpoint that this node
// installed, at A at the one that it published, or at the empty volume.

import (
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	ckpt "git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/replication/verify"
	"git.buetow.org/homelabfs/internal/storage"
)

// viewStart is the checkpoint that a view begins from. Nil is what the authority began with: the
// empty volume, or what the authority before a takeover left (replica_base.go).
type viewStart struct {
	digest record.Hash
	m      record.ClosureCheckpoint
	policy record.NormalRef     // of an installed one: the frame by which it was installed
	store  *closurestore.Reader // of A's own, else nil
}

func (s *viewStart) installed() bool { return s != nil && s.store == nil }

// slot is the last one that the checkpoint covers.
func (s *viewStart) slot() uint64 { return s.m.Cut.Slot.Serial }

// same reports whether two looks found the same installed checkpoint, or both none. A's own does
// not count: its journals are whole all the time, so another one takes nothing away.
func (s *viewStart) same(other *viewStart) bool {
	if !s.installed() || !other.installed() {
		return s.installed() == other.installed()
	}
	return s.digest == other.digest && s.policy == other.policy
}

// begins refuses a journal that does not begin with its first frame. One exception: the copy of a
// journal that the install of s cut, if nothing is missing behind what the checkpoint covers.
func (s *viewStart) begins(stream record.OriginStream, src *segment.OriginSource) error {
	err := wholeJournal(src)
	if err == nil || !s.installed() {
		return err
	}
	anchors := src.Anchors()
	if len(anchors) == 0 {
		return err
	}
	at := anchors[len(anchors)-1]
	for _, sc := range s.m.Sources {
		if sc.Stream == stream && at.Basis == segment.AnchorResync && at.First <= sc.Through+1 {
			return nil
		}
	}
	return fmt.Errorf("%w, nor where the installed checkpoint ends", err)
}

// unlessReplaced is err, or ErrNotReady if another checkpoint was installed since a view began at
// from. An install cuts copies, so a reader of these fails. That says nothing of the disk, and
// the next try begins at the new checkpoint.
func (c *CatchUp) unlessReplaced(ctx context.Context, round *catchUpRound, from *viewStart, err error) error {
	if errors.Is(err, ErrNotReady) {
		return err
	}
	// An install cuts the copies before it names its checkpoint, all under the lock of the
	// receiver. This takes that lock, so none is halfway any more.
	_, _ = round.receiver.Checkpoints()
	a, _, _, _ := c.repl.installedAt()
	root, lost := receiver.InstalledRoot(ctx, c.journals.backend, a)
	if lost != nil {
		return err
	}
	var now *viewStart
	if root != nil {
		now = &viewStart{digest: root.Checkpoint, policy: root.Policy}
	}
	if from.same(now) {
		return err
	}
	return fmt.Errorf("%w: another checkpoint was installed meanwhile: %v", ErrNotReady, err)
}

// startFor chooses the start for slot. The slot 0 asks for none in particular.
func (r *viewRun) startFor(ctx context.Context, slot uint64) (*viewStart, error) {
	b := r.c.journals.backend
	root, err := receiver.InstalledRoot(ctx, b, r.a)
	if err != nil {
		return nil, fmt.Errorf("normalnode: the installed checkpoint: %w", err)
	}
	store, err := closurestore.OpenCurrent(ctx, b, r.a.Cluster, r.a.Closure)
	if err != nil {
		return nil, fmt.Errorf("normalnode: the published checkpoint: %w", err)
	}
	if r.c.self.Node == r.a.Sequencer.Node {
		return r.ownStart(root, store, slot)
	}
	switch {
	case store != nil && !r.cameAfter(store.Checkpoint().Manifest.Authority):
		return nil, fmt.Errorf("%w: this node has a checkpoint of a time as A", errViewStart)
	case root == nil:
		return nil, nil
	case root.Manifest.Authority != r.hash:
		return nil, fmt.Errorf("%w: the installed checkpoint is of another authority", errViewStart)
	}
	s := &viewStart{digest: root.Checkpoint, m: root.Manifest, policy: root.Policy}
	if slot != 0 && slot < s.slot() {
		return nil, fmt.Errorf("%w: slot %d is below the cut of the checkpoint that this node installed, slot %d, and the frames before that are gone", errViewStart, slot, s.slot())
	}
	return s, nil
}

// ownStart is A's. No journal of a node that inspects is trimmed, so A can begin at the empty
// volume too, where its checkpoint is newer than slot. Without retirement it always does: such a
// checkpoint holds its claims in another way, which no replay goes on from.
func (r *viewRun) ownStart(root *receiver.Root, store *closurestore.Reader, slot uint64) (*viewStart, error) {
	if root != nil {
		return nil, fmt.Errorf("%w: A has an installed checkpoint of a time as a replica", errViewStart)
	}
	if store == nil || r.cfg.Limits.Ledger == 0 {
		return nil, nil
	}
	at := store.Checkpoint()
	if at.Manifest.Authority != r.hash {
		if r.cameAfter(at.Manifest.Authority) { // A leads again and published none since
			return nil, nil
		}
		return nil, fmt.Errorf("%w: the published checkpoint is of another authority", errViewStart)
	}
	if at.Manifest.Cut.Slot.Serial > slot {
		return nil, nil
	}
	return &viewStart{digest: at.Digest, m: at.Manifest, store: store}, nil
}

// restoredTrust is viewTrust for a view that begins at a checkpoint: it may be restored too, as
// exactly the settled state at cut. Its bytes have the digest that A named, and the restore
// itself held them to the claims from slot 1 on.
type restoredTrust struct {
	viewTrust
	cut record.SelectedRef
}

func (t restoredTrust) Check(ctx context.Context, c logicalview.Check) error {
	if c.Phase != logicalview.Recovery {
		return t.viewTrust.Check(ctx, c)
	}
	s := c.Recovery
	if s == nil || len(c.Domains) != 0 || len(s.Versions) != 1 || s.Versions[0].Cut == nil || *s.Versions[0].Cut != t.cut || s.Pending != nil || len(s.Claims) != 0 || len(s.Handles) != 0 {
		return fmt.Errorf("normalnode: a restored view that is not the one at the checkpoint's cut: %w", fsapi.Stale)
	}
	return ctx.Err()
}

// behind brings the view from the checkpoint that it begins at through cut.
func (r *viewRun) behind(ctx context.Context, cut record.SelectedRef, history fsservice.ReplicaHistory) (*logicalview.Store, error) {
	from, limits := r.from, r.cfg.Limits.WithDefaults()
	suffix, err := fsservice.ReplicaSuffix(from.m.Cut, cut, limits.Claims, history)
	if err != nil {
		return nil, err
	}
	config, err := r.config(limits, history, restoredTrust{cut: from.m.Cut}, &from.m.Cut)
	if err != nil {
		return nil, err
	}
	if from.installed() {
		return r.installedView(ctx, config, &suffix, history)
	}
	return r.ownView(ctx, config, suffix, history)
}

// installedView restores the checkpoint that this node installed. The receiver holds back every
// install meanwhile, and reads all its files before and after.
func (r *viewRun) installedView(ctx context.Context, config logicalview.Config, suffix *logicalview.PublishedSuffix, frames fsservice.ReplicaHistory) (*logicalview.Store, error) {
	src, err := r.round.receiver.Copy(r.from.policy.Stream)
	if err != nil {
		return nil, err
	}
	policy, err := src.Read(ctx, r.from.policy)
	if err != nil {
		return nil, fmt.Errorf("normalnode: the policy by which the checkpoint was installed: %w", err)
	}
	s, err := BootstrapReplica(ctx, r.round.receiver, receiver.RestoreInput{Policy: policy, Inputs: ckpt.Inputs{Authority: r.a, Followed: true},
		View: config, Published: suffix, Frames: frames, ToLookAt: true, MaxPart: r.c.repl.largestCheckpoint()})
	if err != nil {
		return nil, err
	}
	if err := r.holds(ctx); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	return s, nil
}

var errViewMoved = fmt.Errorf("normalnode: other checkpoints were published while this node read two of them; ask again: %w", fsapi.Unavailable)

// ownView restores the checkpoint that A published. Its producer goes on meanwhile and drops
// files of an older one, so an error is errViewMoved if CURRENT moved. Without an error every
// byte was read and had its digest, so it does not matter where CURRENT is then.
func (r *viewRun) ownView(ctx context.Context, config logicalview.Config, suffix logicalview.PublishedSuffix, frames fsservice.ReplicaHistory) (*logicalview.Store, error) {
	from := r.from
	b, err := r.ownBaseline(ctx)
	if err != nil {
		return nil, movedOr(ctx, from, err)
	}
	check, err := fsservice.CheckReplicaPublications(from.m, func(visit func(logicalview.Claim) error) error { return b.EachClaim(ctx, visit) }, r.a, frames)
	if err != nil {
		return nil, movedOr(ctx, from, err)
	}
	config.Baseline = []storage.Snapshot{b.Snapshot}
	s, err := b.RestorePublished(ctx, config, nil, logicalview.RangedReplay{Suffix: suffix, Check: check, ToLookAt: true, Confirm: r.holds})
	if err != nil {
		return nil, movedOr(ctx, from, err)
	}
	return s, nil
}

func movedOr(ctx context.Context, from *viewStart, err error) error {
	if still, lost := from.store.Current(ctx); lost == nil && !still {
		return fmt.Errorf("%w: %w", errViewMoved, err)
	}
	return err
}

// ownBaseline verifies the manifest beside that of its predecessor, and reads the baseline.
func (r *viewRun) ownBaseline(ctx context.Context) (baseline.Baseline, error) {
	from := r.from
	before, err := from.store.Before(ctx)
	if err != nil {
		return baseline.Baseline{}, fmt.Errorf("normalnode: the checkpoint before the published one: %w", err)
	}
	if err := ckpt.Verify(from.m, ckpt.Inputs{Authority: r.a, Predecessor: before}); err != nil {
		return baseline.Baseline{}, err
	}
	read := func(ctx context.Context, ref record.ArtifactRef) ([]byte, error) {
		if most := r.c.repl.largestCheckpoint(); ref.Length > most {
			return nil, fmt.Errorf("normalnode: a file of the checkpoint has %d bytes, more than %d: %w", ref.Length, most, fsapi.NoSpace)
		}
		return from.store.Get(ctx, ref)
	}
	raw, err := read(ctx, from.m.Baseline)
	if err != nil {
		return baseline.Baseline{}, err
	}
	b, err := baseline.Decode(from.m, raw)
	return b.ClaimsFrom(read), err
}

// config is the one of a view in the budget of the rebuilds. trusted is the cut before its first
// write, nil for slot 1.
func (r *viewRun) config(limits logicalview.Limits, history fsservice.ReplicaHistory, trust logicalview.Verifier, trusted *record.SelectedRef) (c logicalview.Config, err error) {
	verifier, err := verify.New(verify.Config{Authority: r.a, Frames: history, Delegate: trust, Journals: history, Trusted: trusted})
	if err != nil {
		return c, err
	}
	if r.c.views.budget == nil {
		if r.c.views.budget, err = viewBudgetFor(limits); err != nil {
			return c, err
		}
	}
	return logicalview.Config{Authority: r.a, Budget: r.c.views.budget, Verifier: verifier, Limits: limits, NamelessEnd: r.cfg.NamelessEnd}, nil
}
