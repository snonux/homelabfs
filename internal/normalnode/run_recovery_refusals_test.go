package normalnode

import (
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

// Each refusal of the recovery says what to do, that nothing may be emptied, and that the
// node has no authority now (O1 and C1 of the review of 4d-4d). None stands behind the text
// of the look at the disk, which advises new, empty directories: here they hold what
// clients were answered. And the look does not call a healthy journal of transactions
// damaged.
func TestARefusalOfTheRecoverySaysWhatToDo(t *testing.T) {
	for _, x := range []struct {
		name, do string
		spoil    func(*powerWorld)
	}{
		{"nobody hands evidence in", "Only a test can hand it in yet", func(w *powerWorld) { w.hide = func(e *runEvidence) { *e = runEvidence{} } }},
		{"a node's disk is missing", "Hand in what is missing or in doubt", func(w *powerWorld) { w.hide = func(e *runEvidence) { e.Disks = e.Disks[:2] } }},
		{"a copy has frames that A's disk lost", "does not choose between two disks", func(w *powerWorld) {
			dir, frames := w.copyTo(roleC)
			if err := w.disks[roleA].Unlink(w.t.Context(), dir+"/"+frames[len(frames)-1]); err != nil {
				w.t.Fatal(err)
			}
		}},
		{"an ordinary write, which is not read yet", "does not read that yet", nil},
	} {
		t.Run(x.name, func(t *testing.T) {
			w := newPowerWorld(t, 103, vfs.Lose)
			if !w.begin() || !w.work(1) {
				t.Fatal("dark")
			}
			if x.spoil == nil {
				w.create("three")
			}
			w.cut(true)
			if x.spoil != nil {
				x.spoil(w)
			}
			look := CheckEarlierData(t.Context(), w.disks[roleA], w.authority)
			if look == nil || strings.Contains(look.Error(), "Damaged") || !strings.Contains(look.Error(), "it is of authority") {
				t.Fatalf("the look at a healthy disk of the authority before: %v", look)
			}
			a := w.nodes[roleA].r
			err := a.Install(w.authority)
			if !errors.Is(err, ErrEarlierData) || !errors.Is(a.Ready(), ErrNotReady) {
				t.Fatalf("%v, ready %v", err, a.Ready())
			}
			for _, word := range []string{x.do, "Do not empty or replace the directories", "has no authority now"} {
				if !strings.Contains(err.Error(), word) {
					t.Errorf("the refusal lacks %q: %v", word, err)
				}
			}
			for _, word := range []string{"new, empty directories", "Damaged", "corruption"} {
				if strings.Contains(err.Error(), word) {
					t.Errorf("the refusal says %q: %v", word, err)
				}
			}
		})
	}
}
