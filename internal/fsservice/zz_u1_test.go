package fsservice

import (
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/storage"
)

// Reviewer probe; not committed. Writes only, no reservation takes part in
// the failure: a floored Trim volume blocks right after an append, is closed
// normally (no crash at all) and started again.
func TestZZU1AfterBlockedAppend(t *testing.T) {
	refused, floored := 0, 0
	for _, warm := range []int{40, 60, 80, 100, 121, 143, 160, 177} {
		f := setup(t, "os")
		f.c.Storage.Reuse, f.c.Storage.Trim = true, true
		f.c.Storage.IntervalBytes = 1 << 10
		f.c.Segment.MaximumBytes = 4 << 10
		armed := false
		f.c.Segment.Failpoint = func(p string) error {
			if armed && p == "before-sync" { // MUTATION and COMMIT are in the file
				armed = false
				return errors.New("boundary")
			}
			return nil
		}
		f.start()
		h := f.ok(fsapi.Command{Operation: fsapi.Create, Parent: f.c.Storage.Root, Name: "a", Mode: 0o666, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}}).Handle
		for i := range warm {
			f.ok(fsapi.Command{Operation: fsapi.Write, Handle: h, Offset: int64(i), Data: []byte{1}})
		}
		armed = true
		r := f.request(fsapi.Command{Operation: fsapi.Write, Handle: h, Data: []byte{9}})
		if r.Code == fsapi.OK || f.service.State() != Blocked {
			t.Fatal("fixture: not blocked", r.Code)
		}
		if storage.MarkSequence(f.service.Trim().Anchor) > 0 {
			floored++
		}
		cerr := f.service.Close()
		f.service = nil
		f.counter++
		f.c.Workspace.ID = uid(f.counter)
		s, err := New(t.Context(), f.c)
		if err != nil {
			refused++
			fmt.Printf("warm %d: close %v; start refused: %v\n", warm, cerr, err)
			continue
		}
		f.service = s
	}
	fmt.Printf("floored %d, refused %d of 8\n", floored, refused)
}
