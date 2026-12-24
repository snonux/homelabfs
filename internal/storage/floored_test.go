package storage

import (
	"bytes"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Task 9d5, slice 6c6: images with a receipt floor.

func raised(t *testing.T, image Image, floor uint64) Image {
	t.Helper()
	image, err := RaiseReceiptFloor(image, floor)
	if err != nil {
		t.Fatal(err)
	}
	return image
}

// The history up to the floor is forgotten: an operation of there is refused, also with the
// same bytes. One above it is still known, and the next one counts and projects as ever.
func TestReceiptFloorRefusesOldOperation(t *testing.T) {
	f := fixtureFor(t, "simulator")
	var history []Operation
	step := func(op Operation) { history = append(history, op); f.apply(op) }
	step(f.create("file", fsapi.Regular, objectID(2)))
	for _, data := range []string{"one", "two", "three"} {
		step(f.write(objectID(2), 0, []byte(data)))
	}
	whole, err := f.store.Capture(t.Context(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	at := Snapshot{Image: raised(t, whole.Image, 2), Data: whole.Data}
	if len(whole.Image.Receipts) != 4 || whole.Image.ReceiptFloor != 0 || len(at.Image.Receipts) != 2 || at.Image.Receipts[0].Sequence != 3 {
		t.Fatalf("receipts %v, and %v in the image it was made of", at.Image.Receipts, whole.Image.Receipts)
	}
	for i, op := range history {
		again, err := Project(t.Context(), at, []Operation{op}, Limits{}, 1<<20)
		if old := i < 2; old && !errors.Is(err, fsapi.Stale) || !old && (err != nil || !reflect.DeepEqual(again, at)) {
			t.Errorf("operation %d again: %v", i+1, err)
		}
		if _, err := ProjectedBytes(t.Context(), at, []Operation{op}, Limits{}, 1<<20); (err != nil) != (i < 2) {
			t.Errorf("operation %d again, counted: %v", i+1, err)
		}
	}
	next := f.write(objectID(2), 0, []byte("last"))
	after, err := Project(t.Context(), at, []Operation{next}, Limits{}, 1<<20)
	if err != nil || after.Image.ReceiptFloor != 2 || len(after.Image.Receipts) != 3 || after.Image.Position.Sequence != 5 {
		t.Fatalf("%+v: %v", after.Image, err)
	}
	raw, err := EncodeFloored(after.Image, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	for sequence := range uint64(3) { // a new operation that says it is an old one
		late := next
		late.Position.Sequence = sequence
		if _, err := Project(t.Context(), at, []Operation{late}, Limits{}, 1<<20); !errors.Is(err, fsapi.Stale) {
			t.Errorf("a new operation at position %d: %v", sequence, err)
		}
	}
	size := int64(len(raw) + len(after.Data[0]))
	if n, err := ProjectedBytes(t.Context(), at, []Operation{next}, Limits{}, size); err != nil || n != size {
		t.Fatalf("%d bytes are counted, and there are %d: %v", n, size, err)
	}
	if _, err := ProjectedBytes(t.Context(), at, []Operation{next}, Limits{}, size-1); !errors.Is(err, fsapi.NoSpace) {
		t.Fatal(err)
	}
}

// The floor never goes back, nor past the image.
func TestReceiptFloorOnlyRises(t *testing.T) {
	image := goldenImage()
	at := raised(t, image, 2)
	if again := raised(t, at, 1); !reflect.DeepEqual(again, at) {
		t.Fatalf("%+v", again)
	}
	if all := raised(t, at, 3); len(all.Receipts) != 0 || all.ReceiptFloor != 3 {
		t.Fatalf("%+v", all)
	}
	if _, err := RaiseReceiptFloor(at, 4); !errors.Is(err, fsapi.Stale) {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(image, goldenImage()) {
		t.Fatal("the image it was made of changed")
	}
}

// Version 1.1 is read as it was written, and only with a floor that fits; no function of a
// local store takes it, and Restore leaves an empty disk empty.
func TestReceiptFloorStaysOutOfTheLocalStore(t *testing.T) {
	image := raised(t, goldenImage(), 2)
	raw, err := EncodeFloored(image, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := DecodeFloored(raw, Limits{}); err != nil || !reflect.DeepEqual(got, image) {
		t.Fatalf("%+v: %v", got, err)
	}
	if !bytes.Contains(raw, []byte(`"major":1,"minor":1,`)) || !bytes.HasSuffix(raw, []byte(`,"receipt_floor":2}`+"\n")) {
		t.Fatalf("%s", raw)
	}
	plain, err := EncodeImage(goldenImage(), Limits{})
	if err != nil {
		t.Fatal(err)
	}
	edit := func(raw []byte, old, new string) []byte { return bytes.Replace(raw, []byte(old), []byte(new), 1) }
	for name, bad := range map[string][]byte{
		"1.0 with a floor":                       edit(raw, `"minor":1`, `"minor":0`),
		"1.0 with a floor of 0":                  edit(plain, "}\n", `,"receipt_floor":0}`+"\n"),
		"1.1 without a floor":                    edit(plain, `"minor":0`, `"minor":1`),
		"1.1 with a floor of 0":                  edit(raw, `"receipt_floor":2`, `"receipt_floor":0`),
		"a floor too low":                        edit(raw, `"receipt_floor":2`, `"receipt_floor":1`),
		"a floor too high":                       edit(raw, `"receipt_floor":2`, `"receipt_floor":3`),
		"a floor past the end":                   edit(raw, `"receipt_floor":2`, `"receipt_floor":4`),
		"1.1 with all receipts and a floor of 0": edit(edit(plain, `"minor":0`, `"minor":1`), "}\n", `,"receipt_floor":0}`+"\n"),
		"version 1.2 without a floor":            edit(plain, `"minor":0`, `"minor":2`),

		"version 1.2": edit(raw, `"minor":1`, `"minor":2`),
		"version 2.1": edit(raw, `"major":1`, `"major":2`),
	} {
		if _, err := DecodeFloored(bad, Limits{}); !errors.Is(err, fsapi.Invalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	short := image
	short.Receipts = nil // the numbers of those that are there fit
	if _, err := EncodeFloored(short, Limits{}); !errors.Is(err, fsapi.Invalid) {
		t.Errorf("the last receipt missing: %v", err)
	}
	old := image
	old.Receipts = slices.Clone(image.Receipts)
	old.Receipts[0].Sequence = 1 // as many as there must be, and one from below the floor
	if _, err := EncodeFloored(old, Limits{}); !errors.Is(err, fsapi.Invalid) {
		t.Errorf("a receipt below the floor: %v", err)
	}
	if _, err := DecodeFloored(raw, Limits{FileBytes: 100}); !errors.Is(err, fsapi.NoSpace) {
		t.Errorf("too large: %v", err)
	}

	if _, err := EncodeImage(image, Limits{}); !errors.Is(err, fsapi.Unsupported) {
		t.Errorf("EncodeImage: %v", err)
	}
	if _, err := DecodeImage(raw, Limits{}); !errors.Is(err, fsapi.Invalid) {
		t.Errorf("DecodeImage: %v", err)
	}
	f := fixtureFor(t, "simulator")
	f.apply(f.create("file", fsapi.Regular, objectID(2)))
	own, err := f.store.Capture(t.Context(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	own.Image = raised(t, own.Image, 1)
	if s, err := Open(t.Context(), f.data, f.journal, f.config, own.Image); !errors.Is(err, fsapi.Unsupported) || s != nil {
		t.Errorf("Open: %v", err)
	}
	empty := fixtureFor(t, "simulator")
	if s, err := Restore(t.Context(), empty.data, empty.journal, f.config, own, 1<<20); !errors.Is(err, fsapi.Unsupported) || s != nil || !strings.Contains(err.Error(), "receipt floor") {
		t.Errorf("Restore: %v", err)
	}
}
