package fsservice

import (
	"errors"
	"os"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Task i65: reserve creates its file (O_CREATE|O_EXCL) and writes the 104
// bytes in a second step. A SIGKILL between the two leaves an empty
// reservation file; the create was never acknowledged and no frame can name
// that allocation. The volume confirmed earlier saves and must reopen.

// plantReservation creates name in the reservation root with size bytes.
func (f *fixture) plantReservation(name string, size int) {
	f.t.Helper()
	file, err := f.c.Reservations.Open(f.t.Context(), name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		f.t.Fatal(err)
	}
	if size > 0 {
		if _, err = file.WriteAt(f.t.Context(), make([]byte, size), 0); err != nil {
			f.t.Fatal(err)
		}
	}
	if err = file.Close(); err != nil {
		f.t.Fatal(err)
	}
}

// truncateReservation cuts an existing reservation file to size bytes.
func (f *fixture) truncateReservation(name string, size int64) {
	f.t.Helper()
	file, err := f.c.Reservations.Open(f.t.Context(), name, os.O_WRONLY, 0)
	if err != nil {
		f.t.Fatal(err)
	}
	if err = file.Truncate(f.t.Context(), size); err != nil {
		f.t.Fatal(err)
	}
	if err = file.Close(); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) stopService() {
	f.t.Helper()
	if err := f.service.Close(); err != nil {
		f.t.Fatal(err)
	}
	f.service = nil
}

func TestAbandonedEmptyReservationReopens(t *testing.T) {
	for _, backend := range []string{"os", "sim"} {
		t.Run(backend, func(t *testing.T) {
			f := setup(t, backend)
			f.start()
			a := f.create(f.c.Storage.Root, "a")
			f.ok(fsapi.Command{Operation: fsapi.Write, Handle: a.Handle, Data: []byte("acked")})
			f.stopService()
			abandoned := uid(0x4242)
			name := "allocation-" + abandoned.String() + ".hfr"
			f.plantReservation(name, 0)
			f.workspace()
			f.start()
			if !f.service.allocations[fsapi.ObjectID{Home: f.c.Storage.Volume, Allocation: abandoned}] {
				t.Fatal("abandoned allocation not held: it could be handed out again")
			}
			l := f.ok(fsapi.Command{Operation: fsapi.Lookup, Parent: f.c.Storage.Root, Name: "a"})
			h := f.ok(fsapi.Command{Operation: fsapi.Open, Object: l.Attr.Object, Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly}})
			f.data(h.Handle, []byte("acked"))
			f.create(f.c.Storage.Root, "b")
			f.stopService()
			// Preserved, and the next start accepts it again.
			if _, err := f.c.Reservations.Stat(t.Context(), name); err != nil {
				t.Fatal("abandoned reservation not preserved:", err)
			}
			f.workspace()
			f.start()
			f.ok(fsapi.Command{Operation: fsapi.Lookup, Parent: f.c.Storage.Root, Name: "b"})
		})
	}
}

// Real damage stays refused: an empty reservation of an allocation the
// journal names, a torn (short) reservation, and an empty file whose name is
// not a reservation of a valid allocation.
func TestDamagedReservationStillRefused(t *testing.T) {
	cases := []struct {
		name  string
		prep  func(f *fixture, used string)
		wantE error
	}{
		{"journaled allocation emptied", func(f *fixture, used string) { f.truncateReservation(used, 0) }, fsapi.Invalid},
		{"torn reservation", func(f *fixture, _ string) { f.plantReservation("allocation-"+uid(0x4343).String()+".hfr", 50) }, fsapi.Invalid},
		{"empty, bad name", func(f *fixture, _ string) { f.plantReservation("allocation-nope.hfr", 0) }, fsapi.Invalid},
		{"empty, nil allocation", func(f *fixture, _ string) {
			f.plantReservation("allocation-"+fsapi.UUID{}.String()+".hfr", 0)
		}, fsapi.Invalid},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := setup(t, "sim")
			f.start()
			a := f.create(f.c.Storage.Root, "a")
			f.stopService()
			c.prep(f, "allocation-"+a.Attr.Object.Allocation.String()+".hfr")
			f.workspace()
			if _, err := New(t.Context(), f.c); !errors.Is(err, c.wantE) {
				t.Fatalf("damaged reservation admitted or wrong error: %v", err)
			}
		})
	}
}
