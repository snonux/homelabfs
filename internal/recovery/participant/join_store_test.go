package participant

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

func openJoins(t testing.TB, disk Root) *JoinStore {
	t.Helper()
	s, err := OpenJoinStore(t.Context(), disk, cluster)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// joinOf is the record of launch n of A under authority 9.
func joinOf(n byte) Join {
	return Join{Authority: record.Hash{9}, Daemon: record.Launch{Node: guestA.Launch.Node, Incarnation: id(n)}, Guest: guestA, Generation: id(n)}
}

func joinPath(j Join) string {
	return JoinDirectory + "/" + cluster.String() + "/" + hex.EncodeToString(j.Authority[:]) + "/" + joinName(j.Daemon)
}

func knows(t testing.TB, s *JoinStore, want ...Join) {
	t.Helper()
	got, err := s.Joins(t.Context(), record.Hash{9})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) || slices.ContainsFunc(want, func(j Join) bool { return !slices.Contains(got, j) }) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

// A record is there after a restart, the same one again is no other one, and one that differs is refused.
func TestAJoinRecordStays(t *testing.T) {
	disk := newDisk(t, 1, vfs.Lose)
	s := openJoins(t, disk)
	knows(t, s)
	other := joinOf(1)
	other.Authority = record.Hash{8}
	for _, j := range []Join{joinOf(1), joinOf(2), other, joinOf(1)} {
		if err := s.Keep(t.Context(), j, nil); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		knows(t, s, joinOf(1), joinOf(2))
		for what, edit := range map[string]func(*Join){
			"guest": func(j *Join) { j.Guest.Launch.Launch = id(0x66) }, "generation": func(j *Join) { j.Generation = id(0x66) },
		} {
			j := joinOf(1)
			edit(&j)
			if err := s.Keep(t.Context(), j, nil); !errors.Is(err, ErrJoinConflict) {
				t.Fatalf("another %s: %v", what, err)
			}
		}
		_ = s.Close()
		s = openJoins(t, disk)
	}
}

func TestWhatIsNoJoinRecord(t *testing.T) {
	s := openJoins(t, newDisk(t, 1, vfs.Lose))
	for what, edit := range map[string]func(*Join){
		"no authority": func(j *Join) { j.Authority = record.Hash{} }, "no launch": func(j *Join) { j.Daemon.Incarnation = record.UUID{} },
		"the guest of another node": func(j *Join) { j.Guest = guestOf(nodeC, 0x50) }, "no VM": func(j *Join) { j.Guest.VM = record.UUID{} },
		"no guest launch": func(j *Join) { j.Guest.Launch.Launch = record.UUID{} }, "no incarnation": func(j *Join) { j.Guest.Launch.Incarnation = record.UUID{} },
		"no generation": func(j *Join) { j.Generation = record.UUID{} },
	} {
		j := joinOf(1)
		edit(&j)
		if err := s.Keep(t.Context(), j, nil); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", what, err)
		}
	}
	knows(t, s)
}

// Damage is an error for its authority and never one record less. Another authority goes on.
func TestADamagedJoinRecordIsNotNone(t *testing.T) {
	other := joinOf(3)
	other.Authority = record.Hash{8}
	for what, damage := range map[string]func(*faultFS){
		"a flipped byte":  func(d *faultFS) { flip(t, d, joinPath(joinOf(1)), 70) },
		"cut":             func(d *faultFS) { plant(t, d, joinPath(joinOf(2)), nil) },
		"swapped":         func(d *faultFS) { swap(t, d, joinPath(joinOf(1)), joinPath(joinOf(2))) },
		"another name":    func(d *faultFS) { _ = d.Rename(t.Context(), joinPath(joinOf(1)), joinPath(joinOf(4))) },
		"an unknown file": func(d *faultFS) { plant(t, d, joinPath(joinOf(1))+".old", []byte("x")) },
	} {
		disk := newDisk(t, 1, vfs.Lose)
		s := openJoins(t, disk)
		for _, j := range []Join{joinOf(1), joinOf(2), other} {
			if err := s.Keep(t.Context(), j, nil); err != nil {
				t.Fatal(err)
			}
		}
		_ = s.Close()
		damage(disk)
		s = openJoins(t, disk)
		var bad *Damaged
		if got, err := s.Joins(t.Context(), record.Hash{9}); !errors.As(err, &bad) || got != nil {
			t.Errorf("%s: %v, %v", what, got, err)
		}
		if err := s.Keep(t.Context(), joinOf(5), nil); !errors.As(err, &bad) {
			t.Errorf("%s: kept beside it: %v", what, err)
		}
		if got, err := s.Joins(t.Context(), record.Hash{8}); err != nil || len(got) != 1 {
			t.Errorf("%s: the other authority: %v, %v", what, got, err)
		}
	}
}

