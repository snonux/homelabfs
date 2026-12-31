package normalnode

// The retention lease over this node's own checkpoints (task fb5, slice 4;
// docs/spec/Checkpoints-W3-producer.md, "The survey"). A CheckpointLeaser is the
// RetentionLeaser of A's own stream. The retention pass holds the authority
// lease around it, so no capture and no change of the authority runs between
// Acquire and Release here. A category is surveyed only from a real source:
//
//	CHECKPOINT                 the authority lease: no capture runs
//	HOME, TRANSACTION, RESULT  A's retained frames and the leased baseline
//	SNAPSHOT, BACKUP           Snapshots, read outside a barrier and an install
//	all others                 what the caller supplies, else not surveyed
//
// It decides nothing about releasing, and it writes no file of its own.

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	ckpt "git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/retention"
)

// CheckpointSurvey returns every pin of one category, under the authority
// lease of a retention pass. It must not wait for long, nor install an
// authority. An error refuses the lease.
type CheckpointSurvey func(context.Context, record.NormalAuthority) ([]retention.Pin, error)

// CheckpointLeaserOptions names the sources this node does not have itself. One
// that is missing leaves its category unsurveyed, and then nothing is trimmed.
//
// Snapshots returns the SNAPSHOT and BACKUP pins of every set the pair knows, or
// an error while they are not known (daemoncli's snapshotServe.Pins). It is
// sound only while every capture of the snapshot barrier goes through
// Node.CheckpointCapturer. Surveys are those of REPLICA (removed replicas that
// are not protected-released), CATCHUP, transfer, PITR and MEMBERSHIP. Holds
// are the RECOVERY holds.
type CheckpointLeaserOptions struct {
	Snapshots func() ([]retention.Pin, error)
	Surveys   map[retention.Category]CheckpointSurvey
	Holds     retention.RecoveryHolds
}

// suppliedSurveys are the categories Surveys may name.
var suppliedSurveys = []retention.Category{retention.CategoryReplica, retention.CategoryCatchUp, retention.CategoryTransfer, retention.CategoryPITR, retention.CategoryMembership}

// CheckpointLeaser is given to RetentionOptions.Leases and to
// CheckpointOptions.Leaser; until the producer has started it refuses.
type CheckpointLeaser struct {
	o CheckpointLeaserOptions

	mu   sync.Mutex // never held across disk work
	p    *checkpointer
	held bool
}

var (
	errLeaseUnbound  = errors.New("normalnode: the checkpoint producer of this lease holder is not running")
	errLeaseOutside  = errors.New("normalnode: a checkpoint lease needs the authority lease of a retention pass")
	errLeaseHeld     = errors.New("normalnode: a checkpoint lease is held already")
	errLeaseReleased = errors.New("normalnode: the checkpoint lease is released")
	errLeaseNotA     = errors.New("normalnode: only the installed sequencer has a checkpoint of the volume to trim against")
	errLeaseNone     = errors.New("normalnode: no checkpoint is published yet")
	errLeaseBarrier  = errors.New("normalnode: a snapshot barrier or an install is in progress, so the snapshot pins may still change")
)

// NewCheckpointLeaser checks the options; it opens nothing.
func NewCheckpointLeaser(o CheckpointLeaserOptions) (*CheckpointLeaser, error) {
	surveys := map[retention.Category]CheckpointSurvey{}
	for c, f := range o.Surveys {
		if f == nil || !slices.Contains(suppliedSurveys, c) {
			return nil, fmt.Errorf("normalnode: a survey of %v cannot be supplied", c)
		}
		surveys[c] = f
	}
	o.Surveys = surveys
	return &CheckpointLeaser{o: o}, nil
}

func (l *CheckpointLeaser) bind(p *checkpointer) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.p != nil {
		return errors.New("normalnode: the lease holder belongs to another checkpoint producer")
	}
	l.p = p
	return nil
}

