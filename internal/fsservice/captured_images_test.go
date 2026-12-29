package fsservice

import (
	"errors"
	"reflect"
	"runtime"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/txconformance"
)

// Use the original COMPLETE publication. The later RESULT adds an answer
// to the checkpoint but does not publish a second image.
func capturedMove(t *testing.T) TransactionRecovery {
	t.Helper()
	f := openTx(t, nil, nil)
	if got := wait(t, f.Execute(f.move())); got.State != fsapi.Committed {
		t.Fatal(got)
	}
	f.idle()
	cut := f.view.Frontiers().Visible
	if cut == nil {
		t.Fatal("no published transaction")
	}
	state, err := f.view.CheckpointState(t.Context(), *cut)
	if err != nil {
		t.Fatal(err)
	}
	in := firstCheckpoint(t, f)
	if cut.Slot.Serial >= in.Evidence.Checkpoint.Manifest.Cut.Slot.Serial {
		t.Fatal("expected a result after the publication")
	}
	in.Captured = state.Versions[0].Images
	return in
}

func TestCapturedCheckpointImages(t *testing.T) {
	in := capturedMove(t)
	want := in
	want.Captured = nil
	control, err := RecoverTransactions(t.Context(), want)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RecoverTransactions(t.Context(), in); !errors.Is(err, fsapi.Invalid) {
		t.Errorf("two bases: %v", err)
	}
	in.Offered = nil
	got, err := RecoverTransactions(t.Context(), in)
	if err != nil || !reflect.DeepEqual(got.Images(), control.Images()) {
		t.Fatalf("captured and projected recovery differ: %v", err)
	}
	missing := in
	missing.Evidence.Checkpoint = nil
	if _, err := RecoverTransactions(t.Context(), missing); !errors.Is(err, fsapi.Unsupported) {
		t.Errorf("captured without proof: %v", err)
	}
	in.Captured = slices.Clone(in.Captured)
	for i, s := range in.Captured {
		if len(s.Image.Receipts) == 0 {
			continue
		}
		in.Captured[i].Image.Receipts = slices.Clone(s.Image.Receipts)
		in.Captured[i].Image.Receipts[0].SHA256[0] ^= 1
		if _, err := RecoverTransactions(t.Context(), in); !errors.Is(err, fsapi.Stale) {
			t.Errorf("changed original receipt: %v", err)
		}
		return
	}
	t.Fatal("no published receipt")
}

// The captured view of a successor, whose first authority died at each message of a
// transaction. If a COMMIT was decided the successor published it from the plan that it
// read; if not it planned the request itself or aborted it. Then it did work of its own. The
// receipts of the view tell the three apart, and so must the recovery, for the immediate
// successor and for one behind a third authority.
func TestCapturedImagesAfterATakeoverAtEveryMessage(t *testing.T) {
	start, end := messages(t)
	adopted, planned := 0, 0
	for n := start + 1; n <= end; n++ {
		f := openTx(t, nil, nil)
		f.mu.Lock()
		f.at = func(i int) bool { return i >= n }
		f.mu.Unlock()
		f.Execute(f.move())
		for f.moved() < n {
			runtime.Gosched()
		}
		f.down()
		decided := f.log.committedDecision(t)
		if err := f.Restart(); err != nil {
			t.Fatalf("message %d: %v", n, err)
		}
		out := wait(t, f.Execute(f.move()))
		if got := wait(t, f.Execute(f.request(2, fsapi.Rename, one("d/s"), two("own"), txconformance.User, nil))); got.State != fsapi.Committed {
			t.Fatalf("message %d: %+v", n, got)
		}
		f.idle()
		state, err := f.view.CheckpointState(t.Context(), *f.view.Frontiers().Visible)
		if err != nil {
			t.Fatal(err)
		}
		in := checkpointAtEnd(t, f)
		control, err := RecoverTransactions(t.Context(), in)
		if err != nil {
			t.Fatalf("message %d: %v", n, err)
		}
		for _, e := range control.recovered.Effects() {
			switch {
			case e.Transaction.ID.Request.Number == 1 && e.PlannedAt() == 0 && decided:
				adopted++
			case e.PlannedAt() == 1:
				planned++
			default:
				t.Fatalf("message %d, decided %v, %v: request %d is planned by authority %d", n, decided, out.State, e.Transaction.ID.Request.Number, e.PlannedAt())
			}
		}
		in.Captured, in.Offered = state.Versions[0].Images, nil
		got, err := RecoverTransactions(t.Context(), in)
		if err != nil || !reflect.DeepEqual(got.Images(), control.Images()) {
			t.Fatalf("message %d, decided %v: the captured view is refused or differs: %v", n, decided, err)
		}
		if got := wait(t, f.Execute(f.request(3, fsapi.Rename, two("own"), one("third"), txconformance.User, nil))); got.State != fsapi.Committed {
			t.Fatalf("message %d: %+v", n, got)
		}
		f.idle()
		f.down()
		_, later := f.recovery(uid(6), uid(8))
		copy(later.Evidence.Witnesses, in.Evidence.Witnesses)
		want, err := RecoverTransactions(t.Context(), later)
		if err != nil {
			t.Fatal(err)
		}
		later.Evidence.Checkpoint, later.Captured = in.Evidence.Checkpoint, in.Captured
		if got, err := RecoverTransactions(t.Context(), later); err != nil || !reflect.DeepEqual(got.Images(), want.Images()) {
			t.Fatalf("message %d, decided %v, behind a third authority: %v", n, decided, err)
		}
		if n != start+1 && (!decided || adopted != 1) {
			continue // the receipts one by one only for the first of each kind
		}
		for i, s := range in.Captured {
			for j := range s.Image.Receipts {
				bad := in
				bad.Captured = slices.Clone(in.Captured)
				bad.Captured[i].Image.Receipts = slices.Clone(s.Image.Receipts)
				bad.Captured[i].Image.Receipts[j].SHA256[0] ^= 1
				if _, err := RecoverTransactions(t.Context(), bad); !errors.Is(err, fsapi.Stale) {
					t.Fatalf("message %d: changed receipt %d: %v", n, j, err)
				}
			}
		}
	}
	if adopted == 0 || planned <= end-start {
		t.Fatalf("%d adopted, %d planned: both have to occur", adopted, planned)
	}
}
