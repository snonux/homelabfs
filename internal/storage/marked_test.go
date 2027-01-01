package storage

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// markedImage has a file and a directory, all with a name and none that was removed.
func markedImage(t *testing.T) Image {
	t.Helper()
	f := fixtureFor(t, "simulator")
	f.apply(f.create("file", fsapi.Regular, objectID(2)))
	f.apply(f.write(objectID(2), 0, []byte("one")))
	f.apply(f.create("dir", fsapi.Directory, objectID(3)))
	whole, err := f.store.Capture(t.Context(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	return whole.Image
}

// A catalog that stands alone says itself that its files end with their last name, and only such a one does. Who does not
// know the rule refuses it. Without the mark the bytes are those of before.
func TestMarkedCatalog(t *testing.T) {
	image := markedImage(t)
	for _, floor := range []uint64{0, image.Position.Sequence} {
		x, err := RaiseReceiptFloor(image, floor)
		if err != nil {
			t.Fatal(err)
		}
		plain, err := EncodeFloored(x, Limits{})
		if err != nil {
			t.Fatal(err)
		}
		if again, err := EncodeMarked(x, Limits{}); err != nil || !bytes.Equal(again, plain) {
			t.Fatalf("without the mark it has other bytes: %v", err)
		}
		x.NamelessEnd = true
		raw, err := EncodeMarked(x, Limits{})
		if err != nil {
			t.Fatal(err)
		}
		if got, err := DecodeMarked(raw, Limits{}); err != nil || !got.NamelessEnd || got.ReceiptFloor != floor || len(got.Objects) != len(x.Objects) {
			t.Fatalf("%+v, %v", got, err)
		} else if back, err := EncodeMarked(got, Limits{}); err != nil || !bytes.Equal(back, raw) {
			t.Fatalf("it does not come back: %v", err)
		}
		if _, err := DecodeFloored(raw, Limits{}); err == nil {
			t.Error("a reader that does not know the mark takes it")
		}
		for name, change := range map[string]func(map[string]any){
			"the mark says no":  func(m map[string]any) { m["nameless_end"] = false },
			"no mark":           func(m map[string]any) { delete(m, "nameless_end") },
			"an unknown field":  func(m map[string]any) { m["more"] = 1 },
			"an unknown minor":  func(m map[string]any) { m["minor"] = 3 },
			"another minor":     func(m map[string]any) { m["minor"] = 1 },
			"a floor too high":  func(m map[string]any) { m["receipt_floor"] = 99 },
			"without the floor": func(m map[string]any) { delete(m, "receipt_floor") },
		} {
			var m map[string]any
			if err := json.Unmarshal(raw, &m); err != nil {
				t.Fatal(err)
			}
			change(m)
			bad, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := DecodeMarked(append(bad, '\n'), Limits{}); err == nil {
				t.Errorf("floor %d: %s is taken", floor, name)
			}
		}
	}
}

// The mark on files that have what the rule takes away is refused, when written and when read.
func TestMarkedCatalogWithATrace(t *testing.T) {
	image := markedImage(t)
	image.NamelessEnd = true
	raw, err := EncodeMarked(image, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	trace := Entry{Parent: image.Root, Name: "zz", Revision: 2}
	bad := CopyImage(image)
	bad.Entries = append(bad.Entries, trace)
	if _, err := EncodeMarked(bad, Limits{}); !errors.Is(err, fsapi.Unsupported) {
		t.Errorf("written: %v", err)
	}
	var w markedWire
	if err := strictJSON(raw, &w); err != nil {
		t.Fatal(err)
	}
	v := entryHeader(trace)
	v.Name = "eno="
	w.Entries = append(w.Entries, v)
	if raw, err = jsonBytes(w); err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeMarked(raw, Limits{}); !errors.Is(err, fsapi.Unsupported) {
		t.Errorf("read: %v", err)
	}
	if !reflect.DeepEqual(image.Entries, CopyImage(image).Entries) {
		t.Fatal("changed")
	}
}