// reserve makes this caller the only holder.
func (l *CheckpointLeaser) reserve() (*checkpointer, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch {
	case l.p == nil:
		return nil, errLeaseUnbound
	case l.held:
		return nil, errLeaseHeld
	case !l.p.r.lease.taken():
		return nil, errLeaseOutside
	}
	l.held = true
	return l.p, nil
}

func (l *CheckpointLeaser) free() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.held = false
}

// Acquire implements RetentionLeaser.
func (l *CheckpointLeaser) Acquire(ctx context.Context, volume record.UUID) (_ RetentionLease, err error) {
	p, err := l.reserve()
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			l.free()
		}
	}()
	ctx, end, err := p.begin(ctx)
	if err != nil {
		return nil, err
	}
	defer end()
	return l.survey(ctx, p, volume)
}

// ownJournal is what the survey reads of A's own stream (segment.OriginSource).
type ownJournal interface {
	CheckpointSource
	Remnant() bool
}

func (l *CheckpointLeaser) survey(ctx context.Context, p *checkpointer, volume record.UUID) (*checkpointLease, error) {
	a, _, generation, ok := p.r.installedAt()
	if !ok || a.Sequencer != p.r.local || !slices.ContainsFunc(a.Volumes, func(v record.NormalVolume) bool { return v.Volume == volume }) {
		return nil, errLeaseNotA
	}
	e, err := p.gather(ctx, a, generation)
	if err != nil {
		return nil, err
	}
	if e.current == nil {
		return nil, errLeaseNone
	}
	source, ok := e.own.Source.(ownJournal)
	if !ok {
		return nil, errors.New("normalnode: A's journal cannot be trimmed")
	}
	own, err := surveyOwn(ctx, e.own.Stream, source)
	if err != nil {
		return nil, err
	}
	given, in, err := e.leased(ctx, own.unfinished)
	if err != nil {
		return nil, err
	}
	ev := RetentionEvidence{Checkpoint: given.Digest, Manifest: given.Object, Inputs: in, Holds: l.o.Holds, Surveyed: []retention.Category{retention.CategoryCheckpoint}}
	if ev.Lease, err = newLeaseID(); err != nil {
		return nil, err
	}
	if own.known {
		ev.Surveyed = append(ev.Surveyed, retention.CategoryHome, retention.CategoryTransaction, retention.CategoryResult)
	}
	if err := l.supplied(ctx, p, a, &ev); err != nil {
		return nil, err
	}
	return &checkpointLease{l: l, p: p, e: e, given: given, ev: ev}, nil
}

// supplied adds what the caller's sources say.
func (l *CheckpointLeaser) supplied(ctx context.Context, p *checkpointer, a record.NormalAuthority, ev *RetentionEvidence) error {
	add := func(pins []retention.Pin, categories ...retention.Category) error {
		for _, pin := range pins {
			if !slices.Contains(categories, pin.Category) {
				return fmt.Errorf("normalnode: the survey of %v returned a pin of %v", categories, pin.Category)
			}
		}
		ev.Pins, ev.Surveyed = append(ev.Pins, pins...), append(ev.Surveyed, categories...)
		return nil
	}
	if l.o.Snapshots != nil {
		pins, err := p.snapshotPins(l.o.Snapshots)
		if err != nil {
			return err
		}
		if err := add(pins, retention.CategorySnapshot, retention.CategoryBackup); err != nil {
			return err
		}
	}
	for _, c := range suppliedSurveys {
		f := l.o.Surveys[c]
		if f == nil {
			continue
		}
		pins, err := f(ctx, a)
		if err != nil {
			return fmt.Errorf("normalnode: survey of %v: %w", c, err)
		}
		if err := add(pins, c); err != nil {
			return err
		}
	}
	return nil
}

