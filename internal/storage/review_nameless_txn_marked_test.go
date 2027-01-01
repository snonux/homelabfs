package storage

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Review of catalog version 1.2 (r15): no other spelling of a marked image is taken, and none is taken for one without the mark.
func TestReviewNamelessMarkedCatalogHasOneForm(t *testing.T) {
	image := markedImage(t)
	image.NamelessEnd = true
	raw, err := EncodeMarked(image, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := DecodeMarked(raw, Limits{}); err != nil || !got.NamelessEnd {
		t.Fatal(err)
	}
	if got, err := EncodeMarked(image, Limits{FileBytes: int64(len(raw))}); err != nil || !bytes.Equal(got, raw) {
		t.Fatalf("with exactly its room: %v", err)
	}
	if _, err := EncodeMarked(image, Limits{FileBytes: int64(len(raw)) - 1}); !errors.Is(err, fsapi.NoSpace) {
		t.Fatalf("with too little room: %v", err)
	}
	if _, err := DecodeMarked(raw, Limits{FileBytes: int64(len(raw)) - 1}); !errors.Is(err, fsapi.NoSpace) {
		t.Fatalf("too large to read: %v", err)
	}
	text := string(raw)
	for name, other := range map[string]string{
		"1.2 without the mark":     strings.Replace(text, `"nameless_end":true`, `"nameless_end":false`, 1),
		"1.2 with no such field":   strings.Replace(text, `,"nameless_end":true`, ``, 1),
		"1.1 with the mark":        strings.Replace(text, `"minor":2`, `"minor":1`, 1),
		"1.0 with the mark":        strings.Replace(text, `"minor":2`, `"minor":0`, 1),
		"1.3":                      strings.Replace(text, `"minor":2`, `"minor":3`, 1),
		"the mark twice":           strings.Replace(text, `"nameless_end":true`, `"nameless_end":true,"nameless_end":true`, 1),
		"the minor twice, 1 and 2": strings.Replace(text, `"minor":2`, `"minor":1,"minor":2`, 1),
		"an unknown field":         strings.Replace(text, `"nameless_end":true`, `"nameless_end":true,"x":1`, 1),
	} {
		if other == text {
			t.Fatalf("%s: nothing changed", name)
		}
		if got, err := DecodeMarked([]byte(other), Limits{}); err == nil {
			t.Errorf("%s: taken, with the mark %t", name, got.NamelessEnd)
		}
	}
	for name, decode := range map[string]func([]byte, Limits) (Image, error){"DecodeImage": DecodeImage, "DecodeFloored": DecodeFloored} {
		if _, err := decode(raw, Limits{}); err == nil {
			t.Errorf("%s takes it, and would lose the mark", name)
		}
	}
}