func TestTheDirectoryOfTheJoinRecords(t *testing.T) {
	disk := newDisk(t, 1, vfs.Lose)
	s := openJoins(t, disk)
	if err := s.Keep(t.Context(), joinOf(1), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenJoinStore(t.Context(), disk, cluster); err == nil {
		t.Fatal("two writers")
	}
	_ = s.Close()
	if _, err := s.Joins(t.Context(), record.Hash{9}); err == nil {
		t.Fatal("closed, and it answers")
	}
	if _, err := OpenJoinStore(t.Context(), disk, id(77)); !errors.Is(err, ErrCorrupt) {
		t.Fatal(err)
	}
	stray := JoinDirectory + "/" + cluster.String() + "/notes"
	plant(t, disk, stray, []byte("x"))
	if _, err := OpenJoinStore(t.Context(), disk, cluster); !errors.Is(err, ErrCorrupt) {
		t.Fatal("what can be the records of an authority:", err)
	}
	if err := disk.Unlink(t.Context(), stray); err != nil {
		t.Fatal(err)
	}
	plant(t, disk, "fence-join-v2/x", []byte("x"))
	if _, err := OpenJoinStore(t.Context(), disk, cluster); !errors.Is(err, ErrNewer) {
		t.Fatal(err)
	}
}

// Whatever a power cut leaves: a record that was told to be kept is there, one that was not is whole or not there, and a start
// goes on.
func TestJoinRecordsPowerCutAtEveryOperation(t *testing.T) {
	for _, mode := range lossModes {
		for at := 1; ; at++ {
			disk := newDisk(t, 1, mode)
			s, fired := openJoins(t, disk), disk.crashAt(at)
			var kept []Join
			for n := byte(1); n <= 2; n++ {
				if s.Keep(t.Context(), joinOf(n), nil) != nil {
					break
				}
				kept = append(kept, joinOf(n))
			}
			disk.set(nil)
			_ = s.Close()
			if !*fired {
				disk.Crash()
			}
			s = openJoins(t, disk)
			got, err := s.Joins(t.Context(), record.Hash{9})
			if err != nil || len(got) < len(kept) || len(got) > len(kept)+1 || !slices.Equal(got[:len(kept)], kept) {
				t.Fatalf("mode %d, operation %d: %d kept, %+v, %v", mode, at, len(kept), got, err)
			}
			if err := errors.Join(s.Keep(t.Context(), joinOf(1), nil), s.Keep(t.Context(), joinOf(2), nil)); err != nil {
				t.Fatal(err)
			}
			knows(t, s, joinOf(1), joinOf(2))
			if !*fired {
				break
			}
		}
	}
}

// After a write that failed the disk is read again first.
func TestAJoinRecordAfterAFailedWrite(t *testing.T) {
	for at := 1; at <= 4; at++ {
		disk := newDisk(t, 1, vfs.Lose)
		s := openJoins(t, disk)
		disk.set(func(n int, _, _ string) error {
			if n == at {
				return errCut
			}
			return nil
		})
		if err := s.Keep(t.Context(), joinOf(1), nil); err == nil {
			t.Fatalf("operation %d: no error", at)
		}
		disk.set(func(int, string, string) error { return errCut })
		if got, err := s.Joins(t.Context(), record.Hash{9}); err == nil {
			t.Fatalf("operation %d: %v beside a disk that cannot be read", at, got)
		}
		disk.set(nil)
		if err := s.Keep(t.Context(), joinOf(1), nil); err != nil {
			t.Fatal(at, err)
		}
		knows(t, s, joinOf(1))
	}
}

func TestTheMostJoinRecords(t *testing.T) {
	var all []Join
	for n := range maxJoins {
		j := joinOf(1)
		j.Daemon.Incarnation[3], j.Daemon.Incarnation[4] = byte(n>>8), byte(n)
		all = append(all, j)
	}
	raw, err := EncodeJoins(cluster, all)
	if err != nil || len(raw) > record.MaxFenceBytes {
		t.Fatal(len(raw), err)
	}
	if got, err := DecodeJoins(cluster, record.Hash{9}, raw); err != nil || !slices.Equal(got, all) {
		t.Fatal(len(got), err)
	}
	s := openJoins(t, newDisk(t, 1, vfs.Lose))
	s.joins[record.Hash{9}] = &joined{all: all}
	if err := s.Keep(t.Context(), joinOf(0xee), nil); !errors.Is(err, ErrFull) {
		t.Fatal(err)
	}
}

// The bytes on the disk and in a message: a change of them needs another version. None can be read as something else.
func TestBytesOfAJoinRecord(t *testing.T) {
	raw, err := EncodeJoin(cluster, joinOf(1))
	if err != nil {
		t.Fatal(err)
	}
	if sum := sha256.Sum256(raw); hex.EncodeToString(sum[:8]) != "6be86e7f1b37867a" {
		t.Errorf("%x, %d bytes", sum[:8], len(raw))
	}
	for i := range raw {
		bad := bytes.Clone(raw)
		bad[i] ^= 1
		if j, err := DecodeJoin(cluster, bad); err == nil {
			t.Fatalf("byte %d: %+v", i, j)
		}
		if _, err := DecodeJoin(cluster, raw[:i]); err == nil {
			t.Fatalf("cut at %d", i)
		}
	}
	list, err := EncodeJoins(cluster, []Join{joinOf(1), joinOf(2)})
	if err != nil {
		t.Fatal(err)
	}
	for what, x := range map[string]error{
		"another cluster":   second(DecodeJoin(id(77), raw)),
		"more behind it":    second(DecodeJoin(cluster, append(bytes.Clone(raw), 0))),
		"another authority": second(DecodeJoins(cluster, record.Hash{8}, list)),
		"a cut list":        second(DecodeJoins(cluster, record.Hash{9}, list[:len(list)-1])),
	} {
		if !errors.Is(x, ErrCorrupt) {
			t.Errorf("%s: %v", what, x)
		}
	}
}

func second[T any](_ T, err error) error {
	if err == nil {
		return fmt.Errorf("no error")
	}
	return err
}

// Who reads behind the moment from which no new record is let in sees all that are ever kept: a record that is on its way then is seen, and
// every later one is refused. The same one again is no new one.
func TestARecordOnItsWayAtTheClose(t *testing.T) {
	s := openJoins(t, newDisk(t, 1, vfs.Lose))
	closed := errors.New("closed")
	asked, goes, kept, read := make(chan struct{}), make(chan struct{}), make(chan error, 1), make(chan []Join, 1)
	go func() {
		kept <- s.Keep(t.Context(), joinOf(1), func() error { close(asked); <-goes; return nil })
	}()
	<-asked // nothing was closed when it looked
	go func() {
		all, err := s.Joins(t.Context(), record.Hash{9})
		if err != nil {
			t.Error(err)
		}
		read <- all
	}()
	select {
	case all := <-read:
		t.Fatalf("read beside a record that may still be kept: %v", all)
	case <-time.After(20 * time.Millisecond):
	}
	close(goes)
	if err := <-kept; err != nil {
		t.Fatal(err)
	}
	if all := <-read; !slices.Equal(all, []Join{joinOf(1)}) {
		t.Fatal(all)
	}
	refuses := func() error { return closed }
	if err := s.Keep(t.Context(), joinOf(2), refuses); !errors.Is(err, closed) {
		t.Fatal(err)
	}
	if err := s.Keep(t.Context(), joinOf(1), refuses); err != nil {
		t.Fatal("the same again:", err)
	}
	knows(t, s, joinOf(1))
}
