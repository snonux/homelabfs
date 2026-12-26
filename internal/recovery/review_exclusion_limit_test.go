package recovery_test

import (
	"context"
	"encoding/binary"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
)

// The hintless pass filled every entry in the canonical proof. The actual
// sequencer confirms in DISCOVERING but cannot be added to that proof.
// No retry may reconcile using the previous inventory and partial proof.
func TestReviewExclusionOversizeRediscovery(t *testing.T) {
	w := newWorld(t)
	w.crash()
	hints := recovery.Hints{}
	h := w.harness(hints)
	cfg := inventoryConfig(w, h, hints)
	cfg.Streams = []record.OriginStream{w.stream}
	cfg.Admitted = nil
	for i := range segment.MaxExclusionRevocations {
		var id record.UUID
		binary.BigEndian.PutUint64(id[:], uint64(i+1))
		cfg.Admitted = append(cfg.Admitted, id)
		h.excl.reach[id] = record.Launch{Node: id, Incarnation: uid(0xa1)}
	}
	saved := 0
	cfg.SaveExclusion = func(_ context.Context, _ record.Hash, raw []byte) error {
		proof, err := segment.DecodeExclusionAttestation(raw)
		if err != nil || len(proof.Revocations) != segment.MaxExclusionRevocations {
			t.Fatalf("proof count %d %v", len(proof.Revocations), err)
		}
		saved++
		return nil
	}
	m, err := recovery.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		s, err := m.Run(w.ctx)
		if err != nil || s.Phase != recovery.Discovering || s.Hold != recovery.Waiting || s.Reason != recovery.ReasonExclusion ||
			saved != 1 || countOf(w.log, "scan") != 1 || countOf(w.log, "revoke") != i+2 || contains(w.log, "reconcile") {
			t.Fatalf("retry %d: %v %v saved %d, events %v", i, s, err, saved, w.log)
		}
	}
}
