package apply

import (
	"fmt"
	"maps"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/storage"
)

// The suffix plan of storage step S6b (task m65;
// docs/design/Storage-core-S6b-plan.md section 1): from the selected
// frames after the kept record's mark, with the duplicate rule of
// redoSuffix, the set X of objects whose payload an applied op changes,
// per object its Truncates and its Create and Reclaim, and the suffix
// end mark. Op indices are frame sequences. It is built from the records
// alone, before the redo changes anything.

// payloadEffect is what one selected frame does to a payload.
type payloadEffect struct {
	kind   storage.Kind // Create, Write, Truncate, Reclaim, or 0: none
	object fsapi.ObjectID
	size   uint64
}

// planFrame is one selected frame after the mark, as the plan sees it.
type planFrame struct {
	sequence  uint64
	operation fsapi.UUID
	identity  [32]byte
	effect    payloadEffect
}

// frameEffect reads the payload effect of one selected frame from its
// record (and, for a Commit or an INSTALL, its prior frame).
func frameEffect(h history, n int) (payloadEffect, error) {
	e := h.entries[h.selected[n]]
	var args any
	switch p := e.Record.Payload.(type) {
	case record.Commit:
		m, err := prior(h, e, p.Mutation)
		if err != nil {
			return payloadEffect{}, err
		}
		mu, ok := m.Record.Payload.(record.Mutation)
		if !ok {
			return payloadEffect{}, fmt.Errorf("%w: commit without its mutation", fsapi.Invalid)
		}
		args = mu.Intent.Arguments
	case record.Install:
		if p.Outcome != 1 || p.Prepare == nil {
			return payloadEffect{}, nil
		}
		m, err := prior(h, e, p.Prepare.Prepare)
		if err != nil {
			return payloadEffect{}, err
		}
		prep, ok := m.Record.Payload.(record.Prepared)
		if !ok {
			return payloadEffect{}, fmt.Errorf("%w: install without its prepare", fsapi.Invalid)
		}
		args = prep.Operation.Intent.Arguments
	case record.Reclaim:
		return payloadEffect{kind: storage.Reclaim, object: p.Object}, nil
	default:
		return payloadEffect{}, nil
	}
	switch a := args.(type) {
	case record.Create:
		return payloadEffect{kind: storage.Create, object: a.Object}, nil
	case record.Write:
		return payloadEffect{kind: storage.Write, object: a.Object}, nil
	case record.Truncate:
		return payloadEffect{kind: storage.Truncate, object: a.Object, size: a.Size}, nil
	}
	return payloadEffect{}, nil
}

// suffixFrames lists the selected frames after the selected index
// through, with their identities and payload effects.
func suffixFrames(h history, through int) ([]planFrame, error) {
	var out []planFrame
	for n := through + 1; n < len(h.selected); n++ {
		e := h.entries[h.selected[n]]
		id, err := effectIdentity(e.Record)
		if err != nil {
			return nil, err
		}
		eff, err := frameEffect(h, n)
		if err != nil {
			return nil, fmt.Errorf("suffix plan, sequence %d: %w", e.Reference.Position.Sequence, err)
		}
		out = append(out, planFrame{sequence: e.Reference.Position.Sequence, operation: e.Record.Header.Operation, identity: id, effect: eff})
	}
	return out, nil
}

// buildPlan is the suffix plan over the frames, for the volume: a frame
// whose operation identity is already seen is a duplicate the redo skips,
// so the plan counts none of its effects (M-l). seen is not changed.
func buildPlan(frames []planFrame, seen map[fsapi.UUID][32]byte, volume fsapi.UUID, end storage.RedoEnd) (storage.RedoPlan, error) {
	seen = maps.Clone(seen)
	plan := storage.RedoPlan{Frames: len(frames), End: end, Objects: map[fsapi.ObjectID]*storage.PlanObject{}}
	for _, f := range frames {
		old, duplicate := seen[f.operation]
		if duplicate && old != f.identity {
			return storage.RedoPlan{}, fmt.Errorf("%w: operation identity reused with different effect", fsapi.Stale)
		}
		seen[f.operation] = f.identity
		eff := f.effect
		if duplicate || eff.kind == 0 || eff.object.Home != volume {
			continue
		}
		o := plan.Objects[eff.object]
		if o == nil {
			o = &storage.PlanObject{Create: -1, Reclaim: -1}
			plan.Objects[eff.object] = o
		}
		op := int(f.sequence)
		switch eff.kind {
		case storage.Create:
			o.Create = op
		case storage.Reclaim:
			o.Reclaim = op
		case storage.Truncate:
			o.Truncates = append(o.Truncates, storage.PlanTruncate{Op: op, Size: eff.size})
		}
	}
	return plan, nil
}

// suffixPlan is the plan of the redo after the selected index through.
func suffixPlan(h history, through int, seen map[fsapi.UUID][32]byte, volume fsapi.UUID) (storage.RedoPlan, error) {
	frames, err := suffixFrames(h, through)
	if err != nil {
		return storage.RedoPlan{}, err
	}
	var end storage.RedoEnd
	if last := len(h.selected) - 1; last > through {
		ref := h.entries[h.selected[last]].Reference
		end = storage.RedoEnd{Sequence: ref.Position.Sequence, Frame: ref.SHA256, Chain: h.prefixes[last]}
	}
	return buildPlan(frames, seen, volume, end)
}
