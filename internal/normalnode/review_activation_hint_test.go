package normalnode

import (
	"context"
	"encoding/hex"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

// Give the entire positive local proof and a real launch for just one
// sequencer. Either missing confirmation must keep the inventory closed.
func TestReviewActivationOnePeerCannotExclude(t *testing.T) {
	a := restartAuthority()
	for _, confirmed := range []record.Launch{a.Sequencer, a.OwnerPartner} {
		n := proofNode(t, a)
		cfg := (&fakeRestart{}).config()
		cfg.Excluder = restartProof{confirmed}
		cfg.Store, cfg.RecordExclusion, cfg.ListAfterExclusion = nil, true, true
		cfg.Previous = n.PreviousLaunch
		cfg.Activations = hintReader(a)
		cfg.Streams = func(context.Context, record.NormalAuthority, record.Launch) ([]record.OriginStream, error) {
			t.Fatal("listing with a missing confirmation")
			return nil, nil
		}
		s, err := n.RunRestart(t.Context(), cfg)
		if err != nil || s.Phase != recovery.Excluding || s.Hold != recovery.Waiting || s.Reason != recovery.ReasonExclusion || s.RecoveryReady {
			t.Fatalf("confirmed %v: %+v %v", confirmed, s, err)
		}
	}
}

// Make each activation internally consistent across the volume set. None
// can be used to authorize a restart with impossible roles or a bad binding.
func TestReviewActivationRoleAndBinding(t *testing.T) {
	a := restartAuthority()
	h, err := record.NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	for label, change := range map[string]func(*coord.ActivationRecord){
		"selfPartner":          func(x *coord.ActivationRecord) { x.Activation.Partner.Node = id(2) },
		"unknownA":             func(x *coord.ActivationRecord) { x.Activation.Sequencer.Node = id(20) },
		"sameHashSwappedRoles": func(x *coord.ActivationRecord) { x.Activation.Authority = hex.EncodeToString(h[:]) },
		"wrongCluster":         func(x *coord.ActivationRecord) { x.Activation.Cluster = id(98) },
		"missingRevision":      func(x *coord.ActivationRecord) { x.Revision = 0 },
		"duplicateLineage": func(x *coord.ActivationRecord) {
			x.Activation.Lineage = append(x.Activation.Lineage, x.Activation.Lineage[0])
		},
		"badManifest":  func(x *coord.ActivationRecord) { x.Activation.Manifest = "bad" },
		"otherVersion": func(x *coord.ActivationRecord) { x.Activation.Format++ },
	} {
		r := hintReader(a)
		change(&r.record)
		if p, err := restartPointer(t.Context(), r, a, id(2)); err == nil || p != nil {
			t.Errorf("%s: %+v %v", label, p, err)
		}
	}
}

type reviewSecondActivation struct {
	*restartActivations
	second error
}

func (r reviewSecondActivation) GetActivation(ctx context.Context, v record.UUID) (coord.ActivationRecord, error) {
	if len(r.seen) > 0 {
		if r.second != nil {
			return coord.ActivationRecord{}, r.second
		}
		// A reader may recycle the underlying storage returned on call one.
		r.record.Activation.Lineage[0] = r.record.Activation.Manifest
	}
	return r.restartActivations.GetActivation(ctx, v)
}

func TestReviewActivationDisappearsOrChanges(t *testing.T) {
	a := restartAuthority()
	v := a.Volumes[0]
	v.Volume = id(81)
	a.Volumes = append(a.Volumes, v)
	for _, second := range []error{coord.ErrUnavailable, coord.ErrNotFound, nil} {
		r := reviewSecondActivation{hintReader(a), second}
		p, err := restartPointer(t.Context(), r, a, id(2))
		if p != nil || err == nil || (second != nil && !errors.Is(err, second)) {
			t.Errorf("second %v: %+v %v", second, p, err)
		}
	}
}
