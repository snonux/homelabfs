package normalnode

import (
	"context"
	"encoding/hex"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

type restartActivations struct {
	record coord.ActivationRecord
	seen   []record.UUID
	change func(*coord.ActivationRecord)
	err    error
}

func (r *restartActivations) GetActivation(_ context.Context, v record.UUID) (coord.ActivationRecord, error) {
	r.seen = append(r.seen, v)
	got := r.record
	got.Activation.Volume = v
	if r.change != nil {
		r.change(&got)
	}
	return got, r.err
}
func hintReader(a record.NormalAuthority) *restartActivations {
	text := func(b byte) string { h := record.Hash{b}; return hex.EncodeToString(h[:]) }
	act := coord.Activation{Format: 1, Cluster: a.Cluster, Attempt: id(51), Authority: text(52), Manifest: text(53),
		Sequencer: coord.Launch(a.OwnerPartner), Partner: coord.Launch(a.Sequencer), Lineage: []string{text(54)}}
	return &restartActivations{record: coord.ActivationRecord{Revision: 99, Activation: act}}
}

func TestRestartActivationWidensWait(t *testing.T) {
	a := restartAuthority()
	n := proofNode(t, a)
	f := &fakeRestart{}
	cfg := f.config()
	reader := hintReader(a)
	cfg.Activations = reader
	cfg.Previous = n.PreviousLaunch
	cfg.Store, cfg.RecordExclusion, cfg.ListAfterExclusion = nil, true, true
	cfg.Streams = func(context.Context, record.NormalAuthority, record.Launch) ([]record.OriginStream, error) {
		t.Fatal("read an old journal without revocation")
		return nil, nil
	}
	s, err := n.RunRestart(t.Context(), cfg)
	if err != nil || s.Hold != recovery.Waiting || s.Reason != recovery.ReasonExclusion ||
		!slices.Equal(reader.seen, []record.UUID{a.Volumes[0].Volume}) || len(f.asked) != 1 ||
		!slices.Equal(f.asked[0], []record.UUID{a.Sequencer.Node, a.OwnerPartner.Node}) {
		t.Fatalf("status %+v err %v, reads %v peers %v", s, err, reader.seen, f.asked)
	}
}

func TestRestartActivationConsistency(t *testing.T) {
	a := restartAuthority()
	v := a.Volumes[0]
	v.Volume = id(21)
	a.Volumes = append(a.Volumes, v)
	reader := hintReader(a)
	p, err := restartPointer(t.Context(), reader, a, id(2))
	if err != nil || p == nil || p.Sequencer != a.OwnerPartner.Node || p.Partner != a.Sequencer.Node || p.Authority != (record.Hash{52}) ||
		!slices.Equal(reader.seen, []record.UUID{id(13), id(21)}) {
		t.Fatalf("%v %v %v", p, err, reader.seen)
	}
	for _, change := range []func(*coord.ActivationRecord){
		func(r *coord.ActivationRecord) { r.Revision++ },
		func(r *coord.ActivationRecord) { r.Activation.Attempt = id(55) },
		func(r *coord.ActivationRecord) { r.Activation.Partner.Incarnation = id(56) },
		func(r *coord.ActivationRecord) { r.Activation.Lineage = []string{r.Activation.Manifest} },
		func(r *coord.ActivationRecord) { r.Activation.Volume = id(13) },
	} {
		reader.change = func(r *coord.ActivationRecord) {
			if r.Activation.Volume == v.Volume {
				change(r)
			}
		}
		if p, err := restartPointer(t.Context(), reader, a, id(2)); err == nil || p != nil {
			t.Fatalf("inconsistent pointer %v %v", p, err)
		}
	}
	reader.change = nil
	reader.err = coord.ErrUnavailable
	if p, err := restartPointer(t.Context(), reader, a, id(2)); p != nil || err != nil {
		t.Fatalf("unreachable: %v %v", p, err)
	}
	reader.err = coord.ErrDenied
	if p, err := restartPointer(t.Context(), reader, a, id(2)); p != nil || !errors.Is(err, coord.ErrDenied) {
		t.Fatalf("denied: %v %v", p, err)
	}
}
