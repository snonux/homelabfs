package baseline

import (
	"bytes"
	"encoding/binary"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/logicalview"
)

// Task tg5: version 4, of a view in which an object ends with its last name.

// Every baseline of such a view is version 4, also before the first retirement, when there
// is no receipt floor. The files and the ledgers both say it, no other version number fits
// them, and a view with the other setting takes neither.
func TestNamelessEndIsVersion4(t *testing.T) {
	for floor, without := range map[uint64]uint32{0: 2, 3: 3} {
		b, _, _ := flooredSecond(t, floor, 1, 2, 3, 4, 5, 6, 7)
		plain, m := manifestOf(t, b)
		if versionIn(plain) != without {
			t.Fatalf("floor %d: version %d without the setting", floor, versionIn(plain))
		}
		as4 := slices.Clone(plain)
		binary.BigEndian.PutUint32(as4[len(magic):], 4)
		if _, err := Decode(m, as4); !errors.Is(err, ErrInvalid) {
			t.Errorf("floor %d: version %d called 4: %v", floor, without, err)
		}
		limits := logicalview.Limits{Ledger: 64}
		if _, err := b.Restore(t.Context(), logicalview.Config{Limits: limits, NamelessEnd: true}, nil); !errors.Is(err, logicalview.ErrNamelessEnd) {
			t.Errorf("floor %d: version %d in a view with the setting: %v", floor, without, err)
		}

		b.State.NamelessEnd = true
		if _, _, err := b.Encode(); !errors.Is(err, ErrInvalid) {
			t.Errorf("floor %d: only the ledgers say it: %v", floor, err)
		}
		b.Snapshot.Image.NamelessEnd = true
		raw, m := manifestOf(t, b)
		got, err := Decode(m, raw)
		if err != nil || versionIn(raw) != 4 || !got.NamelessEnd() || !got.Snapshot.Image.NamelessEnd || got.ReceiptFloor != floor {
			t.Fatalf("floor %d: version %d, %+v: %v", floor, versionIn(raw), got.Snapshot.Image, err)
		}
		if again, _, err := got.Encode(); err != nil || !bytes.Equal(again, raw) {
			t.Fatalf("floor %d, another encoding: %v", floor, err)
		}
		for _, other := range []uint32{1, 2, 3} {
			bad := slices.Clone(raw)
			binary.BigEndian.PutUint32(bad[len(magic):], other)
			if _, err := Decode(m, bad); !errors.Is(err, ErrInvalid) {
				t.Errorf("floor %d: version 4 called %d: %v", floor, other, err)
			}
		}
		if _, err := got.Restore(t.Context(), logicalview.Config{Limits: limits}, nil); !errors.Is(err, logicalview.ErrNamelessEnd) {
			t.Errorf("floor %d: version 4 in a view without the setting: %v", floor, err)
		}
		b.Ranges, b.ReceiptFloor, b.Snapshot.Image.ReceiptFloor = nil, 0, 0
		if _, _, err := b.Encode(); !errors.Is(err, ErrInvalid) {
			t.Errorf("floor %d: version 1 with the setting: %v", floor, err)
		}
	}
}
