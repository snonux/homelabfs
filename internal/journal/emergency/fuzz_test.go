package emergency

import (
	"bytes"
	"encoding/hex"
	"os"
	"strings"
	"testing"
)

func decodeHexLine(raw []byte) ([]byte, error) {
	return hex.DecodeString(strings.TrimSpace(string(raw)))
}

func seedFixture(f *testing.F, name string) {
	raw, err := os.ReadFile("testdata/" + name + ".hex")
	if err != nil {
		f.Fatal(err)
	}
	b, err := decodeHexLine(raw)
	if err != nil {
		f.Fatal(err)
	}
	f.Add(b)
}

// FuzzDecodeObject checks that any accepted envelope re-encodes to the exact
// input bytes and that its ObjectRef matches.
func FuzzDecodeObject(f *testing.F) {
	seedFixture(f, "emergency_object")
	seedFixture(f, "approval_object")
	f.Add([]byte("HFS2OBJ\x00"))
	f.Fuzz(func(t *testing.T, in []byte) {
		obj, err := DecodeObject(in)
		if err != nil {
			return
		}
		out, err := EncodeObject(obj.Kind, obj.Payload)
		if err != nil || !bytes.Equal(out, in) {
			t.Fatalf("accepted object did not round trip: %v", err)
		}
		ref, err := RefOf(in)
		if err != nil || ref.Matches(in) != nil {
			t.Fatalf("ref of accepted object: %v", err)
		}
	})
}

// FuzzDecodeApprovalObject checks that any accepted Approval re-encodes to
// the exact input bytes.
func FuzzDecodeApprovalObject(f *testing.F) {
	seedFixture(f, "approval_object")
	f.Fuzz(func(t *testing.T, in []byte) {
		a, err := DecodeApprovalObject(in)
		if err != nil {
			return
		}
		out, err := EncodeApprovalObject(a)
		if err != nil || !bytes.Equal(out, in) {
			t.Fatalf("accepted approval did not round trip: %v", err)
		}
	})
}
