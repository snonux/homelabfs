package fsservice

import (
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Review of r15 slice 4d-2, attack 6: INDETERMINATE and a proof that comes later. One
// write may be answered INDETERMINATE and then as proved, never the other way round, and
// never with two different proofs.

// The holder is stuck, everybody is told INDETERMINATE, the proof comes, and then the
// holder is stuck again (B stays lost): what was proved stays the answer, for the one who
// asks, repeats or cancels; and while it was stuck a cancel decided nothing of its own.
func TestLook4d2AProvedOutcomeStaysBehindAStuckHolder(t *testing.T) {
	f, first, stuck := stuckTx(t)
	stuck.Store(true)
	f.Recheck()
	if out := wait(t, first); !isUncertain(out) {
		t.Fatalf("%+v", out)
	}
	cancel := f.Cancel(f.identity(1)) // asks for ABORT while nobody knows
	if out := wait(t, cancel); !isUncertain(out) {
		t.Fatalf("a cancel behind a stuck holder: %+v", out)
	}
	f.release()
	var proved fsapi.TransactionOutcome
	for deadline := time.Now().Add(time.Minute); ; {
		proved = wait(t, f.GetStatus(f.identity(1)))
		if proved.State == fsapi.Committed || proved.State == fsapi.Aborted {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no proof: %+v", proved)
		}
		time.Sleep(time.Millisecond)
	}
	t.Logf("proved: %v", proved.State)
	// B stays lost: Stuck is still true, and it is asked again and again.
	for round := range 3 {
		f.Recheck()
		for name, c := range map[string]*fsapi.Completion[fsapi.TransactionOutcome]{"status": f.GetStatus(f.identity(1)), "again": f.Execute(f.move()), "cancel": f.Cancel(f.identity(1))} {
			if out := wait(t, c); out.State != proved.State {
				t.Errorf("round %d, %s: %+v after %v", round, name, out, proved.State)
			}
		}
	}
	if err := f.Err(); err != nil {
		t.Fatalf("the service failed: %v", err)
	}
}
