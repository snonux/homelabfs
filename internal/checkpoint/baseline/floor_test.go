package baseline

import (
	"bytes"
	"encoding/binary"
	"errors"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/storage"
)

// Task 9d5, slice 6c6: version 3, whose image has a receipt floor.

// flooredSecond is second with one operation in each claim, at the positions given, and an
// image at position 7 with a receipt floor.
func flooredSecond(t *testing.T, floor uint64, at ...uint64) (Baseline, artifacts, []logicalview.Claim) {
	t.Helper()
	plain, err := New(testAuthority(), testState(t))
	if err != nil {
		t.Fatal(err)
	}
	claims, store := testClaims(t, plain.Cut.Slot.Authority, 7, plain.Cut, nil), artifacts{}
	state := known(t, claimLive, claims...)
	image := &state.Versions[0].Images[0].Image
	image.Position.Sequence, image.ReceiptFloor = 7, floor
	for i, c := range claims {
		if n := uint64(i) + 1; n > floor {
			image.Receipts = append(image.Receipts, storage.Receipt{Sequence: n, ID: c.Stage.Claim})
		}
		position := image.Position
		if position.Sequence = at[i]; at[i] == 0 {
			continue
		}
		c.Stage.Operations = []storage.Operation{{ID: c.Stage.Claim, Position: position}}
		claims[i] = resolvedClaim(t, c.Stage, c.Evidence.Selected)
	}
	b, err := New(testAuthority(), state)
	if err != nil {
		t.Fatal(err)
	}
	if b, err = b.WithRanges(store.ranges(t, claims, 3, 6, 7)); err != nil {
		t.Fatal(err)
	}
	return b, store, claims
}

