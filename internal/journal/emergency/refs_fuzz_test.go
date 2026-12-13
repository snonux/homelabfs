package emergency

import (
	"bytes"
	"os"
	"testing"
)

// fuzzMinors runs decode for both minors on one input.
func fuzzMinors(t *testing.T, in []byte, decode func([]byte, uint16) ([]byte, error)) {
	t.Helper()
	for _, minor := range []uint16{Minor20, Minor21} {
		out, err := decode(in, minor)
		if err != nil {
			continue
		}
		if !bytes.Equal(out, in) {
			t.Fatalf("2.%d: accepted bytes did not round trip\nin  %x\nout %x", minor, in, out)
		}
	}
}

// FuzzDecodeRecordRef: any accepted RecordRef re-encodes to its input.
func FuzzDecodeRecordRef(f *testing.F) {
	for _, n := range []string{"normal_ref", "normal_v2_ref", "emergency_ref", "v21/normal3_record_ref"} {
		seedFixture(f, n)
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		fuzzMinors(t, in, func(b []byte, minor uint16) ([]byte, error) {
			ref, err := DecodeRecordRef(b, minor)
			if err != nil {
				return nil, err
			}
			out, err := ref.Encode(minor)
			if err != nil {
				t.Fatalf("accepted ref does not encode: %v", err)
			}
			return out, nil
		})
	})
}

// FuzzDecodeAuthorityRef: any accepted AuthorityRef re-encodes to its input.
func FuzzDecodeAuthorityRef(f *testing.F) {
	for _, n := range []string{"normal_authority", "emergency_authority", "v21/normal3_authority_ref"} {
		seedFixture(f, n)
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		fuzzMinors(t, in, func(b []byte, minor uint16) ([]byte, error) {
			a, err := DecodeAuthorityRef(b, minor)
			if err != nil {
				return nil, err
			}
			out, err := a.Encode(minor)
			if err != nil {
				t.Fatalf("accepted authority does not encode: %v", err)
			}
			return out, nil
		})
	})
}

// FuzzDecodeRequestID2: any accepted RequestID2 re-encodes to its input.
func FuzzDecodeRequestID2(f *testing.F) {
	for _, n := range []string{"old_id", "new_id", "later_id", "v21/request_id_tag3"} {
		seedFixture(f, n)
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		fuzzMinors(t, in, func(b []byte, minor uint16) ([]byte, error) {
			id, err := DecodeRequestID2(b, minor)
			if err != nil {
				return nil, err
			}
			out, err := id.Encode(minor)
			if err != nil {
				t.Fatalf("accepted ID does not encode: %v", err)
			}
			return out, nil
		})
	})
}

// FuzzDecodeSuccessorDescriptor: any accepted descriptor re-encodes to its
// input.
func FuzzDecodeSuccessorDescriptor(f *testing.F) {
	for _, n := range []string{"successor_descriptor", "normal_authority", "v21/normal3_authority_ref"} {
		seedFixture(f, n)
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		fuzzMinors(t, in, func(b []byte, minor uint16) ([]byte, error) {
			d, err := DecodeSuccessorDescriptor(b, minor)
			if err != nil {
				return nil, err
			}
			out, err := d.Encode(minor)
			if err != nil {
				t.Fatalf("accepted descriptor does not encode: %v", err)
			}
			return out, nil
		})
	})
}

// FuzzDecodeEmergencyAuthority: any accepted kind-1 payload re-encodes to
// its input, under both minors.
func FuzzDecodeEmergencyAuthority(f *testing.F) {
	raw, err := decodeHexFixture("emergency_object")
	if err != nil {
		f.Fatal(err)
	}
	f.Add(raw[objectPrefixLen : len(raw)-4])
	f.Fuzz(func(t *testing.T, in []byte) {
		fuzzMinors(t, in, func(b []byte, minor uint16) ([]byte, error) {
			a, err := DecodeEmergencyAuthority(b, minor)
			if err != nil {
				return nil, err
			}
			out, err := EncodeEmergencyAuthority(a, minor)
			if err != nil {
				t.Fatalf("accepted authority does not encode: %v", err)
			}
			return out, nil
		})
	})
}

func decodeHexFixture(name string) ([]byte, error) {
	raw, err := os.ReadFile("testdata/" + name + ".hex")
	if err != nil {
		return nil, err
	}
	return decodeHexLine(raw)
}
