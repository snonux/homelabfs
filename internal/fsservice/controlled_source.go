package fsservice

import (
	"context"
	"math"

	"git.buetow.org/homelabfs/internal/apply"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/storage"
)

// ControlledEffect is one exact planned backing effect, never a source receipt.
type ControlledEffect struct {
	ID      fsapi.UUID
	Payload any
}

// SourceBytesAfter preflights actual catalog primitives and outstanding future
// sparse growth on the sealed worker without copying/allocating payloads.
//
// Every admission but a pure release also keeps room for the HandleRelease
// of each pin that is active afterwards (storage.ProjectedSourceBytes,
// reserveReleases; task mv4): a FORGET or RELEASE of a last reference is
// cleanup the guest cannot be refused, so the operation that takes the pin
// pays for its release, and at the limit only non-cleanup operations meet
// NoSpace. The releases themselves (releaseOnly) are checked against the
// plain limit, which is how they use what was kept for them. So is the pin
// that recovery protects for a plan that was admitted before the crash
// (c.recovered, task sv4): that of a create whose mutation is already
// journaled and in the catalog. The reserve is a rule for new admissions;
// it must not be able to keep recovery from completing an old one.
func (c *ControlledCut) SourceBytesAfter(ctx context.Context, effects []ControlledEffect, future []storage.FutureWrite, extraPins int, maxBytes int64) (int64, error) {
	return c.sourceBytes(ctx, effects, future, extraPins, !c.recovered && !releaseOnly(effects), maxBytes)
}

// SourceBytesUnchanged checks the catalog as it is, with the outstanding
// future writes, against the plain limit: the preflight of a plan that
// journals nothing (task sv4). Such a plan takes none of the room kept for
// pin releases, so it is not refused for a reserve that is short. One is
// short in a catalog that was filled before mv4 or whose bound was lowered,
// and there the no-effect CALLs are what is left to do: reads by name (the
// LOOKUP of an already pinned object) and cleanup that drops no last
// reference (FORGET, RELEASE, SYNC, DESCRIPTION_CLOSE, PROCESS_EXIT).
//
// It is not for a caller that adds obligations without effects: a new write
// reservation is charged with the reserve on (SourceBytesAfter with its
// future write and no effects).
func (c *ControlledCut) SourceBytesUnchanged(ctx context.Context, future []storage.FutureWrite, maxBytes int64) (int64, error) {
	return c.sourceBytes(ctx, nil, future, 0, false, maxBytes)
}

func (c *ControlledCut) sourceBytes(ctx context.Context, effects []ControlledEffect, future []storage.FutureWrite, extraPins int, reserve bool, maxBytes int64) (int64, error) {
	if !c.active || c.service.State() != Serving {
		return 0, fsapi.Unavailable
	}
	image, err := c.service.applied.Store.Export(ctx)
	if err != nil {
		return 0, err
	}
	operations, err := c.sourceOperations(ctx, image, effects)
	if err != nil {
		return 0, err
	}
	return storage.ProjectedSourceBytes(ctx, image, operations, future, extraPins, reserve, c.service.config.Storage.Limits, maxBytes)
}

// plannedRelease returns the HandleRelease that applying a planned FORGET or
// RELEASE will journal, or nil: the same decision as Service.drop, which
// releases the pin with the object's last lookup or handle unless the
// lifetime is pinless or the FORGET is transient. The effect stands in for
// sizing only: drop journals it under a fresh operation UUID of the same
// width.
func (s *Service) plannedRelease(plan ControlledPlan) []ControlledEffect {
	command := plan.Command
	life := s.lifetimes[command.Object]
	if life == nil || plan.TransientForget || s.pinlessLifetime(command.Object) {
		return nil
	}
	if !dropsLastReference(*life, command) {
		return nil
	}
	release := record.HandleRelease{Pin: life.pin, Object: command.Object, ServingGeneration: s.config.Workspace.ID, Incarnation: s.config.Authority.OwnerIncarnation, Reason: 1}
	return []ControlledEffect{{plan.Operation, release}}
}

