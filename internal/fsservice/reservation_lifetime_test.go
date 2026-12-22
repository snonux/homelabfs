package fsservice

import (
	"fmt"
	"os"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/storage"
)

// Task vb5: how many creates a volume accepts in its life. Every limit but
// Limits.Reservations is raised, so nothing else refuses a create first.

func roomyConfig(c *Config, trim bool) {
	c.Segment.MaximumBytes = 1 << 20
	c.Apply.MaxFrames, c.Apply.MaxBytes = 1<<20, 1<<30
	c.Storage.Limits = storage.Limits{Objects: 1 << 16, Entries: 1 << 16, Operations: 1 << 20, Pins: 4096, FileBytes: 64 << 20}
	c.Reclamation = &LocalReclamation{profile: *c.Validation}
	c.Logf = func(string, ...any) {}
	if trim {
		c.Storage.Reuse, c.Storage.Trim = true, true
		c.Storage.IntervalBytes = 4 << 10
		c.Segment.MaximumBytes = 16 << 10
	}
}

// createAndRemove creates an empty file and removes it again, down to its
// reclaim. It returns the create's code.
func createAndRemove(f *fixture, i int) fsapi.Errno {
	f.t.Helper()
	root, name := f.c.Storage.Root, fmt.Sprintf("n%d", i)
	r := f.try(fsapi.Command{Operation: fsapi.Create, Parent: root, Name: name, Mode: 0o666, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}})
	if r.Code != fsapi.OK {
		return r.Code
	}
	f.ok(fsapi.Command{Operation: fsapi.Unlink, Parent: root, Name: name})
	f.ok(fsapi.Command{Operation: fsapi.Release, Handle: r.Handle})
	f.ok(fsapi.Command{Operation: fsapi.Forget, Object: r.Attr.Object, Count: 1})
	return fsapi.OK
}

// restart stops the service cleanly and starts it again: with Reuse on in
// the same workspace, else in a new one.
func (f *fixture) restart() {
	f.t.Helper()
	if err := f.service.Close(); err != nil {
		f.t.Fatal(err)
	}
	f.service = nil
	if f.c.Storage.Reuse {
		f.counter++
		f.c.Workspace.ID = uid(f.counter)
	} else {
		f.workspace()
	}
	f.start()
}

// TestCreatesPastReservationLimit: a volume accepts more creates in its life
// than Limits.Reservations when the files are removed again, in one run and
// over restarts, with Trim on and off. The limit is 200; with
// HFS_VB5_DEFAULT=1 it is the default 4,096 (about two minutes).
func TestCreatesPastReservationLimit(t *testing.T) {
	for _, trim := range []bool{false, true} {
		for _, restarts := range []int{0, 3} {
			t.Run(fmt.Sprintf("trim=%v/restarts=%d", trim, restarts), func(t *testing.T) {
				t.Parallel()
				f := setup(t, "os")
				roomyConfig(&f.c, trim)
				if os.Getenv("HFS_VB5_DEFAULT") == "" {
					f.c.Limits.Reservations = 200
				}
				f.start()
				limit := f.service.config.Limits.Reservations
				every := (limit + limit/4) / (restarts + 1)
				for i := range limit + limit/4 {
					if i > 0 && i%every == 0 && restarts > 0 {
						f.restart()
					}
					code := createAndRemove(f, i)
					if code == fsapi.OK {
						continue
					}
					f.restart()
					t.Fatalf("create %d of the volume's life: %v (Limits.Reservations %d, every earlier file removed); after a restart: %v", i+1, code, limit, createAndRemove(f, i))
				}
				if st := f.service.Trim(); trim && storage.MarkSequence(st.Anchor) == 0 {
					t.Fatalf("fixture: nothing was trimmed: %+v", st)
				}
			})
		}
	}
}
