package emergency

import (
	"bytes"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The number 2 has two meanings: an E2 document says 2 and holds the fields of
// request version 1, and the transaction wire says 2 and holds two more. Neither
// reader may take the other's bytes, because both hash them without a domain.
func TestAttackTheTwoVersions2KeepApart(t *testing.T) {
	r := *fxRequestDocumentOriginal(t)
	for _, minor := range []uint16{Minor20, Minor21} {
		doc := RequestDocument2{Class: DocumentOriginal, ID: fxRequest(), Original: &r}
		b, err := doc.encode(minor)
		if err != nil {
			t.Fatal(err)
		}
		for _, tail := range [][]byte{nil, {0, 0}} {
			if got, err := record.DecodeOriginal(append(bytes.Clone(b[1:]), tail...)); err == nil {
				t.Fatalf("2.%d: an E2 document reads as a request of version %d", minor, got.Version)
			}
		}
	}
	// A request of version 2 without objects still encodes as an E2 document and
	// loses its version: nothing converts one today, and a converter must not
	// lean on the encoder to refuse it.
	one, err := (RequestDocument2{Class: DocumentOriginal, ID: fxRequest(), Original: &r}).encode(Minor21)
	if err != nil {
		t.Fatal(err)
	}
	bare := r
	bare.Version = 2
	two, err := (RequestDocument2{Class: DocumentOriginal, ID: fxRequest(), Original: &bare}).encode(Minor21)
	if err != nil || !bytes.Equal(one, two) {
		t.Fatalf("the encoder tells the versions apart now, change this test: %v", err)
	}
}
