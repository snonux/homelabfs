package nextview

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// View is what one authority leaves behind. It is no right to serve and names no successor.
type View struct {
	old        record.NormalAuthority
	before     *View // what old itself began with, nil for the empty volume or a checkpoint
	inherited  logicalview.Inherited
	through    uint64
	cut        *record.SelectedRef
	checkpoint *baseline.Baseline
	answers    map[record.UUID]Answer // of the slots after the checkpoint
	last       Answer                 // of slot through
	history    record.Hash            // the name of the slots and the files, without the ledger
	rolledBack bool                   // it, or one before it, came of a rollback (RolledBack)
}

// Answer is the outcome of an earlier call. Slot counts in the authority of Grant. A repeated ID gets Value and is not executed. That
// it is the same request, only the bytes of Grant show, which this does not keep.
type Answer struct {
	Slot      uint64
	Operation record.UUID
	Grant     record.NormalRef
	Origin    record.Launch
	NoEffect  bool
	Value     record.GrantResult
}

func (v *View) answer(s selection.Slot, g record.NormalGrant) {
	v.last = Answer{Slot: s.Serial, Operation: g.Operation, Grant: s.Grant, Origin: g.OriginLaunch, Value: g.Result}
	if s.Outcome == selection.OutcomeNoEffect {
		v.last.NoEffect, v.last.Value = true, g.NoEffectResult
	}
	v.answers[g.Operation] = v.last
}

func (b *builder) finish(ctx context.Context) (*View, error) {
	v := b.view
	var err error
	if v.inherited, err = b.fold.Leave(ctx); err != nil {
		return nil, err
	}
	if v.last.Slot == 0 && v.checkpoint != nil { // nothing after it: its last claim says it
		if err := v.eachArchived(ctx, func(a Answer) { v.last = a }); err != nil {
			return nil, err
		}
	}
	v.history, err = v.sum(b.hash)
	return v, err
}

// Through is the last slot of the old authority, and Cut its certificate. Cut is nil if A
// ended before it made one, or if nothing was ever written.
func (v *View) Through() (uint64, *record.SelectedRef) { return v.through, v.cut }

// Old is the authority that left the view. It must not be changed.
func (v *View) Old() record.NormalAuthority { return v.old }

// Began says whether any authority up to the old one had a slot. A takeover wants one of the authority that it ends, or that this is true of
// what that began with (D1), so behind the first one it always is.
func (v *View) Began() bool { return v.through > 0 || !record.FirstAuthority(v.old) }

// Inherited is what logicalview.Succeed takes. It must not be changed.
func (v *View) Inherited() logicalview.Inherited { return v.inherited }

// Digest names the whole view: B and C must have the same. Behind a second takeover it also binds the history before that. It is made of the two Parts.
func (v *View) Digest() record.Hash { return DigestOf(v.Parts()) }

// DigestOf is the Digest of a view with these Parts.
func DigestOf(history, ledger record.Hash) record.Hash {
	h := sha256.New()
	_, _ = h.Write([]byte("HOMELABFS-SUCCESSOR-VIEW/2\x00"))
	_, _ = h.Write(history[:])
	_, _ = h.Write(ledger[:])
	return record.Hash(h.Sum(nil))
}

// Parts are the name of the history with its files, and that of the ledger. The first does not
// depend on where the node began: the last grant binds every slot before it, through its
// predecessor. The second can differ, as a checkpoint also has the IDs of writes that A dropped
// before it granted them. If only that differs, both nodes go on with Unite.
func (v *View) Parts() (history, ledger record.Hash) { return v.history, v.inherited.LedgerHash() }

// Unite returns v with the IDs and objects of the other node's view too, whose name of the
// history is history. A node of another history is refused.
func (v *View) Unite(history record.Hash, other logicalview.Inherited, limits logicalview.Limits) (*View, error) {
	if history != v.history {
		return nil, fmt.Errorf("nextview: %w: the other node has another history or other files", fsapi.Stale)
	}
	all, err := v.inherited.Unite(other, limits)
	if err != nil {
		return nil, err
	}
	united := *v
	united.inherited = all
	return &united, nil
}

