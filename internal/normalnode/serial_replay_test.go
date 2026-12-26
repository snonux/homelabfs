package normalnode

import (
	"bytes"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

func TestSerialSealReplayReceipt(t *testing.T) {
	_, a, x, s := firstSealInput(t, 9819)
	refuse := func(s recovery.Submission) {
		t.Helper()
		n := a.serial.Next()
		out, err := a.replayFirstSerialSeal(t.Context(), x, s)
		if err != nil || out.Durable || out.Hold == recovery.Running || len(out.Seal) != 0 || n != a.serial.Next() {
			t.Fatalf("unexpected replay %+v %v", out, err)
		}
	}
	refuse(s)
	first, err := a.firstSerialSeal(t.Context(), x, s, record.Time{Seconds: 7})
	if err != nil || !first.Durable {
		t.Fatal("seal", err)
	}
	n := a.serial.Next()
	bad := s
	bad.Reports = nil
	refuse(bad)
	for range 2 {
		out, err := a.replayFirstSerialSeal(t.Context(), x, s)
		if err != nil || !out.Durable || !bytes.Equal(first.Seal, out.Seal) || n != a.serial.Next() {
			t.Fatalf("reply %+v %v", out, err)
		}
		out.Seal[0] ^= 1
	}
	a.firstReceipt = nil
	refuse(s)
}