// snapshotPins reads the pins of the snapshot sets so that they hold until the
// pass ends. The caller holds the authority lease. A barrier closes the gate
// before it captures, its capture takes the authority lease, and its CUT, which
// creates pins, follows that with the gate still closed. So a barrier without a
// hold here cannot reach its CUT before the pass ends, and one with a hold may
// already be past its capture: then nothing is said. An install's hold lasts
// until the pins of that install's service are in place. The holds come first:
// a barrier may end between the two reads, and its pins stay.
func (p *checkpointer) snapshotPins(read func() ([]retention.Pin, error)) ([]retention.Pin, error) {
	if p.r.snapshot.held(holdBarrier) || p.r.snapshot.held(holdInstall) {
		return nil, errLeaseBarrier
	}
	pins, err := read()
	if err != nil {
		return nil, fmt.Errorf("normalnode: the snapshot pins are not known: %w", err)
	}
	return pins, nil
}

// ownSurvey is what A's retained frames say.
type ownSurvey struct {
	// unfinished is the newest release of the stream while a frame that it
	// released is still here, else nil.
	unfinished *record.SourceRelease
	// known: no frame that was read can carry an obligation of a home, a
	// transaction or a result that the baseline does not hold.
	known bool
}

// surveyOwn reads every frame from the stream's anchor to the end it has when
// this is called. After a half-done trim some frames below the anchor are still
// on the disk: the pass that released them had surveyed them.
func surveyOwn(ctx context.Context, stream record.OriginStream, source ownJournal) (ownSurvey, error) {
	out := ownSurvey{known: true}
	instances, low := append(source.LowerInstances(), source.Instances()...), uint64(0)
	var end uint64
	for _, in := range instances {
		if low == 0 || in.First < low {
			low = in.First
		}
		end = max(end, in.Last)
	}
	cursor, err := source.Cursor(ctx, nil)
	if err != nil {
		return out, err
	}
	var newest *record.SourceRelease
	for last := uint64(0); last < end; {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		raw, ref, err := cursor.Next(ctx)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return out, fmt.Errorf("normalnode: survey of A's stream: %w", err)
		}
		last = ref.Sequence
		r, err := record.DecodeNormal(raw)
		if err != nil {
			return out, fmt.Errorf("normalnode: survey of A's stream at %d: %w", ref.Sequence, err)
		}
		if rel, ok := r.Payload.(record.SourceRelease); ok && rel.Stream == stream {
			newest = &rel
		}
		out.known = out.known && plainFrame(r.Payload)
	}
	if newest != nil && (source.Remnant() || low != 0 && low <= newest.Through) {
		out.unfinished = newest
	}
	return out, nil
}

// plainFrame reports whether a frame is of a kind whose homes, transactions and
// results are all in a baseline that covers it, or that has none. Transaction
// frames (kinds 40 to 53) and what a grant of one led to are not: an open
// transaction outlives a baseline. Neither is any kind this code does not know.
func plainFrame(payload any) bool {
	grant := record.NormalRef{Kind: record.NormalGrantKind}
	switch p := payload.(type) {
	case record.OriginOpen, record.OriginSeal, record.NormalGrant, record.NormalFrontier, record.NormalBarrier,
		record.SourceRelease, record.ReplicaPolicy, record.SnapshotBarrier, record.SnapshotHoldAck, record.BackupRelease, record.NormalLossRecovery:
	case record.OriginChoice:
		grant = p.Grant
	case record.MemoryAcceptance:
		grant = p.Grant
	case record.SlotSelection:
		grant = p.Grant
	case record.NormalResult:
		grant = p.Grant
	case record.OriginFragment:
		ref, err := record.NormalReference(p.GrantBytes)
		return err == nil && ref.Kind == record.NormalGrantKind
	default:
		return false
	}
	return grant.Kind == record.NormalGrantKind
}

// leased chooses the checkpoint of the lease and the facts it is verified
// against: the current one, unless a release under an earlier one of the chain
// is not finished. A release takes two passes under one checkpoint, and the loop
// may publish in between. The release frame itself says which one it was, so a
// restart changes nothing. An earlier one that does not verify against today's
// facts is not kept: then it is the current one. But a manifest on the way that is
// damaged or cannot be read is an error, and there is no lease at all.
func (e *checkpointEvidence) leased(ctx context.Context, unfinished *record.SourceRelease) (closurestore.Checkpoint, ckpt.Inputs, error) {
	if unfinished != nil && unfinished.Checkpoint != e.current.Digest {
		c, ok, err := e.earlier(ctx, *unfinished)
		if err != nil {
			return c, ckpt.Inputs{}, err
		}
		if ok {
			in, err := e.inputs(ctx, c)
			if err != nil {
				return c, in, err
			}
			if _, err := ckpt.VerifyObject(c.Object, c.Digest, in); err == nil {
				return c, in, nil
			}
		}
	}
	in, err := e.inputs(ctx, *e.current)
	return *e.current, in, err
}

