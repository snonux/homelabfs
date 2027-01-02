package retention

// Trim is the v3 trim executor of task RC20 (docs/spec/Checkpoints.md, E2
// "Trim order (RC20)" and "RC18 implementation decisions"; "RC20
// implementation decisions" records what this file decided). It deletes
// whole sealed instances only, in this order:
//
//  1. acquire a fresh lease (E4) and check its grant: one entry for the
//     target stream with all eleven category floors known;
//  2. choose N, the highest seal end below every floor and within the
//     closure checkpoint's coverage of the stream (open instances stay);
//  3. reuse the newest durable SourceRelease for (stream, N, checkpoint) in
//     H's own stream. Else look at the newest release of the stream: while it
//     is undischarged abort as in step 4; if it is discharged and still of use
//     for a shorter prefix under this checkpoint, N becomes that prefix; else
//     append a new one;
//  4. check that every INCREMENTAL replica has discharged that release frame;
//     if not, abort and drop the lease at once (nothing else is written);
//  5. write and sync the reclaim-<lease> intent and its directory;
//  6. write and sync the RELEASE anchor and the stream directory, unless an
//     existing anchor already starts at or above N+1;
//  7. per instance, ascending: unlink its frames, sync the directory, unlink
//     its seal, sync the directory (a remnant left by a crash goes first);
//  8. drop the lease.
//
// A crash at any step leaves a stream the anchored opener accepts, and a
// retry under a fresh lease finishes the same order. So does a failed write:
// the release frame and the anchor are published by rename from the spool.
// Cancellation stops only between steps, never inside a write. The intent is evidence,
// never permission: Trim never reads one back. fsservice is untouched and
// keeps its genesis-only no-trim rule.

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/delivery"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Trim errors.
var (
	// ErrNotDischarged: an INCREMENTAL replica has not discharged the release
	// frame; nothing was unlinked and the lease was dropped.
	ErrNotDischarged = errors.New("retention: release frame not discharged by every INCREMENTAL replica")
	// ErrGrant: the lease's grant cannot justify a release (missing stream
	// entry, malformed or UNKNOWN floor, zero lease or checkpoint).
	ErrGrant = errors.New("retention: grant does not admit a trim")
	// ErrStale: the Target view disagrees with its directory; reopen it.
	ErrStale = errors.New("retention: trim target view is stale")
	// ErrAnchors: the release needs one more anchor than the opener accepts;
	// nothing was written. OriginSource.CompactAnchors makes room.
	ErrAnchors = errors.New("retention: the stream holds the maximum number of anchors")
)

// StreamGrant is one stream's part of an E4 grant: Checkpoint is the bound
// closure checkpoint's Sources[s].Through and Floors the eleven category
// floors, one per tag.
type StreamGrant struct {
	Stream     record.OriginStream
	Checkpoint uint64
	Floors     []record.CategoryFloor
}

// Grant is what a fresh lease admits: it binds one lease UUID, the installed
// authority and one closure checkpoint digest.
type Grant struct {
	Lease      record.UUID
	Authority  record.Hash
	Checkpoint record.Hash
	Streams    []StreamGrant
}

// Lease is a held all-category retention lease. It excludes membership,
// closure, checkpoint, backup, transfer, emergency/promotion, release and
// pin changes until Release.
type Lease interface {
	Grant() Grant
	Release() error
}

// Leaser acquires a fresh lease for one volume.
type Leaser interface {
	Acquire(ctx context.Context, volume record.UUID) (Lease, error)
}

// Discharger returns the INCREMENTAL replicas that have not yet discharged
// release's stream through release. A replica it names for one release must be
// named for every later one of the same stream too.
type Discharger interface {
	Undischarged(ctx context.Context, release record.NormalRef) ([]record.Launch, error)
}

// DischargeFunc adapts a function to Discharger.
type DischargeFunc func(ctx context.Context, release record.NormalRef) ([]record.Launch, error)

// Undischarged calls f.
func (f DischargeFunc) Undischarged(ctx context.Context, release record.NormalRef) ([]record.Launch, error) {
	return f(ctx, release)
}