func (v *View) sum(old record.Hash) (record.Hash, error) {
	files, err := baseline.FilesHash(v.inherited.Files)
	if err != nil {
		return record.Hash{}, err
	}
	h := sha256.New()
	_, _ = h.Write([]byte("HOMELABFS-SUCCESSOR-VIEW/1\x00"))
	_, _ = h.Write(old[:])
	_, _ = h.Write(binary.BigEndian.AppendUint64(nil, v.through))
	_, _ = h.Write(v.last.Grant.SHA256[:])
	setting := record.SettingsManifest(v.inherited.NamelessEnd)
	_, _ = h.Write(setting[:])
	if v.last.NoEffect {
		_, _ = h.Write([]byte{2})
	} else {
		_, _ = h.Write([]byte{1})
	}
	_, _ = h.Write(files[:])
	if v.before != nil {
		_, _ = h.Write(v.before.history[:])
	}
	return record.Hash(h.Sum(nil)), nil
}

// RolledBack says that this view, or one that it goes on from, began with a snapshot set. The set has the answers of one authority only, so an ID
// without an answer may be of a call that was done. This is not in the digest.
func (v *View) RolledBack() bool { return v.rolledBack }

// Answer returns what the call with this ID was told or would have been told. False means that
// no slot ever had the ID, if the view is not RolledBack. Of a slot up to the checkpoint it is read from the claims.
func (v *View) Answer(ctx context.Context, id record.UUID) (Answer, bool, error) {
	a, ok := v.answers[id]
	switch {
	case ok:
		return a, true, nil
	case v.before != nil:
		return v.before.Answer(ctx, id)
	case v.checkpoint == nil:
		return a, false, nil
	}
	err := v.eachArchived(ctx, func(old Answer) {
		if old.Operation == id {
			a, ok = old, true
		}
	})
	return a, ok, err
}

func (v *View) eachArchived(ctx context.Context, visit func(Answer)) error {
	return v.checkpoint.EachClaim(ctx, func(c logicalview.Claim) error {
		f, err := record.DecodeNormal(c.Evidence.Result)
		if err != nil {
			return err
		}
		r, ok := f.Payload.(record.NormalResult)
		if !ok || r.Selected != c.Evidence.Selected {
			return fmt.Errorf("%w: the claim of slot %d has the result of another one", fsapi.Stale, c.Stage.Slot.Serial)
		}
		visit(Answer{Slot: c.Stage.Slot.Serial, Operation: c.Stage.Claim, Grant: r.Grant, Origin: c.Stage.OriginLaunch, NoEffect: c.Evidence.NoEffect, Value: r.Value})
		return nil
	})
}

// Succeed opens the view of the next authority c.Authority. That it may follow the old one, by
// its lineage and its fences, others decide; here it only has to be of the same volume, in a
// later epoch, and to keep what the old one said of its settings.
func (v *View) Succeed(ctx context.Context, c logicalview.Config, proof []byte) (*logicalview.Store, error) {
	if err := v.mayPrecede(c.Authority); err != nil {
		return nil, err
	}
	return logicalview.Succeed(ctx, c, v.inherited, proof)
}

func (v *View) mayPrecede(next record.NormalAuthority) error {
	if next.Cluster != v.old.Cluster || next.Closure != v.old.Closure || !record.KeepsSettings(next, v.old) {
		return fmt.Errorf("nextview: %w: another closure, or other settings than the authority before", fsapi.Stale)
	}
	return nil
}

// Replay is Succeed for a view to look at: behind v it repeats every write of c.Authority that r has, and takes no other.
func (v *View) Replay(ctx context.Context, c logicalview.Config, proof []byte, r logicalview.GenesisReplay) (*logicalview.Store, error) {
	if err := v.mayPrecede(c.Authority); err != nil {
		return nil, err
	}
	return logicalview.ReplaySuccessor(ctx, c, v.inherited, proof, r)
}
