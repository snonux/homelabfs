package record

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/workstats"
)

// TestDecodedReference (task 6m5): for a record that Decode returned it gives what
// ReferenceTo gives, over one hash and one encoding, and it takes no other record or
// bytes: each flipped byte is refused.
func TestDecodedReference(t *testing.T) {
	files, err := os.ReadDir("testdata")
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, f := range files {
		name, ok := strings.CutSuffix(f.Name(), ".hex")
		if !ok {
			continue
		}
		raw := golden(t, name)
		r, err := Decode(raw)
		if err != nil {
			continue // a request, not a frame
		}
		seen++
		want, wantErr := ReferenceTo(r, raw)
		before := workstats.Read()
		got, gotErr := DecodedReference(r, raw)
		did := workstats.Read().Sub(before)
		if !reflect.DeepEqual(got, want) || !reflect.DeepEqual(gotErr, wantErr) {
			t.Fatalf("%s: %+v, %v, want %+v, %v", name, got, gotErr, want, wantErr)
		}
		if _, seal := r.Payload.(SegmentSeal); seal {
			requireDecodedSeal(t, r, raw)
			continue
		}
		if gotErr != nil || did.HashedBytes != int64(len(raw)) || did.EncodedBytes != int64(len(raw)) {
			t.Fatalf("%s: %v, hashed %d and encoded %d of %d bytes", name, gotErr, did.HashedBytes, did.EncodedBytes, len(raw))
		}
		for i := range raw {
			raw[i] ^= 1
			if _, err := DecodedReference(r, raw); err == nil {
				t.Fatalf("%s: byte %d differs from the record and was taken", name, i)
			}
			raw[i] ^= 1
		}
	}
	if seen < 3 {
		t.Fatalf("%d frames", seen)
	}
}

func requireDecodedSeal(t *testing.T, r Record, raw []byte) {
	t.Helper()
	p := r.Payload.(SegmentSeal)
	open := SegmentOpen{Segment: p.Segment, StreamKind: 1, First: p.First, MaximumBytes: MaxSegment}
	other := open
	other.First++
	for _, o := range []SegmentOpen{open, other} {
		want, wantErr := SealReference(r, raw, o)
		got, gotErr := DecodedSealReference(r, raw, o)
		if !reflect.DeepEqual(got, want) || !reflect.DeepEqual(gotErr, wantErr) || (gotErr == nil) != (o.First == p.First) {
			t.Fatalf("%+v, %v, want %+v, %v", got, gotErr, want, wantErr)
		}
	}
	raw[len(raw)-1] ^= 1
	defer func() { raw[len(raw)-1] ^= 1 }()
	if _, err := DecodedSealReference(r, raw, open); err == nil {
		t.Fatal("a SEAL of other bytes was taken")
	}
}
