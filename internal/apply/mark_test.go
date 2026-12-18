package apply

import (
	"testing"

	"git.buetow.org/homelabfs/internal/index"

	"git.buetow.org/homelabfs/internal/vfs"
)

// TestCheckpointRecordNamesJournalMark (storage step S5, A2): with Reuse
// on every checkpoint record names the journal mark its catalog holds:
// after a replay and Close, the clean record's Through is the last applied
// frame, with the chain digest at it and the slot count. With Reuse off
// the record is as at S4b: no mark.
func TestCheckpointRecordNamesJournalMark(t *testing.T) {
	f := newFixture(t, "sim")
	f.history()
	off, err := f.replay(fresh(t, "sim", vfs.Config{}), fresh(t, "sim", vfs.Config{}), fresh(t, "sim", vfs.Config{}), f.config)
	if err != nil {
		t.Fatal(err)
	}
	if err = off.Store.Close(); err != nil {
		t.Fatal(err)
	}
	if c, ok := off.Store.Committed(); !ok || c.Through != (index.Mark{}) {
		t.Fatalf("reuse off: record names a mark %+v", c.Through)
	}
	for _, backend := range []string{"os", "sim"} {
		t.Run(backend, func(t *testing.T) {
			f := newFixture(t, backend)
			f.config.Storage.Reuse = true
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
