package daemoncli

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/snapshot/book"
)

// The partner reports LOST even after receiving every repair item.
type reviewLostPartner struct{ book.Link }

func (reviewLostPartner) Ask(context.Context, record.SnapshotAsk) (record.SnapshotAnswer, error) {
	return record.SnapshotAnswer{State: record.SnapshotLost}, nil
}

// Force a reconciliation just after the first clean check. The local pin
// table still contains the cut. Returning it would hide the new warning.
func TestReviewSnapshotPinLossDuringRead(t *testing.T) {
	s := &snapshotCluster{serveCluster: newServeCluster(t), edit: trackSnapshotPins}
	s.begin(withFixedCapture)
	s.hold(uuidN(0x56), s.auth)
	s.wantPins(0, 1)
	a := s.serves[0].snapshot
	a.mu.Lock()
	reader := &snapshotServe{service: a.service, table: a.table}
	a.mu.Unlock()
	reader.checkPins = func() error {
		if err := a.checkPins(); err != nil {
			return err
		}
		if _, err := a.book.Join(t.Context(), reviewLostPartner{}, s.auth); !errors.Is(err, book.ErrMissing) {
			t.Fatalf("partner loss: %v", err)
		}
		return nil
	}
	if pins, err := reader.Pins(); !errors.Is(err, book.ErrPinDoubt) || pins != nil {
		t.Fatalf("lost during query: pins %v, error %v", pins, err)
	}
	reviewRefuseKnownCut(t, a)
	// A is now the records-only partner, with the old cut still available.
	s.restarted(1, 0, withFixedCapture)
	reviewRefuseKnownCut(t, s.serves[0].snapshot)
}

func reviewRefuseKnownCut(t *testing.T, s *snapshotServe) {
	t.Helper()
	if pins, err := s.knownPins(); err != nil || len(pins) != 1 {
		t.Fatalf("missing underlying cut: pins %v, error %v", pins, err)
	}
	if pins, err := s.Pins(); !errors.Is(err, book.ErrPinDoubt) || pins != nil {
		t.Fatalf("warning lost: pins %v, error %v", pins, err)
	}
}
