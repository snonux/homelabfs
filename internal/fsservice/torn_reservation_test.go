package fsservice

import (
	"crypto/sha256"
	"errors"
	"io/fs"
	"os"
	"testing"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Task f65 (d65 F3): a kill inside reserve leaves an unfinished
// allocation-*.hfr. The start removes exactly that shape, when the journal
// does not cite its allocation, with a directory-synced unlink; every other
// bad reservation file still refuses the start.

// reservationBytes is what reserve writes for id and op.
func reservationBytes(id fsapi.ObjectID, op fsapi.UUID) []byte {
	raw := append([]byte(reservationMagic), id.Home[:]...)
	raw = append(raw, id.Allocation[:]...)
	raw = append(raw, op[:]...)
	raw = append(raw, make([]byte, 16)...)
	sum := sha256.Sum256(raw)
	return append(raw, sum[:]...)
}

// tornFixture serves a volume with one created file "kept", stops it and
// plants a reservation file holding raw for an allocation the journal never
// saw. It returns the file name.
func tornFixture(t *testing.T, raw func(fsapi.ObjectID) []byte) (*fixture, string) {
	t.Helper()
	f := setup(t, "sim")
	f.start()
	f.create(f.c.Storage.Root, "kept")
	if err := f.service.Close(); err != nil {
		t.Fatal(err)
	}
	f.service = nil
	id := fsapi.ObjectID{Home: f.c.Storage.Volume, Allocation: uid(4242)}
	name := reservationName(id)
	plant(t, f, name, raw(id))
	f.workspace()
	return f, name
}

// plant writes data as a durable reservation file name.
func plant(t *testing.T, f *fixture, name string, data []byte) {
	t.Helper()
	ctx := t.Context()
	_ = f.c.Reservations.Unlink(ctx, name)
	file, err := f.c.Reservations.Open(ctx, name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) > 0 {
		if _, err = file.WriteAt(ctx, data, 0); err != nil {
			t.Fatal(err)
		}
	}
	if err = file.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if err = file.Close(); err != nil {
		t.Fatal(err)
	}
	if err = f.c.Reservations.SyncDir(ctx, "."); err != nil {
		t.Fatal(err)
	}
}

// crashAll drops every unsynced change of the simulated roots.
func crashAll(f *fixture) {
	for _, root := range f.roots {
		root.(*vfs.Simulator).Crash()
	}
}

func exists(t *testing.T, f *fixture, name string) bool {
	t.Helper()
	_, err := f.c.Reservations.Stat(t.Context(), name)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return err == nil
}

// zeroFrom keeps the first n bytes of a full record and zeroes the rest.
func zeroFrom(n int) func(fsapi.ObjectID) []byte {
	return func(id fsapi.ObjectID) []byte {
		raw := reservationBytes(id, uid(4243))
		clear(raw[n:])
		return raw
	}
}

// cut keeps the first n bytes of a full record.
func cut(n int) func(fsapi.ObjectID) []byte {
	return func(id fsapi.ObjectID) []byte { return reservationBytes(id, uid(4243))[:n] }
}

func TestTornReservationIsRemovedDurably(t *testing.T) {
	cases := map[string]func(fsapi.ObjectID) []byte{
		"empty": cut(0), "magic-only": cut(8), "short-50": cut(50), "short-103": cut(103),
		"zero-tail-60": zeroFrom(60), "zero-tail-72": zeroFrom(72), "zero-tail-90": zeroFrom(90), "all-zero-104": zeroFrom(0),
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			f, file := tornFixture(t, raw)
			f.start()
			if exists(t, f, file) {
				t.Fatal("the torn reservation file is still there")
			}
			f.ok(fsapi.Command{Operation: fsapi.Lookup, Parent: f.c.Storage.Root, Name: "kept"})
			if err := f.service.Close(); err != nil {
				t.Fatal(err)
			}
			f.service = nil
			// The removal was directory-synced at start (no later reserve
			// synced the directory for it): a crash cannot bring it back.
			crashAll(f)
			if exists(t, f, file) {
				t.Fatal("the removal of the torn reservation file was not synced")
			}
			f.workspace()
			f.start()
			f.create(f.c.Storage.Root, "after")
		})
	}
}

