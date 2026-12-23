package fsservice

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// boundPermit is a ControlledPermit that preflights source growth against a
// fixed SourceBytes bound the way the view controller's permit does for an
// effect list without future writes: through ControlledCut.SourceBytesAfter.
type boundPermit struct{ bound int64 }

func (boundPermit) Check(context.Context, *ControlledCut) error { return nil }
func (boundPermit) Close()                                      {}
func (p boundPermit) CheckSource(ctx context.Context, cut *ControlledCut, effects []ControlledEffect) error {
	_, err := cut.SourceBytesAfter(ctx, effects, nil, 0, p.bound)
	return err
}

// TestRecoveredCreatePinIgnoresReleaseReserve: recovery completes a create
// whose mutation was journaled before a crash and whose pin was not, even
// where the release reserve is short (task sv4). The create is planned with
// room to spare and only its mutation is protected, which is the journal a
// crash between the two leaves. SourceBytes is then exactly the catalog with
// that pin: the pin fits, the receipt the reserve would keep for its release
// does not (a catalog filled before mv4, or a lowered bound).
//
// A new admission of the same pin is refused NoSpace there, which is the
// reserve at work. Recovery is not: before sv4 it preflighted the pin like a
// new admission, was refused, and the claim of an already journaled create
// could never be completed. The plain limit still holds for it: one byte
// less and the pin itself does not fit.
func TestRecoveredCreatePinIgnoresReleaseReserve(t *testing.T) {
	f := setup(t, "os")
	f.c.RequireControlledViews = true
	permissions, err := NewUnixPermissions(uid(60))
	if err != nil {
		t.Fatal(err)
	}
	f.c.Permissions = permissions
	f.start()
	profile := *f.c.Validation
	plan, withPin := crashedCreate(t, f)
	// The callbacks run on the service worker, so they report by returning.
	err = f.service.ControlledAdmitted(t.Context(), profile, boundPermit{withPin - 1}, func(ctx context.Context, cut *ControlledCut) error {
		if _, err := cut.ApplyControlled(ctx, plan, true); !errors.Is(err, fsapi.NoSpace) {
			return fmt.Errorf("recovery at %d bytes, one short of the pin: %v, want NoSpace", withPin-1, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	err = f.service.ControlledAdmitted(t.Context(), profile, boundPermit{withPin}, func(ctx context.Context, cut *ControlledCut) error {
		pin := []ControlledEffect{{plan.PinOperation, *plan.Pin}}
		if _, err := cut.SourceBytesAfter(ctx, pin, nil, 0, withPin); !errors.Is(err, fsapi.NoSpace) {
			return fmt.Errorf("a new admission of the pin at %d bytes: %v, want NoSpace for its release's reserve", withPin, err)
		}
		if _, err := cut.ApplyControlled(ctx, plan, true); err != nil {
			return fmt.Errorf("recovery of the journaled create at %d bytes: %w; want its pin protected", withPin, err)
		}
		pinned, err := f.service.controlledPinEvidence(ctx, plan)
		if err != nil || !pinned {
			return fmt.Errorf("pin evidence after recovery: %v %v", pinned, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// crashedCreate leaves the journal of a create that crashed between its
// mutation and its pin, and returns the plan as recovery reads it back with
// the exact source bytes of the catalog once that pin is added.
func crashedCreate(t *testing.T, f *fixture) (ControlledPlan, int64) {
	t.Helper()
	command := fsapi.Command{Mount: f.c.Storage.Volume, Generation: f.c.Workspace.ID, Operation: fsapi.Create, Parent: f.c.Storage.Root, Name: "crashed", Mode: 0660, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}}
	var plan ControlledPlan
	var withPin int64
	err := f.service.ControlledAdmitted(t.Context(), *f.c.Validation, boundPermit{1 << 20}, func(ctx context.Context, cut *ControlledCut) error {
		p, err := cut.PlanControlled(ctx, fsapi.Cred{UID: 1000, GID: 1001, Groups: []uint32{200}}, command, uid(61), fsapi.ObjectID{Home: f.c.Storage.Volume, Allocation: uid(62)}, nil)
		if err != nil {
			return err
		}
		if p.Mutation == nil || p.Pin == nil {
			return fmt.Errorf("the create planned mutation %v and pin %v, want both", p.Mutation != nil, p.Pin != nil)
		}
		plan = p
		if err = f.service.protect(ctx, p.Operation, *p.Mutation); err != nil {
			return err
		}
		withPin, err = cut.sourceBytes(ctx, []ControlledEffect{{p.PinOperation, *p.Pin}}, nil, 0, false, 1<<20)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	// Recovery re-protects the pin only for a plan of an earlier serving
	// generation; in the plan's own it demands the in-memory evidence of a
	// completed apply (ApplyControlled).
	plan.Result.Generation = uid(63)
	// Recovery reads the plan back from where it was persisted: the mutation
	// comes from its record encoding (as controlledvalidation's ledger load
	// did; tag last-9p).
	decoded, err := record.Decode(plan.MutationEncoding)
	if err != nil {
		t.Fatal(err)
	}
	mutation, ok := decoded.Payload.(record.Mutation)
	if !ok {
		t.Fatalf("the plan's mutation encoding holds %T", decoded.Payload)
	}
	plan.Mutation = &mutation
	return plan, withPin
}
