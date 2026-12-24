package fsservice

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/apply"
	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/index"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/storage"
)

// The repair of a torn tail (task 9c5, docs/design/Torn-tail-repair.md): an
// operator cuts half a frame off the end of the owner journal, so that a volume
// that a kill or a power cut left with one starts again. The service itself never
// does it: New refuses such a journal, and configure refuses a Repair callback.
//
// The caller holds the volume's lock from before its first read to the end (C1).

// TailRefused is a repair that did not begin or stopped before the cut. The
// journal is as it was.
type TailRefused struct {
	Condition int // the number in the design, C1 to C10
	Err       error
	// Evidence: the files of the evidence may exist, perhaps in part.
	Evidence bool
}

func (r *TailRefused) Error() string {
	end := "Nothing was changed; keep the volume."
	if r.Evidence {
		end = "The journal was not changed; keep the volume."
	}
	return fmt.Sprintf("torn tail repair refused: C%d: %v. %s", r.Condition, r.Err, end)
}

func (r *TailRefused) Unwrap() error { return r.Err }

func refuseTail(condition int, format string, args ...any) error {
	return &TailRefused{Condition: condition, Err: fmt.Errorf(format, args...)}
}

// TailPlan is one exact cut and everything that was read to allow it. Its digest
// changes with any of it, so a confirmed plan is the one that is carried out.
type TailPlan struct {
	Volume string `json:"volume"`
	// Segment is cut from Size to Boundary bytes; both files of the evidence and
	// Segment are relative to the volume's source root.
	Segment      string      `json:"segment"`
	Boundary     int64       `json:"boundary"`
	Size         int64       `json:"size"`
	Sequence     uint64      `json:"torn_sequence"`
	TailSHA256   string      `json:"tail_sha256"`
	BeforeSHA256 string      `json:"sha256_before_boundary"`
	LastSequence uint64      `json:"last_whole_sequence"`
	LastSHA256   string      `json:"last_whole_sha256"`
	Evidence     string      `json:"evidence"`
	Record       *TailRecord `json:"index_record"`
	Digest       string      `json:"plan_digest,omitempty"`
}

// KeptStore is the workspace that workspaces/REUSE names: a start with Reuse on
// serves from it. After a trim it holds the only copy of the older history.
type KeptStore struct {
	Name string
	Data storage.Filesystem // its data root
}

// TailRecord is the kept index record a plan was checked against, nil in a plan
// without one (no KeptStore): then C7 and C8 had nothing to read.
type TailRecord struct {
	Store         string `json:"kept_store"`
	Epoch         uint64 `json:"checkpoint"`
	Through       uint64 `json:"through"`
	ThroughSHA256 string `json:"through_sha256"`
	Floor         uint64 `json:"floor"`
	NextFloor     uint64 `json:"next_floor"`
	Guard         bool   `json:"guard"`
	// Anchor is the frame after which the journal is read, 0 for genesis. It is
	// above Floor when the commit that raised the floor was lost. It is not in the
	// digest: the cut is the same wherever a trim left the journal's beginning.
	Anchor uint64 `json:"-"`
}

// tornTail is what one look at the volume found.
type tornTail struct {
	plan    TailPlan
	end     segment.TornEnd
	options segment.RecoveryOptions
}

// PlanTailRepair is the dry run: it checks C2 to C8 and changes nothing. kept is
// the store a start with Reuse would take, also if Reuse is off now; nil if the
// volume has no pointer to one. The error is segment.ErrNoTornTail or a
// *TailRefused.
func PlanTailRepair(ctx context.Context, c Config, kept *KeptStore) (TailPlan, error) {
	if err := admitTailRepair(&c); err != nil {
		return TailPlan{}, err
	}
	t, err := lookAtTail(ctx, &c, kept)
	return t.plan, err
}

// RepairTail carries out the plan with the digest confirm, or refuses. After a
// nil error the cut is durable. After segment.ErrCutNotDurable it may not be.
// It does not start the volume: the next start decides about it as always.
func RepairTail(ctx context.Context, c Config, kept *KeptStore, confirm string) (TailPlan, error) {
	if err := admitTailRepair(&c); err != nil {
		return TailPlan{}, err
	}
	t, err := lookAtTail(ctx, &c, kept)
	if err != nil {
		return t.plan, err
	}
	if t.plan.Digest != confirm {
		return t.plan, refuseTail(10, "the plan has digest %s now, and %s was confirmed", t.plan.Digest, confirm)
	}
	// J0 for the whole journal. What was read may be only in the cache of a
	// killed process; nothing may rest on it before it is durable.
	if _, err = segment.SyncAfter(ctx, c.Source, c.Stream, c.Segment.Recovery.Limits, 0); err != nil {
		return t.plan, refuseTail(9, "the journal cannot be synced: %w", err)
	}
	if err = c.repairPoint(ctx, failpoint.RepairSynced); err != nil {
		return t.plan, refuseTail(9, "%w", err)
	}
	again, err := lookAtTail(ctx, &c, kept)
	if err != nil {
		return t.plan, refuseTail(9, "after the sync of the journal the same look says: %w", err)
	}
	if again.plan.Digest != confirm {
		return t.plan, refuseTail(9, "after the sync of the journal the plan has digest %s, and %s was confirmed", again.plan.Digest, confirm)
	}
	return t.plan, again.carryOut(ctx, &c)
}

