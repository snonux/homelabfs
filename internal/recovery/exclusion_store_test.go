package recovery_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
)

func TestRestartProofRetryAfterFurtherRevocation(t *testing.T) {
	w := newWorld(t)
	w.crash()
	hints := recovery.Hints{Pointer: &recovery.Pointer{Authority: w.hash, Sequencer: nodeC, Partner: nodeB}}
	h := w.harness(hints)
	cfg := inventoryConfig(w, h, hints)
	failure := errors.New("proof sync failed")
	attempts := map[record.Hash]int{}
	cfg.SaveExclusion = func(_ context.Context, hash record.Hash, raw []byte) error {
		proof, err := segment.DecodeExclusionAttestation(raw)
		if err != nil || sha256.Sum256(raw) != hash || len(proof.Revocations) != countOf(w.log, "scan")+1 {
			t.Fatalf("proof %+v %v, trace %v", proof, err, w.log)
		}
		raw[0] ^= 1
		attempts[hash]++
		if attempts[hash] == 1 {
			return failure
		}
		return nil
	}
	lists := 0
	cfg.ListStreams = func(context.Context) ([]record.OriginStream, error) {
		lists++
		return []record.OriginStream{w.stream}, nil
	}
	m, err := recovery.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		s, err := m.Run(w.ctx)
		if !errors.Is(err, failure) || s.Phase != recovery.LocalVerify || s.RecoveryReady || lists != i || countOf(w.log, "scan") != i || contains(w.log, "reconcile") {
			t.Fatalf("pass %d: %+v %v, listed %d, trace %v", i, s, err, lists, w.log)
		}
	}
	if s, err := m.Run(w.ctx); err != nil || s.Phase != recovery.Serving || lists != 2 || len(attempts) != 2 {
		t.Fatalf("last pass: %+v %v listed %d attempts %v", s, err, lists, attempts)
	}
}