// The positions of another authority's claims say nothing about those of this one, whose own
// must still follow each other.
func TestClaimsHaveEveryPositionOfTheirAuthority(t *testing.T) {
	for name, k := range map[string]struct {
		at   [7]uint64
		want string
	}{
		"both whole":       {[7]uint64{1, 2, 3, 4, 5, 6, 7}, ""},
		"a gap in the new": {[7]uint64{1, 2, 3, 5, 6, 7, 0}, "position 5 follows the one at 3"},
	} {
		b, _, _ := flooredSecond(t, 3, k.at[:]...)
		place := func(claims []logicalview.Claim, at ...uint64) {
			for i, c := range claims {
				if at[i] != 0 {
					position := b.Snapshot.Image.Position
					position.Sequence = at[i]
					c.Stage.Operations = []storage.Operation{{ID: c.Stage.Claim, Position: position}}
					claims[i] = resolvedClaim(t, c.Stage, c.Evidence.Selected)
				}
			}
		}
		first := testClaims(t, record.Hash{0xee}, 4, b.Cut, nil)
		place(first, 20, 21, 22, 23)
		now := testClaims(t, b.Cut.Slot.Authority, 7, b.Cut, &first[3].Evidence.Selected)
		place(now, k.at[:]...)
		state := known(t, claimLive, append(slices.Clone(first), now...)...)
		state.Versions[0].Images[0].Image = b.Snapshot.Image
		both, err := New(testAuthority(), state)
		if err != nil {
			t.Fatal(err)
		}
		store := artifacts{}
		if both, err = both.WithRanges(append(store.ranges(t, first, 2, 4), store.ranges(t, now, 3, 7)...)); err != nil {
			t.Fatal(err)
		}
		if _, err := collect(t, both, store); k.want == "" && err != nil || k.want != "" && (err == nil || !strings.Contains(err.Error(), k.want)) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func versionIn(raw []byte) uint32 { return binary.BigEndian.Uint32(raw[len(magic):]) }

// A floor makes version 3, none stays version 2, and each is read as it was written. The
// version, the floor in the ledgers and that of the image must agree.
func TestReceiptFloorInBaselineAndRestore(t *testing.T) {
	for floor, version := range map[uint64]uint32{0: 2, 3: 3, 7: 3} {
		b, store, _ := flooredSecond(t, floor, 1, 2, 3, 4, 5, 6, 7)
		raw, m := manifestOf(t, b)
		got, err := Decode(m, raw)
		if err != nil || versionIn(raw) != version || got.ReceiptFloor != floor || got.Snapshot.Image.ReceiptFloor != floor || len(got.Snapshot.Image.Receipts) != int(7-floor) || got.ReplayFloor() != 7 {
			t.Fatalf("floor %d: version %d, %+v: %v", floor, versionIn(raw), got.Snapshot.Image, err)
		}
		if again, _, err := got.Encode(); err != nil || !bytes.Equal(again, raw) {
			t.Fatalf("floor %d, another encoding: %v", floor, err)
		}
		if _, err := collect(t, got, store); err != nil {
			t.Fatalf("floor %d: %v", floor, err)
		}
		if _, err := FilesHash(got.Snapshot); err != nil {
			t.Fatal(err)
		}
		other := slices.Clone(raw)
		binary.BigEndian.PutUint32(other[len(magic):], 5-version)
		if _, err := Decode(m, other); !errors.Is(err, ErrReceiptFloor) {
			t.Errorf("floor %d under version %d: %v", floor, 5-version, err)
		}
		b.ReceiptFloor ^= 1
		if _, _, err := b.Encode(); !errors.Is(err, ErrReceiptFloor) {
			t.Errorf("another floor than the image's %d: %v", floor, err)
		}
	}
	b, _, _ := flooredSecond(t, 3, 1, 2, 3, 4, 5, 6, 7)
	raw, m := manifestOf(t, b)
	for i := range raw {
		bad := slices.Clone(raw)
		bad[i] ^= 1
		if _, err := Decode(m, bad); !errors.Is(err, ErrInvalid) {
			t.Fatalf("byte %d: %v", i, err)
		}
	}
	unknown := slices.Clone(raw)
	binary.BigEndian.PutUint32(unknown[len(magic):], 4)
	if _, err := Decode(m, unknown); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "unknown version 4") {
		t.Fatal(err)
	}
	if _, err := b.Restore(t.Context(), logicalview.Config{}, nil); !errors.Is(err, ErrNeedsLedger) {
		t.Fatal(err)
	}
	b.Ranges = nil
	if _, _, err := b.Encode(); !errors.Is(err, ErrReceiptFloor) {
		t.Fatalf("version 1 with a floor: %v", err)
	}
}

// The operations in the claims follow each other up to the image: within an artifact, from
// one to the next and at the end. Slots without one are passed over, and what the volume had
// before the first is not checked. Both readers judge alike (collect).
func TestClaimsHaveEveryPosition(t *testing.T) {
	for name, k := range map[string]struct {
		at   []uint64
		want string
	}{
		"whole":                       {[]uint64{1, 2, 3, 4, 5, 6, 7}, ""},
		"slots without an effect":     {[]uint64{4, 0, 5, 0, 0, 6, 7}, ""},
		"none at all":                 {[]uint64{0, 0, 0, 0, 0, 0, 0}, ""},
		"a gap within an artifact":    {[]uint64{1, 3, 4, 5, 6, 7, 0}, "position 3 follows the one at 1"},
		"a gap between two artifacts": {[]uint64{1, 2, 3, 5, 6, 7, 0}, "position 5 follows the one at 3"},
		"one twice":                   {[]uint64{2, 3, 4, 5, 6, 6, 7}, "position 6 follows the one at 6"},
		"the last missing":            {[]uint64{1, 2, 3, 4, 5, 6, 0}, "the claims end at position 6"},
	} {
		b, store, _ := flooredSecond(t, 3, k.at...)
		_, err := collect(t, b, store)
		if k.want == "" && err != nil || k.want != "" && (!errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), k.want)) {
			t.Errorf("%s: %v", name, err)
		}
	}
	b, _, claims := flooredSecond(t, 3, 1, 2, 3, 4, 5, 6, 7)
	claims[2].Evidence.NoEffect = true // its operation was declined
	store := artifacts{}
	b.Ranges = store.ranges(t, claims, 7)
	if _, err := collect(t, b, store); err == nil || !strings.Contains(err.Error(), "position 4 follows the one at 2") {
		t.Error(err)
	}
	claims[3].Stage.Operations[0].Position = fsapi.Position{}
	claims[3] = resolvedClaim(t, claims[3].Stage, claims[3].Evidence.Selected)
	b.Ranges = store.ranges(t, claims, 7)
	if _, err := collect(t, b, store); err == nil || !strings.Contains(err.Error(), "without a position") {
		t.Error(err)
	}
}
