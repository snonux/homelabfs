package normalnode

import (
	"fmt"
	"strings"
	"testing"
)

// Attack (review of cb5): a pass of the loop fails at every step of its publication, also between the rename of the pointer and its sync, and
// the next thing is a set of the same slot. Then the power goes. The set's checkpoint must be the current one on the disk, whole.
func TestReviewCb5SetAfterAHalfPublication(t *testing.T) {
	steps := 0
	for ; reviewHalf(t, steps); steps++ {
	}
	t.Logf("%d steps", steps)
}

func reviewHalf(t *testing.T, k int) bool {
	w := newRetireWorld(t, 8950+uint64(k), 1)
	n, gate := withGate(w.clientWorld, w.p)
	w.fed(2)
	w.mustPass(w.p)
	w.fed(2)
	seen := 0
	step := func(string) error {
		if seen++; seen > k { // and everything behind it, too
			return fmt.Errorf("step %d: %w", k, errInjected)
		}
		return nil
	}
	w.disk.step.Store(&step)
	err := w.p.pass(t.Context())
	w.disk.step.Store(nil)
	if seen <= k {
		if err != nil {
			t.Fatal(err)
		}
		return false
	}
	if err := gate.Close(t.Context(), w.authority.Closure); err != nil {
		t.Fatal(err)
	}
	got, err := n.CheckpointCapturer(gate.generation).Capture(t.Context(), w.authority.Closure)
	if err != nil {
		t.Fatalf("step %d: %v", k, err)
	}
	w.crashed(4)
	if last := w.newest(); digestOf(t, last.manifest) != got.Checkpoint || last.serial() != 4 {
		t.Fatalf("step %d: %d is current", k, last.serial())
	}
	return true
}

// Attack: a claim artifact of an earlier checkpoint, whose claims the view gave up, is damaged. Neither a set of the current checkpoint nor
// one of a newer slot may be captured over it, and none may be told that it was.
func TestReviewCb5SetOverADamagedOldArtifact(t *testing.T) {
	for _, newer := range []bool{false, true} {
		t.Run(fmt.Sprint("newer slot ", newer), func(t *testing.T) {
			w := newRetireWorld(t, 8990, 1)
			n, gate := withGate(w.clientWorld, w.p)
			w.fed(20)
			w.mustPass(w.p)
			old := w.fileOf("claims", nil)
			w.fed(20)
			w.mustPass(w.p)
			if newer {
				w.fed(1)
			}
			hit := damage(t, w.disk.Simulator, old, nil)
			if hit == 0 {
				t.Fatal("nothing damaged")
			}
			if err := gate.Close(t.Context(), w.authority.Closure); err != nil {
				t.Fatal(err)
			}
			got, err := n.CheckpointCapturer(gate.generation).Capture(t.Context(), w.authority.Closure)
			if err == nil {
				t.Fatalf("captured %x over %d damaged files", got.Checkpoint[:4], hit)
			}
			t.Log(err)
		})
	}
}

// Attack: the disk loses a byte of the new baseline right before the pointer moves to its manifest. The set must not get that checkpoint as it
// is; a try again gets it whole. Without the read-back behind the publication (setCapture) no other test here fails.
func TestReviewCb5SetOfANewCheckpointIsReadBack(t *testing.T) {
	w := newRetireWorld(t, 8995, 1)
	n, gate := withGate(w.clientWorld, w.p)
	w.fed(2)
	w.mustPass(w.p)
	before := diskFiles(t, w.disk)
	w.fed(2)
	if err := gate.Close(t.Context(), w.authority.Closure); err != nil {
		t.Fatal(err)
	}
	hit := 0
	step := func(op string) error {
		if hit == 0 && strings.HasPrefix(op, "rename ") && strings.HasSuffix(op, "/CURRENT") {
			hit = damage(t, w.disk.Simulator, w.fileOf("baseline", before), nil)
		}
		return nil
	}
	w.disk.step.Store(&step)
	capturer := n.CheckpointCapturer(gate.generation)
	got, err := capturer.Capture(t.Context(), w.authority.Closure)
	w.disk.step.Store(nil)
	if hit != 1 {
		t.Fatalf("%d files damaged", hit)
	}
	if err == nil {
		t.Fatalf("captured %x with a damaged baseline", got.Checkpoint[:4])
	}
	if got.Checkpoint != ([32]byte{}) {
		t.Errorf("a checkpoint beside %v", err) // no caller takes it today
	}
	if got, err = capturer.Capture(t.Context(), w.authority.Closure); err != nil {
		t.Fatal(err)
	}
	w.crashed(4)
	if last := w.newest(); digestOf(t, last.manifest) != got.Checkpoint || last.serial() != 4 {
		t.Fatalf("%d is current", last.serial())
	}
}
