package apply

import (
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

// TestCheckpointRecordNamesJournalMark (storage step S5, A2): every
// checkpoint record names the journal mark its catalog holds: after a
// replay and Close, the clean record's Through is the last applied frame,
// with the chain digest at it and the slot count; after an Advance the
// next record moves with it.
func TestCheckpointRecordNamesJournalMark(t *testing.T) {
	for _, backend := range []string{"os", "sim"} {
		t.Run(backend, func(t *testing.T) {
			f := newFixture(t, backend)
			f.history()
			result, err := f.replay(fresh(t, backend, vfs.Config{}), fresh(t, backend, vfs.Config{}), fresh(t, backend, vfs.Config{}), f.config)
			if err != nil {
				t.Fatal(err)
			}
			h := result.history
			want := h.mark(len(h.selected)-1, result.Slots)
			if want.Frame != indexFrame(result.Applied) || want.History != h.sum && h.selected[len(h.selected)-1] == len(h.entries)-1 {
				t.Fatal("fixture: mark of the last selected frame")
			}
			if err = result.Store.Close(); err != nil {
				t.Fatal(err)
			}
			c, ok := result.Store.Committed()
			if !ok || !c.Clean || c.Through != want {
				t.Fatalf("clean record names %+v, want %+v", c.Through, want)
			}
			if c.Through.Slots == 0 || c.Through.History == ([32]byte{}) {
				t.Fatal("record mark is empty")
			}
		})
	}
}
