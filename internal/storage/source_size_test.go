package storage

import (
	"errors"
	"reflect"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

func TestSourceSizeMatchesRealProjectionIncludingPinReceiptAndFraming(t *testing.T) {
	f := fixtureFor(t, "simulator")
	file := objectID(2)
	f.apply(f.create("source", fsapi.Regular, file))
	before, err := f.store.Capture(t.Context(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	write := f.write(file, 4096, []byte("x"))
	f.apply(write)
	pin := f.op(HandlePin, file)
	pin.Pins = []PinChange{{After: Pin{ID: uuid(900), Object: file, Generation: uuid(901), Incarnation: uuid(902), Active: true}}}
	f.apply(pin)
	after, err := f.store.Capture(t.Context(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := EncodeImage(after.Image, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	want := int64(8 + len(catalog))
	for _, data := range after.Data {
		want += 8 + int64(len(data))
	}
	got, err := ProjectedSourceBytes(t.Context(), before.Image, []Operation{write, pin}, nil, 0, false, Limits{}, want)
	if err != nil || got != want {
		t.Fatalf("bounded projection differs from independently applied exact source: %d %d %v", got, want, err)
	}
	if _, err = ProjectedSourceBytes(t.Context(), before.Image, []Operation{write, pin}, nil, 0, false, Limits{}, want-1); !errors.Is(err, fsapi.NoSpace) {
		t.Fatalf("framing/catalog/receipt cap ignored %v", err)
	}
	original, err := f.store.Capture(t.Context(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(original, after) {
		t.Fatal("sizing changed backing data")
	}
}

// TestSourceSizeReservesEveryActivePinsRelease pins the release reserve
// (task mv4): with one pin active the reserved projection is larger than the
// plain one, the catalog after the pin's real HandleRelease fits inside it,
// and once no pin is active the reserve adds nothing. A release projected
// without the reserve gives the exact size after it.
func TestSourceSizeReservesEveryActivePinsRelease(t *testing.T) {
	f := fixtureFor(t, "simulator")
	file := objectID(2)
	f.apply(f.create("source", fsapi.Regular, file))
	held := Pin{ID: uuid(900), Object: file, Generation: uuid(901), Incarnation: uuid(902), Active: true}
	pin := f.op(HandlePin, file)
	pin.Pins = []PinChange{{After: held}}
	f.apply(pin)
	before, err := f.store.Export(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	size := func(image Image, ops []Operation, reserve bool, maxBytes int64) (int64, error) {
		return ProjectedSourceBytes(t.Context(), image, ops, nil, 0, reserve, Limits{}, maxBytes)
	}
	plain, err := size(before, nil, false, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	reserved, err := size(before, nil, true, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	release := f.op(HandleRelease, file)
	released := held
	released.Active = false
	release.Pins = []PinChange{{Before: &held, After: released}}
	exact, err := size(before, []Operation{release}, false, reserved)
	if err != nil {
		t.Fatalf("the release does not fit the room reserved for it: %v", err)
	}
	if plain >= exact || exact > reserved {
		t.Fatalf("plain %d, after the release %d, reserved %d: want plain < after <= reserved", plain, exact, reserved)
	}
	if _, err = size(before, nil, true, reserved-1); !errors.Is(err, fsapi.NoSpace) {
		t.Fatalf("the reserve is not charged against the limit: %v", err)
	}
	f.apply(release)
	after, err := f.store.Export(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, reserve := range []bool{false, true} {
		if got, err := size(after, nil, reserve, 1<<20); err != nil || got != exact {
			t.Fatalf("released catalog, reserve %v: %d bytes, %v; want %d", reserve, got, err, exact)
		}
	}
}

func TestSourceFutureBoundsAccountAggregateGrowthWithoutHugePayloadAllocation(t *testing.T) {
	f := fixtureFor(t, "simulator")
	a, b := objectID(2), objectID(3)
	f.apply(f.create("a", fsapi.Regular, a))
	f.apply(f.create("b", fsapi.Regular, b))
	image, err := f.store.Export(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name   string
		writes []FutureWrite
		ok     bool
	}{
		{"one bounded extent", []FutureWrite{{a, 32768}}, true},
		{"same object pages use maximum extent", []FutureWrite{{a, 16384}, {a, 32768}}, true},
		{"independent object aggregate", []FutureWrite{{a, 32768}, {b, 32768}}, false},
		{"huge sparse extent", []FutureWrite{{a, 1 << 40}}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := ProjectedSourceBytes(t.Context(), image, nil, test.writes, 0, false, Limits{}, 65536)
			if test.ok && err != nil {
				t.Fatal(err)
			}
			if !test.ok && !errors.Is(err, fsapi.NoSpace) {
				t.Fatalf("growth escaped aggregate bound %v", err)
			}
		})
	}
}