// earlier walks the chain back to the checkpoint rel names. None below rel's
// own prefix can be it: a release never passes its checkpoint's cut.
func (e *checkpointEvidence) earlier(ctx context.Context, rel record.SourceRelease) (c closurestore.Checkpoint, ok bool, err error) {
	for c = *e.current; c.Digest != rel.Checkpoint; {
		i := slices.IndexFunc(c.Manifest.Sources, func(s record.SourceCut) bool { return s.Stream == rel.Stream })
		if i < 0 || c.Manifest.Sources[i].Through < rel.Through || c.Manifest.Predecessor == nil {
			return c, false, nil
		}
		if c, err = e.store.Checkpoint(ctx, *c.Manifest.Predecessor); err != nil {
			return c, false, err
		}
	}
	return c, true, nil
}

// inputs are the verifier's facts for c: the whole inventory must be listed.
func (e *checkpointEvidence) inputs(ctx context.Context, c closurestore.Checkpoint) (ckpt.Inputs, error) {
	in := ckpt.Inputs{Authority: e.a}
	for _, s := range e.streams() {
		in.Required = append(in.Required, s.Stream)
	}
	if c.Manifest.Predecessor != nil {
		before, err := e.store.Checkpoint(ctx, *c.Manifest.Predecessor)
		if err != nil {
			return in, err
		}
		in.Predecessor = &before.Manifest
	}
	var err error
	in.Promise, err = e.p.o.Promise(ctx, e.a)
	return in, err
}

func newLeaseID() (id record.UUID, err error) {
	_, err = rand.Read(id[:])
	id[6], id[8] = id[6]&0x0f|0x40, id[8]&0x3f|0x80
	return id, err
}

// checkpointLease is one held lease. One pass uses it, on one goroutine.
type checkpointLease struct {
	l        *CheckpointLeaser
	p        *checkpointer
	e        *checkpointEvidence
	given    closurestore.Checkpoint
	ev       RetentionEvidence
	baseline bool // it was read and verified under this lease
	released bool
}

func (c *checkpointLease) Evidence() RetentionEvidence { return c.ev }

// VerifyArchive also reads and verifies the baseline of the leased checkpoint:
// HOME, TRANSACTION and RESULT were surveyed on the word that it holds them.
// Nothing is unlinked before this call.
func (c *checkpointLease) VerifyArchive(ctx context.Context, stream record.OriginStream, from, through uint64) error {
	if c.released {
		return errLeaseReleased
	}
	ctx, end, err := c.p.begin(ctx)
	if err != nil {
		return err
	}
	defer end()
	m := c.given.Manifest
	i := slices.IndexFunc(m.Sources, func(s record.SourceCut) bool { return s.Stream == stream })
	if stream != c.e.own.Stream || i < 0 || through > m.Sources[i].Through {
		return fmt.Errorf("normalnode: the leased checkpoint does not cover frame %d of the stream of origin %s", through, stream.Origin)
	}
	if !c.baseline {
		// Also the claim artifacts that a baseline of version 2 names: without them it
		// does not hold the claims.
		if _, err := readContent(ctx, c.e.store, m, &baseline.Decoded{}); err != nil {
			return fmt.Errorf("normalnode: baseline of the leased checkpoint: %w", err)
		}
		c.baseline = true
	}
	return c.e.store.VerifyArchive(ctx, stream, from, through)
}

// Release touches no disk and cannot fail.
func (c *checkpointLease) Release(context.Context) error {
	if !c.released {
		c.released = true
		c.l.free()
	}
	return nil
}