// Undischarged returns the replicas of incremental (other than the release's
// holder) whose lag entry for the release's stream does not reach the
// release frame, is CONFLICT or LOST, or is missing.
func Undischarged(lag []delivery.Lag, incremental []record.Launch, release record.NormalRef) []record.Launch {
	var out []record.Launch
	for _, r := range incremental {
		if r.Node == release.Stream.Origin {
			continue
		}
		ok := slices.ContainsFunc(lag, func(l delivery.Lag) bool {
			return l.Replica == r && l.Stream == release.Stream && l.Through >= release.Sequence &&
				l.State != delivery.StateConflict && l.State != delivery.StateLost
		})
		if !ok {
			out = append(out, r)
		}
	}
	return out
}

// TrimConfig binds one trim. Own is H's open own origin stream (it receives
// the release frame); Target is the stream or copy to trim, opened on Backend
// after the last trim of its directory (it may be Own). Intents and IntentDir
// hold the reclaim intents, outside every stream directory. The
// release frame and the anchor are renamed from segment.OriginSpool on Own's
// backend, which must be Backend's file system. Through, when nonzero, caps
// the released prefix. OtherRelease, when set, reads a release frame from
// another own stream of H: a lifetime that writes a new journal finishes with
// it what an earlier one left half unlinked. Without it, that waits until a
// later instance can go.
type TrimConfig struct {
	Self         record.Launch
	Own          *segment.OriginSource
	OwnStream    record.OriginStream
	Target       *segment.OriginSource
	TargetStream record.OriginStream
	Backend      segment.Backend
	Intents      vfs.FS
	IntentDir    string
	Leases       Leaser
	Discharge    Discharger
	Through      uint64
	OtherRelease func(ctx context.Context, release record.NormalRef) ([]byte, error)
	// WriteRelease runs write, which appends a new release to Own, or refuses before it: then
	// nothing is written, Own stays usable and the next trim tries again. nil always runs it.
	WriteRelease func(write func() error) error
	// Scan, when set, is ScanReleases of Own for TargetStream from before the caller's lock, for this trim alone.
	Scan *ReleaseScan
	// Wrote gets each release that Own took, before any later frame of Own. It must not wait.
	Wrote func(ref record.NormalRef, frame []byte)
}

// TrimResult reports one trim. Through is the released prefix (0: nothing
// to trim), Release the release frame and Reused whether it already
// existed. Anchor is the anchor this call wrote, Reclaimed the instance
// indexes it removed, Undischarged the replicas that blocked it; Through is 0
// when Release is an earlier release they have not discharged. Changed
// reports that Target's files may differ from its view, or that Own may
// refuse further appends: reopen before any further use.
type TrimResult struct {
	Through      uint64
	Release      record.NormalRef
	Reused       bool
	Anchor       *segment.OriginAnchor
	Reclaimed    []uint64
	Undischarged []record.Launch
	Changed      bool
}

// Trim runs the trim order above once. It returns ErrNotDischarged,
// ErrGrant, ErrStale or ErrAnchors without unlinking anything; any other error may leave
// a partial trim that the opener accepts and a retry finishes.
func Trim(ctx context.Context, cfg TrimConfig) (res TrimResult, err error) {
	if err := cfg.validate(); err != nil {
		return res, err
	}
	lease, err := cfg.Leases.Acquire(ctx, cfg.TargetStream.Volume)
	if err != nil {
		return res, err
	}
	defer func() { err = errors.Join(err, lease.Release()) }()
	t := &trim{cfg: cfg, grant: lease.Grant()}
	sg, err := t.streamGrant()
	if err != nil {
		return res, err
	}
	if err := t.survey(ctx); err != nil {
		return res, err
	}
	n := t.choose(sg)
	if n == 0 {
		return res, nil
	}
	if t.needsAnchor(n) && cfg.Target.AnchorsFull() {
		return res, ErrAnchors
	}
	rel, err := t.release(ctx, n, sg, &res)
	if err != nil {
		return res, err
	}
	n = rel.through
	res.Through, res.Release, res.Reused = n, rel.ref, rel.reused
	if res.Undischarged, err = cfg.Discharge.Undischarged(ctx, rel.ref); err != nil {
		return res, err
	}
	if len(res.Undischarged) > 0 {
		return res, ErrNotDischarged
	}
	return res, t.reclaim(ctx, n, rel, &res)
}

