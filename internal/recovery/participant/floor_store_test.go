package participant

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

func openFloors(t testing.TB, disk Root) *FloorStore {
	t.Helper()
	s, err := OpenFloorStore(t.Context(), disk, cluster, brokerKey.Public().(ed25519.PublicKey))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

var guestA = guestOf(nodeA, 0x40)

// attestedAt is an attestation at a revision of the guard; hash tells two tombstones of one revision apart.
func attestedAt(t testing.TB, g codec.Target, revision uint64, hash byte) []byte {
	t.Helper()
	raw, err := codec.SignAttestation(codec.AttestationBody{Form: codec.Form1, Request: stopOf(t, g, 1).Sent, Observation: codec.Observation{Exit: 1, NoDomain: 1, NoReplacement: 1},
		Guard:    codec.GuardBinding{Guard: codec.GuardID(g.VM), Revision: revision, SHA256: record.Hash{hash}},
		HostBoot: id(0x74), BrokerBoot: id(0x75), Ordinal: 1, Requested: record.Time{Seconds: 1}, Stopped: record.Time{Seconds: 2}, Observed: record.Time{Seconds: 3}}, brokerKey)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// recordedAt is a recorded stop at a revision, with a history of n records.
func recordedAt(t testing.TB, g codec.Target, revision uint64, hash byte, n uint64) []byte {
	t.Helper()
	q := codec.StopQuestion{Run: id(0x70), Attempt: id(9), Promise: record.Hash{1}, Nonce: record.Hash{2}, Target: g}
	raw, err := codec.SignRecordedStop(codec.RecordedStop{Question: q, AllowlistSHA256: record.Hash{1}, Guard: codec.GuardBinding{Guard: codec.GuardID(g.VM), Revision: revision, SHA256: record.Hash{hash}},
		History: codec.History{Length: n, SHA256: record.Hash{byte(n)}}, Proof: record.Hash{3}, Present: []codec.GuestViews{{Target: g}}, Evidence: "x"}, brokerKey)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func keeps(t testing.TB, s *FloorStore, g codec.Target) string {
	t.Helper()
	raw, err := s.Floor(t.Context(), g.VM)
	if err != nil {
		return "lost: " + fmt.Sprint(errors.Is(err, ErrFloorLost))
	}
	f, err := FloorOf(raw, g.VM, brokerKey.Public().(ed25519.PublicKey))
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%d/%d.%d", f.Guard().Revision, f.Guard().SHA256[0], f.History().Length)
}

// A floor is replaced as a whole and only upwards, and it is what the next start finds.
func TestAFloorOnlyRises(t *testing.T) {
	disk := newDisk(t, 1, vfs.Lose)
	s := openFloors(t, disk)
	if err := s.Keep(t.Context(), guestA.VM, attestedAt(t, guestA, 1, 1)); !errors.Is(err, ErrFloorLost) {
		t.Fatal("a floor began by itself:", err)
	}
	if err := s.Settle(t.Context(), guestA.VM, [2][]byte{}); err != nil || keeps(t, s, guestA) != "0/0.0" {
		t.Fatal(err)
	}
	for _, x := range []struct {
		signed []byte
		want   string
		err    error
	}{
		{attestedAt(t, guestA, 2, 1), "2/1.0", nil},
		{attestedAt(t, guestA, 2, 1), "2/1.0", nil},
		{attestedAt(t, guestA, 1, 1), "2/1.0", nil}, // an old one is no news
		{attestedAt(t, guestA, 2, 9), "2/1.0", ErrFloorConflict},
		{recordedAt(t, guestA, 2, 1, 5), "2/1.5", nil},
		{recordedAt(t, guestA, 2, 1, 4), "2/1.5", nil},
		{recordedAt(t, guestA, 2, 1, 7), "2/1.7", nil},
		{recordedAt(t, guestA, 2, 9, 8), "2/1.7", ErrFloorConflict},
		{attestedAt(t, guestA, 2, 1), "2/1.7", nil},
		{attestedAt(t, guestA, 3, 1), "3/1.0", nil},
		{recordedAt(t, guestA, 2, 1, 9), "3/1.0", nil},
		{attestedAt(t, guestOf(nodeC, 0x50), 9, 1), "3/1.0", ErrCorrupt},
		{append(attestedAt(t, guestA, 9, 1), 1), "3/1.0", codec.ErrMalformed},
		{nil, "3/1.0", ErrInvalid},
	} {
		if err := s.Keep(t.Context(), guestA.VM, x.signed); !errors.Is(err, x.err) || (err == nil) != (x.err == nil) || keeps(t, s, guestA) != x.want {
			t.Fatalf("want %s, %v; got %s, %v", x.want, x.err, keeps(t, s, guestA), err)
		}
		_ = s.Close()
		if s = openFloors(t, disk); keeps(t, s, guestA) != x.want {
			t.Fatal("after a restart:", keeps(t, s, guestA))
		}
	}
}

// Settle takes the higher one of both other nodes, and only where nothing is.
func TestALostFloorComesFromBothOthers(t *testing.T) {
	for _, x := range []struct {
		others [2][]byte
		want   string
		err    error
	}{
		{[2][]byte{attestedAt(t, guestA, 1, 1), attestedAt(t, guestA, 3, 1)}, "3/1.0", nil},
		{[2][]byte{recordedAt(t, guestA, 3, 1, 5), attestedAt(t, guestA, 3, 1)}, "3/1.5", nil},
		{[2][]byte{nil, attestedAt(t, guestA, 3, 1)}, "3/1.0", nil},
		{[2][]byte{attestedAt(t, guestA, 3, 1), attestedAt(t, guestA, 3, 2)}, "lost: true", ErrFloorConflict},
		{[2][]byte{[]byte("x"), attestedAt(t, guestA, 3, 2)}, "lost: true", codec.ErrMalformed},
	} {
		s := openFloors(t, newDisk(t, 1, vfs.Lose))
		if err := s.Settle(t.Context(), guestA.VM, x.others); !errors.Is(err, x.err) || keeps(t, s, guestA) != x.want {
			t.Fatal(x.want, keeps(t, s, guestA), err)
		}
		if err := s.Settle(t.Context(), guestA.VM, [2][]byte{}); x.err == nil && !errors.Is(err, ErrInvalid) {
			t.Fatal("settled twice:", err)
		}
	}
}

// Damage is a floor that is lost, and only of its guest; nothing is written over it.
func TestADamagedFloorIsLost(t *testing.T) {
	c := guestOf(nodeC, 0x50)
	dir := FloorDirectory + "/" + cluster.String() + "/" + guestA.VM.String() + "/"
	for what, damage := range map[string]func(*faultFS){
		"a flipped byte":   func(d *faultFS) { flip(t, d, dir+floorName(2), 70) },
		"the last is gone": func(d *faultFS) { _ = d.Rename(t.Context(), dir+floorName(2), dir+floorName(3)) },
		"one is gone":      func(d *faultFS) { _ = d.Unlink(t.Context(), dir+floorName(1)) },
		"swapped":          func(d *faultFS) { swap(t, d, dir+floorName(1), dir+floorName(2)) },
		"an unknown file":  func(d *faultFS) { plant(t, d, dir+"notes", []byte("x")) },
	} {
		disk := newDisk(t, 1, vfs.Lose)
		s := openFloors(t, disk)
		for _, g := range []codec.Target{guestA, c} {
			if err := errors.Join(s.Settle(t.Context(), g.VM, [2][]byte{}), s.Keep(t.Context(), g.VM, attestedAt(t, g, 1, 1))); err != nil {
				t.Fatal(err)
			}
		}
		_ = s.Close()
		damage(disk)
		s = openFloors(t, disk)
		var bad *Damaged
		if _, err := s.Floor(t.Context(), guestA.VM); !errors.Is(err, ErrFloorLost) || !errors.As(err, &bad) {
			t.Errorf("%s: %v", what, err)
		}
		if err := s.Settle(t.Context(), guestA.VM, [2][]byte{}); !errors.Is(err, ErrFloorLost) {
			t.Errorf("%s: settled over damage: %v", what, err)
		}
		if got := keeps(t, s, c); got != "1/1.0" {
			t.Errorf("%s: the other guest %s", what, got)
		}
	}
}

func TestFloorsOfAnotherBrokerOrCluster(t *testing.T) {
	disk := newDisk(t, 1, vfs.Lose)
	s := openFloors(t, disk)
	if err := errors.Join(s.Settle(t.Context(), guestA.VM, [2][]byte{}), s.Keep(t.Context(), guestA.VM, attestedAt(t, guestA, 1, 1))); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenFloorStore(t.Context(), disk, cluster, brokerKey.Public().(ed25519.PublicKey)); err == nil {
		t.Fatal("two writers")
	}
	_ = s.Close()
	other := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{9}, 32)).Public().(ed25519.PublicKey)
	s, err := OpenFloorStore(t.Context(), disk, cluster, other)
	if err != nil || keeps(t, s, guestA) != "lost: true" {
		t.Fatal(err)
	}
	_ = s.Close()
	if _, err := s.Floor(t.Context(), guestA.VM); err == nil {
		t.Fatal("closed, and it answers")
	}
	if _, err := OpenFloorStore(t.Context(), disk, id(77), other); !errors.Is(err, ErrCorrupt) {
		t.Fatal(err)
	}
	plant(t, disk, "fence-floor-v2/x", []byte("x"))
	if _, err := OpenFloorStore(t.Context(), disk, cluster, other); !errors.Is(err, ErrNewer) {
		t.Fatal(err)
	}
}

func TestFloorsPowerCutAtEveryOperation(t *testing.T) {
	want := []string{"lost: true", "0/0.0", "1/1.0", "1/1.4"}
	for _, mode := range lossModes {
		for at := 1; ; at++ {
			disk := newDisk(t, 1, mode)
			s, fired, done := openFloors(t, disk), disk.crashAt(at), 0
			for _, call := range []func() error{
				func() error { return s.Settle(t.Context(), guestA.VM, [2][]byte{}) },
				func() error { return s.Keep(t.Context(), guestA.VM, attestedAt(t, guestA, 1, 1)) },
				func() error { return s.Keep(t.Context(), guestA.VM, recordedAt(t, guestA, 1, 1, 4)) },
			} {
				if call() != nil {
					break
				}
				done++
			}
			disk.set(nil)
			_ = s.Close()
			if !*fired {
				disk.Crash()
			}
			got := keeps(t, openFloors(t, disk), guestA)
			if got != want[done] && (!*fired || got != want[done+1]) {
				t.Fatalf("mode %d, operation %d, after %d calls: %s", mode, at, done, got)
			}
			if !*fired {
				break
			}
		}
	}
}

// After a write that failed the disk is read again first.
func TestAFloorAfterAFailedWrite(t *testing.T) {
	disk := newDisk(t, 1, vfs.Lose)
	s := openFloors(t, disk)
	if err := s.Settle(t.Context(), guestA.VM, [2][]byte{}); err != nil {
		t.Fatal(err)
	}
	for at := 1; at <= 4; at++ {
		disk.set(func(n int, _, _ string) error {
			if n == at {
				return errCut
			}
			return nil
		})
		if err := s.Keep(t.Context(), guestA.VM, attestedAt(t, guestA, uint64(at), 1)); err == nil {
			t.Fatalf("operation %d: no error", at)
		}
		disk.set(nil)
		if err := s.Keep(t.Context(), guestA.VM, attestedAt(t, guestA, uint64(at), 1)); err != nil || keeps(t, s, guestA) != fmt.Sprintf("%d/1.0", at) {
			t.Fatal(at, err)
		}
	}
}

// The bytes on the disk: a change of them needs another version.
func TestBytesOfFloorsAndExchanges(t *testing.T) {
	floor, err := encodeFloor(cluster, guestA.VM, 2, attestedAt(t, guestA, 1, 1))
	if err != nil {
		t.Fatal(err)
	}
	all := [][]byte{floor}
	for i, x := range []askRecord{{Kind: askSent, Exchange: stopOf(t, guestA, 2)}, {Kind: askSent, Exchange: questionAbout(t, guestA, 1)},
		{Kind: askProof, Exchange: Exchange{Nonce: record.Hash{1}, Proof: []byte("x")}}, {Kind: askUnknown, Exchange: Exchange{Nonce: record.Hash{1}, Unknown: "x"}}} {
		x.Cluster, x.Attempt, x.Ordinal, x.Previous = cluster, id(9), uint64(4+i), record.Hash{1}
		raw, err := encodeAsk(x)
		if err != nil {
			t.Fatal(i, err)
		}
		again, err := decodeAsk(raw)
		if err != nil {
			t.Fatal(i, err)
		}
		if y, err := encodeAsk(again); err != nil || !bytes.Equal(raw, y) {
			t.Fatal(i, err)
		}
		all = append(all, raw)
	}
	for i, x := range all {
		sum := sha256.Sum256(x)
		if got := hex.EncodeToString(sum[:8]); got != []string{"22a54f195a1d2fe4", "f167ce19fcb4b6f4", "f9c40a05bcda3074", "1535c9f2e6d9e092", "69bab8c83805c820"}[i] {
			t.Errorf("%d: %s, %d bytes", i, got, len(x))
		}
	}
}
