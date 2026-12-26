package fsservice

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Exercise a single supplied timestamp. Refusing to apply it to an existing
// file must happen before the open-existing shortcut, with no side effects.
func TestReview8m5ReservationAndExisting(t *testing.T) {
	f := setup(t, "sim")
	log := &opLog{}
	f.c.Source = loggedFS{f.c.Source, "journal", log}
	f.c.Reservations = loggedFS{f.c.Reservations, "reservation", log}
	f.start()
	log.take()
	at := fsapi.Timestamp{Seconds: -1, Nanoseconds: 999999999}
	c := fsapi.Command{Mount: f.c.Storage.Volume, Operation: fsapi.Create, Parent: f.c.Storage.Root, Name: "review", Mode: 0600, Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly, Create: true}, Attributes: fsapi.Attributes{Atime: &at}}
	reject := func() {
		t.Helper()
		req := fsapi.NewRequest(fsapi.Cred{UID: 1000, GID: 1001})
		if err := f.service.Dispatch(t.Context(), req, c); err != fsapi.Invalid {
			t.Fatalf("admission %v", err)
		}
		if ops := log.take(); len(ops) != 0 {
			t.Fatalf("refusal wrote %v", ops)
		}
	}
	reject()
	c.Flags.Exclusive = true
	r := f.ok(c)
	ops := log.take()
	w, u := slices.Index(ops, "reservation write"), slices.Index(ops, "reservation unlink")
	if w < 0 || u <= w || !slices.Contains(ops[w:u], "journal sync") {
		t.Fatalf("unsafe order %v", ops)
	}
	f.release(r.Handle)
	f.restart()
	log.take()
	c.Flags.Exclusive = false
	at.Seconds = 4
	reject()
	a := f.ok(fsapi.Command{Operation: fsapi.Lookup, Parent: c.Parent, Name: c.Name}).Attr
	if a.Object != r.Attr.Object || a.Atime.Seconds != -1 || a.Atime.Nanoseconds != 999999999 || a.Mtime != r.Attr.Ctime {
		t.Fatalf("after restart %+v", a)
	}
}