func (c TrimConfig) validate() error {
	valid := c.Self.Node.Valid() && c.Self.Incarnation.Valid() && c.OwnStream.Origin == c.Self.Node &&
		c.TargetStream.Volume == c.OwnStream.Volume && c.Own != nil && c.Target != nil && c.Backend != nil &&
		c.Intents != nil && c.IntentDir != "" && c.Leases != nil && c.Discharge != nil
	if !valid {
		return errors.New("retention: invalid trim configuration")
	}
	return nil
}

// trim is one trim's working state.
type trim struct {
	cfg     TrimConfig
	grant   Grant
	dir     string
	anchors []segment.OriginAnchor
	sealed  []segment.OriginInstance // retained sealed instances, ascending
	remnant *remnant
}

// remnant is the lowest instance a crashed trim left partly unlinked: its
// seal and the frames still present.
type remnant struct {
	index, first, last uint64
	frames             []uint64
}

// streamGrant returns the grant's only entry for the target stream after
// checking the lease, the checkpoint and all eleven floors.
func (t *trim) streamGrant() (StreamGrant, error) {
	var out []StreamGrant
	for _, sg := range t.grant.Streams {
		if sg.Stream == t.cfg.TargetStream {
			out = append(out, sg)
		}
	}
	if len(out) != 1 || !t.grant.Lease.Valid() || t.grant.Checkpoint == (record.Hash{}) {
		return StreamGrant{}, fmt.Errorf("%w: no single entry for the stream, or no lease or checkpoint", ErrGrant)
	}
	sg := out[0]
	sg.Floors = slices.Clone(sg.Floors)
	slices.SortFunc(sg.Floors, func(a, b record.CategoryFloor) int { return int(a.Category) - int(b.Category) })
	if len(sg.Floors) != record.RetentionCategories {
		return StreamGrant{}, fmt.Errorf("%w: %d floors", ErrGrant, len(sg.Floors))
	}
	for i, f := range sg.Floors {
		known := f.State == record.FloorNone && f.Floor == 0 || f.State == record.FloorAt && f.Floor > 0
		if f.Category != uint16(i+1) || !known {
			return StreamGrant{}, fmt.Errorf("%w: floor %+v", ErrGrant, f)
		}
	}
	return sg, nil
}

// choose returns N: the highest candidate seal end below every FLOOR, within
// the checkpoint's coverage and the configured cap, or 0. Candidates are the
// retained sealed instances' ends and, when something is still present below
// a RELEASE authoritative anchor, that anchor's First-1 (a retry).
func (t *trim) choose(sg StreamGrant) uint64 {
	limit := sg.Checkpoint
	if t.cfg.Through != 0 {
		limit = min(limit, t.cfg.Through)
	}
	for _, f := range sg.Floors {
		if f.State == record.FloorAt {
			limit = min(limit, f.Floor-1)
		}
	}
	var n uint64
	for _, in := range t.sealed {
		if in.Last <= limit {
			n = max(n, in.Last)
		}
	}
	if a := t.authoritative(); a != nil && a.Basis == segment.AnchorRelease && a.First-1 <= limit && t.presentBelow(a.First) {
		n = max(n, a.First-1)
	}
	return n
}

func (t *trim) authoritative() *segment.OriginAnchor {
	if len(t.anchors) == 0 {
		return nil
	}
	return &t.anchors[len(t.anchors)-1]
}

func (t *trim) presentBelow(first uint64) bool {
	return t.remnant != nil || len(t.sealed) > 0 && t.sealed[0].First < first
}

// instanceEnding returns the retained sealed instance whose last frame is n.
func (t *trim) instanceEnding(n uint64) (segment.OriginInstance, bool) {
	i := slices.IndexFunc(t.sealed, func(in segment.OriginInstance) bool { return in.Last == n })
	if i < 0 {
		return segment.OriginInstance{}, false
	}
	return t.sealed[i], true
}