// dropsLastReference reports whether a valid FORGET or RELEASE takes the
// lifetime's last lookup or handle, the condition under which Service.drop
// journals the pin's release. Any other command, and a FORGET or RELEASE
// that drop would refuse, drops nothing.
func dropsLastReference(life lifetime, command fsapi.Command) bool {
	switch command.Operation {
	case fsapi.Forget:
		return command.Count > 0 && command.Count == life.lookups && life.handles == 0
	case fsapi.Release:
		return life.handles == 1 && life.lookups == 0
	}
	return false
}

// releaseOnly reports a non-empty effect list of nothing but pin releases:
// the cleanup that the release reserve exists for.
func releaseOnly(effects []ControlledEffect) bool {
	for _, effect := range effects {
		if _, ok := effect.Payload.(record.HandleRelease); !ok {
			return false
		}
	}
	return len(effects) > 0
}

func (c *ControlledCut) sourceOperations(ctx context.Context, image storage.Image, effects []ControlledEffect) ([]storage.Operation, error) {
	operations := make([]storage.Operation, 0, len(effects))
	position := image.Position
	for _, effect := range effects {
		if position.Sequence == math.MaxUint64 {
			return nil, fsapi.NoSpace
		}
		position.Sequence++
		op := storage.Operation{ID: effect.ID, Position: position}
		switch payload := effect.Payload.(type) {
		case record.Mutation:
			var err error
			op, err = apply.MutationOperation(ctx, c.service.applied.Store, effect.ID, position, payload)
			if err != nil {
				return nil, err
			}
		case record.HandlePin:
			op.Kind = storage.HandlePin
			op.Object = payload.Object
			op.Participants = []fsapi.UUID{payload.Object.Home}
			op.Pins = []storage.PinChange{{After: storage.Pin{ID: payload.Pin, Object: payload.Object, Generation: payload.ServingGeneration, Incarnation: payload.Incarnation, Active: true}}}
		case record.HandleRelease:
			found := false
			for _, pin := range image.Pins {
				if pin.ID == payload.Pin {
					before := pin
					after := pin
					after.Active = false
					op.Kind = storage.HandleRelease
					op.Object = pin.Object
					op.Participants = []fsapi.UUID{pin.Object.Home}
					op.Pins = []storage.PinChange{{Before: &before, After: after}}
					found = true
					break
				}
			}
			if !found {
				return nil, fsapi.Stale
			}
		default:
			return nil, fsapi.Unsupported
		}
		operations = append(operations, op)
	}
	return operations, nil
}

// checkSourcePlan preflights everything applying the plan will journal: its
// mutation, its pin, and for the FORGET or RELEASE of a last reference the
// pin's release (plannedRelease). The release reserve makes that last check
// pass in every catalog filled under it; where it is refused anyway, the
// refusal comes here, before the plan is protected, and ends the claim as a
// failed plan. Refused only at apply time, as before mv4, it left the claim
// PENDING for good and the session answering WouldBlock.
//
// A plan that journals nothing is passed on with an empty effect list, which
// the permit checks against the plain limit, without the release reserve
// (SourceBytesUnchanged, task sv4).
func (c *ControlledCut) checkSourcePlan(ctx context.Context, plan ControlledPlan) error {
	if !c.service.config.RequireControlledViews {
		return nil
	}
	if c.permit == nil {
		return fsapi.Permission
	}
	if release := c.service.plannedRelease(plan); release != nil {
		return c.permit.CheckSource(ctx, c, release)
	}
	effects := []ControlledEffect{}
	if plan.Mutation != nil {
		effects = append(effects, ControlledEffect{plan.Operation, *plan.Mutation})
	}
	if plan.Pin != nil {
		effects = append(effects, ControlledEffect{plan.PinOperation, *plan.Pin})
	}
	return c.permit.CheckSource(ctx, c, effects)
}