// carryOut keeps the evidence, cuts, and reads the journal once more.
func (t tornTail) carryOut(ctx context.Context, c *Config) error {
	note, err := json.MarshalIndent(t.plan, "", "  ")
	if err != nil {
		return refuseTail(10, "%w", err)
	}
	step := func(name string) error { return c.repairPoint(ctx, failpoint.Name("repair."+name)) }
	if err = t.end.PreserveTail(ctx, c.Source, t.plan.Evidence, append(note, '\n'), step); err != nil {
		return &TailRefused{Condition: 10, Err: fmt.Errorf("the evidence is not durable: %w", err), Evidence: true}
	}
	err = t.end.CutTail(ctx, c.Source, c.Stream, t.plan.Evidence, step, c.Logf)
	switch {
	case errors.Is(err, segment.ErrCutNotDurable):
		return err
	case err != nil:
		return &TailRefused{Condition: 10, Err: fmt.Errorf("the tail was not cut: %w", err), Evidence: true}
	}
	ctx = context.WithoutCancel(ctx) // the cut is made: say what came of it
	r, err := segment.Recover(ctx, segment.ReadOnly(c.Source), c.Stream, t.options)
	if err != nil {
		return fmt.Errorf("the cut is durable, but the journal does not read cleanly after it: %w", err)
	}
	if last := r.Segments[len(r.Segments)-1]; r.Next != t.end.Sequence || last.Name != t.end.Name || last.Size != t.end.Boundary {
		return fmt.Errorf("the cut is durable, but the journal ends at frame %d in %s with %d bytes after it", r.Next-1, last.Name, last.Size)
	}
	return c.repairPoint(ctx, failpoint.RepairDone)
}

func (c *Config) repairPoint(ctx context.Context, name failpoint.Name) error {
	if c.Storage.Failpoints == nil {
		return nil
	}
	return c.Storage.Failpoints.Hit(ctx, name)
}

// admitTailRepair is C2. A partner of a replicated volume may hold an acceptance
// of the torn frame, which the owner's files do not show.
func admitTailRepair(c *Config) error {
	switch {
	case c.Protocol != nil || c.Validation == nil:
		return refuseTail(2, "only the disposable single-server profile is repaired; on a replicated volume a partner may have accepted the torn frame")
	case c.Stream.Kind != 1:
		return refuseTail(2, "only the owner stream is repaired, not a stream of kind %d", c.Stream.Kind)
	case c.Storage.Closure != nil:
		return refuseTail(2, "the volume takes part in closures with other volumes")
	}
	if !c.Workspace.ID.Valid() {
		c.Workspace.ID = c.Stream.Volume // configure wants one; the repair makes no workspace
	}
	if err := configure(c); err != nil {
		return refuseTail(2, "the service configuration is not admitted: %w", err)
	}
	return nil
}

// lookAtTail checks C3 to C8 and writes the plan. It changes nothing.
func lookAtTail(ctx context.Context, c *Config, kept *KeptStore) (t tornTail, err error) {
	a, evidence, err := anchorOfTail(ctx, c, kept)
	if err != nil {
		return t, err
	}
	t.options = recoveryFrom(c.Segment.Recovery, a.mark)
	t.end, err = segment.InspectTail(ctx, c.Source, c.Stream, c.Authority.OwnerIncarnation, t.options)
	var bad *segment.TailRefusal
	switch {
	case errors.Is(err, segment.ErrNoTornTail):
		return t, err
	case errors.As(err, &bad):
		return t, refuseTail(bad.Condition, "%w", err)
	case err != nil:
		return t, refuseTail(4, "%w", err)
	}
	if evidence != nil {
		if err = t.checkRecord(ctx, c, a); err != nil {
			return t, err
		}
		if err = evidence.CheckTorn(); err != nil {
			return t, refuseTail(8, "%w", err)
		}
	}
	return t, t.makePlan(c, kept, evidence, a.mark)
}

