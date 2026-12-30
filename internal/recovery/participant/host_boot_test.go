package participant

import (
	"bytes"
	"crypto/ed25519"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// restartedAt is an answer by a restart of the host, with a history of n records. Revision 0 is a guest that was never fenced.
func restartedAt(t testing.TB, g codec.Target, revision uint64, hash byte, n uint64) []byte {
	t.Helper()
	s := codec.RecordedStop{Question: codec.StopQuestion{Run: id(0x70), Attempt: id(9), Promise: record.Hash{1}, Nonce: record.Hash{2}, Target: g, HostBoot: true}, AllowlistSHA256: record.Hash{1},
		History: codec.History{Length: n, SHA256: record.Hash{byte(n), hash}}, Present: []codec.GuestViews{{Target: g}}, Evidence: "x",
		Succession: codec.Succession{Host: record.Hash{5}, Ran: id(0x76), Now: id(0x77), Started: 1}}
	if revision > 0 {
		s.Guard = codec.GuardBinding{Guard: codec.GuardID(g.VM), Revision: revision, SHA256: record.Hash{hash}}
	}
	raw, err := codec.SignRecordedStop(s, brokerKey)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// The history of a guest without a tombstone is a floor of its own: it rises by a longer one and by any tombstone, and nothing goes back
// to a time before the tombstone.
func TestAFloorWithoutATombstone(t *testing.T) {
	disk := newDisk(t, 1, vfs.Lose)
	s := openFloors(t, disk)
	if err := s.Settle(t.Context(), guestA.VM, [2][]byte{}); err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct {
		signed []byte
		want   string
		err    error
	}{
		{restartedAt(t, guestA, 0, 0, 4), "0/0.4", nil},
		{restartedAt(t, guestA, 0, 0, 3), "0/0.4", nil},
		{restartedAt(t, guestA, 0, 9, 4), "0/0.4", ErrFloorConflict},
		{restartedAt(t, guestA, 0, 0, 6), "0/0.6", nil},
		{attestedAt(t, guestA, 1, 1), "1/1.0", nil},
		{restartedAt(t, guestA, 0, 0, 9), "1/1.0", nil},
		{restartedAt(t, guestA, 1, 1, 9), "1/1.9", nil},
		{restartedAt(t, guestOf(nodeC, 0x50), 0, 0, 20), "1/1.9", ErrCorrupt},
	} {
		if err := s.Keep(t.Context(), guestA.VM, x.signed); !errors.Is(err, x.err) || (err == nil) != (x.err == nil) || keeps(t, s, guestA) != x.want {
			t.Fatalf("want %s, %v; got %s, %v", x.want, x.err, keeps(t, s, guestA), err)
		}
		_ = s.Close()
		if s = openFloors(t, disk); keeps(t, s, guestA) != x.want {
			t.Fatal("after a restart:", keeps(t, s, guestA))
		}
	}
	if top, err := HighestFloor(restartedAt(t, guestA, 0, 0, 9), recordedAt(t, guestA, 1, 1, 8), guestA.VM, brokerKey.Public().(ed25519.PublicKey)); err != nil || !bytes.Equal(top, recordedAt(t, guestA, 1, 1, 8)) {
		t.Error("a tombstone is not above none:", err)
	}
}

// The log tells a question that takes a restart from one that does not, and the bytes of every other question are what they were.
func TestTheLogHoldsWhatAQuestionTakes(t *testing.T) {
	plain := questionAbout(t, guestA, 1).Sent
	taking := questionAbout(t, guestA, 1, func(q *codec.StopQuestion) { q.HostBoot = true })
	if !bytes.Equal(taking.Sent, append(bytes.Clone(plain), 1)) {
		t.Error("the bytes of a question changed")
	}
	if err := checkSent(id(9), taking); err != nil {
		t.Error(err)
	}
}