func TestBadReservationStillRefuses(t *testing.T) {
	cases := map[string]func(fsapi.ObjectID) []byte{
		"wrong-checksum-byte": func(id fsapi.ObjectID) []byte {
			raw := reservationBytes(id, uid(4243))
			raw[103] ^= 1
			if raw[103] == 0 {
				raw[103] = 1
			}
			return raw
		},
		"wrong-magic": func(id fsapi.ObjectID) []byte {
			raw := reservationBytes(id, uid(4243))
			raw[0] = 9
			return raw
		},
		"wrong-magic-short": func(id fsapi.ObjectID) []byte { raw := reservationBytes(id, uid(4243))[:30]; raw[1] = 9; return raw },
		"wrong-volume-short": func(id fsapi.ObjectID) []byte {
			raw := reservationBytes(id, uid(4243))[:50]
			raw[10]++
			return raw
		},
		"wrong-allocation-zero-tail": func(id fsapi.ObjectID) []byte {
			raw := zeroFrom(60)(id)
			raw[30]++
			return raw
		},
		"wrong-checksum-zero-tail": func(id fsapi.ObjectID) []byte {
			raw := zeroFrom(90)(id)
			raw[80]++
			return raw
		},
		"zero-operation-zero-tail": func(id fsapi.ObjectID) []byte {
			raw := reservationBytes(id, fsapi.UUID{})
			clear(raw[90:])
			return raw
		},
		"garbage-short": func(fsapi.ObjectID) []byte { return []byte{0xff, 0xff, 0xff} },
		"too-long":      func(id fsapi.ObjectID) []byte { return append(reservationBytes(id, uid(4243)), 0) },
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			f, file := tornFixture(t, raw)
			if _, err := New(t.Context(), f.c); !errors.Is(err, fsapi.Invalid) && !errors.Is(err, fsapi.Stale) {
				t.Fatalf("a bad reservation file was admitted: %v", err)
			}
			if !exists(t, f, file) {
				t.Fatal("a refused reservation file was not preserved")
			}
		})
	}
}

// TestTornReservationCitedByJournalRefuses: a file the journal cites is not
// an abandoned write, however torn it looks.
func TestTornReservationCitedByJournalRefuses(t *testing.T) {
	for _, n := range []int{0, 50} {
		f := setup(t, "sim")
		f.start()
		a := f.create(f.c.Storage.Root, "a")
		if err := f.service.Close(); err != nil {
			t.Fatal(err)
		}
		f.service = nil
		name := reservationName(a.Attr.Object)
		plant(t, f, name, cut(n)(a.Attr.Object))
		f.workspace()
		if _, err := New(t.Context(), f.c); !errors.Is(err, fsapi.Invalid) {
			t.Fatalf("size %d: a torn reservation the journal cites was admitted: %v", n, err)
		}
		if !exists(t, f, name) {
			t.Fatalf("size %d: the cited reservation file was removed", n)
		}
	}
}

// TestTornReservationRemovalStages stops the start at each removal stage
// (an error at the point), crashes, and starts again: the volume reopens
// and the file ends removed. The crash harness delegates both points here.
func TestTornReservationRemovalStages(t *testing.T) {
	for _, point := range []failpoint.Name{failpoint.ReservationBeforeRemove, failpoint.ReservationAfterRemove} {
		t.Run(string(point), func(t *testing.T) {
			f, file := tornFixture(t, cut(50))
			reg, ctl := failpoint.NewForTesting()
			if _, err := ctl.Enable(point, failpoint.Rule{Action: failpoint.ReturnError, Err: errors.New("stop at " + string(point))}); err != nil {
				t.Fatal(err)
			}
			f.c.Storage.Failpoints = reg
			if _, err := New(t.Context(), f.c); err == nil {
				t.Fatal("the start passed its stopped removal stage")
			}
			if got := exists(t, f, file); got != (point == failpoint.ReservationBeforeRemove) {
				t.Fatalf("file present %v at %s", got, point)
			}
			crashAll(f)
			if !exists(t, f, file) {
				t.Fatal("an unsynced removal survived the crash")
			}
			f.c.Storage.Failpoints = nil
			f.workspace()
			f.start()
			if exists(t, f, file) {
				t.Fatal("the torn reservation file is still there")
			}
			f.ok(fsapi.Command{Operation: fsapi.Lookup, Parent: f.c.Storage.Root, Name: "kept"})
		})
	}
}