// anchorOfTail is C3 with the strict reader of C7. Only a volume without a pointer
// has no evidence. A start writes the pointer to a store that it can serve, so an
// empty workspace behind it is a loss, and so is a trimmed journal without one.
func anchorOfTail(ctx context.Context, c *Config, kept *KeptStore) (a anchorChoice, evidence *storage.KeptEvidence, err error) {
	if kept == nil {
		first, err := segment.FirstRetained(ctx, c.Source, c.Stream, c.Segment.Recovery.Limits)
		if err == nil && first > 1 {
			return a, nil, refuseTail(3, "the journal was trimmed and begins at frame %d, and workspaces/REUSE names no kept store", first)
		}
		return a, nil, nil // an error is one of the journal, which InspectTail meets again
	}
	var unread error
	a, err = chooseAnchor(ctx, c, kept.Data, func(ctx context.Context, data storage.Filesystem) (index.Checkpoint, bool, error) {
		e, found, err := storage.ReadKeptEvidence(ctx, data, c.Storage)
		if err == nil && !found {
			err = errors.New("the workspace holds no store")
		}
		unread, evidence = err, &e
		return e.Record, found, err
	})
	switch {
	case unread != nil:
		return a, nil, refuseTail(7, "the index record of the kept store %s cannot be read, so it does not say how far the journal was acknowledged: %w", kept.Name, unread)
	case err != nil:
		return a, nil, refuseTail(3, "%w", err)
	}
	return a, evidence, nil
}

// checkRecord is C7: the index names no frame at or after the torn one, and the
// journal has the exact frame that it names.
func (t tornTail) checkRecord(ctx context.Context, c *Config, a anchorChoice) error {
	rec, n := a.record, t.end.Sequence
	want, through, anchor := apply.FrameOf(rec.Through), storage.MarkSequence(rec.Through), storage.MarkSequence(a.mark)
	if through >= n {
		return refuseTail(7, "checkpoint %d names frame %d, and frame %d is torn. It may have been acknowledged, or an earlier start redid it before it was synced; the files do not show which", rec.Epoch, through, n)
	}
	have := apply.FrameOf(a.mark) // its frame is in no file any more
	if through != anchor {
		var err error
		if have, err = t.end.FrameAt(ctx, c.Source, through); err != nil {
			return refuseTail(7, "checkpoint %d names frame %d: %w", rec.Epoch, through, err)
		}
	}
	if have != want { // an owner frame has no reporter, so there is no pointer to compare
		return refuseTail(7, "checkpoint %d names frame %d with SHA-256 %x, and that frame of the journal has %x", rec.Epoch, through, want.SHA256, have.SHA256)
	}
	return nil
}

func (t *tornTail) makePlan(c *Config, kept *KeptStore, evidence *storage.KeptEvidence, anchor index.Mark) error {
	e := t.end
	t.plan = TailPlan{
		Volume: c.Stream.Volume.String(), Segment: e.Name, Boundary: e.Boundary, Size: e.Size, Sequence: e.Sequence,
		TailSHA256: hex.EncodeToString(e.SHA256[:]), BeforeSHA256: hex.EncodeToString(e.Prefix[:]),
		LastSequence: e.Last.Position.Sequence, LastSHA256: hex.EncodeToString(e.Last.SHA256[:]),
		Evidence: e.EvidencePath(c.Stream),
	}
	if evidence != nil {
		rec := evidence.Record
		t.plan.Record = &TailRecord{
			Store: kept.Name,
			Epoch: rec.Epoch, Through: storage.MarkSequence(rec.Through), ThroughSHA256: hex.EncodeToString(rec.Through.Frame.SHA256[:]),
			Floor: storage.MarkSequence(rec.Floor), NextFloor: storage.MarkSequence(rec.NextFloor), Guard: evidence.Guard(),
			Anchor: storage.MarkSequence(anchor),
		}
	}
	raw, err := json.Marshal(t.plan)
	if err != nil {
		return refuseTail(10, "%w", err)
	}
	sum := sha256.Sum256(raw)
	t.plan.Digest = hex.EncodeToString(sum[:])
	return nil
}

// TailRunbook is the page an operator needs when a start refuses half a frame.
const TailRunbook = `docs/NFS-guest-path.md, "Half a frame at the end of the journal"`

// tornHelp adds to a start's refusal of a torn tail what to do about it. A
// replicated volume gets none: nothing repairs it yet.
func (s *Service) tornHelp(err error) error {
	var torn *segment.TornTail
	if s.config.Validation == nil || !errors.As(err, &torn) {
		return err
	}
	return fmt.Errorf("%w; the last frame of the journal is not whole, and no start cuts it: keep the volume and follow %s", err, TailRunbook)
}