// reclaim writes the intent and the anchor, then unlinks every instance
// through n in the decided order.
func (t *trim) reclaim(ctx context.Context, n uint64, rel releaseFrame, res *TrimResult) error {
	anchor, err := t.newAnchor(n, rel)
	if err != nil {
		return err
	}
	steps := t.steps(n)
	intent := ReclaimIntent{Lease: t.grant.Lease, Last: rel.last, Release: rel.ref, Anchor: anchor}
	for _, s := range steps {
		intent.Instances = append(intent.Instances, IntentInstance{Index: s.index, First: s.first, Last: s.last})
	}
	if err := t.writeIntent(ctx, intent); err != nil {
		return err
	}
	if anchor != nil {
		if err := t.publishAnchor(ctx, *anchor, res); err != nil {
			return err
		}
		res.Anchor = anchor
	}
	res.Changed = true
	t.cfg.Target.Releases(n + 1)
	for _, s := range steps {
		if err := t.unlinkInstance(ctx, s); err != nil {
			return err
		}
		res.Reclaimed = append(res.Reclaimed, s.index)
	}
	return nil
}

func (t *trim) needsAnchor(n uint64) bool {
	a := t.authoritative()
	return a == nil || a.First < n+1
}

// newAnchor returns the RELEASE anchor for n, or nil when an existing anchor
// already starts at or above n+1 (a retry, or a release below an anchor).
func (t *trim) newAnchor(n uint64, rel releaseFrame) (*segment.OriginAnchor, error) {
	if !t.needsAnchor(n) {
		return nil, nil
	}
	in, ok := t.instanceEnding(n)
	if !ok {
		return nil, fmt.Errorf("%w: no sealed instance ends at %d", ErrStale, n)
	}
	return &segment.OriginAnchor{Index: uint64(in.Index) + 1, First: n + 1, PreviousSeal: rel.seal, LastHash: rel.last.SHA256,
		Basis: segment.AnchorRelease, Ref: rel.ref, Checkpoint: t.grant.Checkpoint}, nil
}

// unlinkStep is one instance to reclaim: its present frames and its seal.
type unlinkStep struct {
	index, first, last uint64
	frames             []uint64
}

// steps lists the instances through n ascending, the remnant first.
func (t *trim) steps(n uint64) []unlinkStep {
	var out []unlinkStep
	if r := t.remnant; r != nil {
		out = append(out, unlinkStep{index: r.index, first: r.first, last: r.last, frames: r.frames})
	}
	for _, in := range t.sealed {
		if in.Last > n {
			break
		}
		s := unlinkStep{index: uint64(in.Index), first: in.First, last: in.Last}
		for seq := in.First; seq <= in.Last; seq++ {
			s.frames = append(s.frames, seq)
		}
		out = append(out, s)
	}
	return out
}

// unlinkInstance applies the decided per-instance order: every frame, a
// directory sync, the seal, a directory sync.
func (t *trim) unlinkInstance(ctx context.Context, s unlinkStep) error {
	for _, seq := range s.frames {
		if err := t.cfg.Backend.Unlink(ctx, t.dir+"/"+segmentFrameName(seq)); err != nil {
			return err
		}
	}
	if err := t.cfg.Backend.SyncDir(ctx, t.dir); err != nil {
		return err
	}
	if err := t.cfg.Backend.Unlink(ctx, t.dir+"/"+segmentSealName(s.index)); err != nil {
		return err
	}
	return t.cfg.Backend.SyncDir(ctx, t.dir)
}

// operationID derives the release frame's operation UUID from the lease and
// the frame position, so it is unique per attempt and reproducible.
func operationID(lease record.UUID, s record.OriginStream, seq uint64) record.UUID {
	h := sha256.New()
	h.Write([]byte("HFSRTRIM"))
	h.Write(lease[:])
	h.Write(s.Origin[:])
	h.Write(s.Journal[:])
	h.Write(binary.BigEndian.AppendUint64(nil, seq))
	var id record.UUID
	copy(id[:], h.Sum(nil))
	return id
}
