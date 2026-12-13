package emergency

import (
	"bytes"
	"os"
	"testing"
)

// fuzzControlCodec: any object or bare payload a decoder accepts re-encodes
// to exactly the same bytes (one canonical form), under both minors.
func fuzzControlCodec[T any](f *testing.F, seeds []string, kind Kind,
	dec func([]byte, uint16) (T, error), enc func(T, uint16) ([]byte, error)) {
	for _, name := range seeds {
		raw, err := os.ReadFile("testdata/control/" + name + ".hex")
		if err != nil {
			f.Fatal(err)
		}
		b, err := decodeHexLine(raw)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b)
		f.Add(b[objectPrefixLen : len(b)-4]) // the bare payload
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		for _, minor := range []uint16{Minor20, Minor21} {
			if v, err := decodeTypedObject(in, kind, minor, dec); err == nil {
				out, err := encodeTypedObject(kind, v, minor, enc)
				if err != nil || !bytes.Equal(out, in) {
					t.Fatalf("accepted 2.%d object is not canonical: %v", minor, err)
				}
			}
			if v, err := dec(in, minor); err == nil {
				out, err := enc(v, minor)
				if err != nil || !bytes.Equal(out, in) {
					t.Fatalf("accepted 2.%d payload is not canonical: %v", minor, err)
				}
			}
		}
	})
}

func FuzzPlanObject(f *testing.F) {
	fuzzControlCodec(f, []string{"plan_object", "plan21_object"}, KindPlan, DecodePlan, EncodePlan)
}

func FuzzSelectionObject(f *testing.F) {
	fuzzControlCodec(f, []string{"selection_object"}, KindSelection, DecodeSelection, EncodeSelection)
}

func FuzzControlObject(f *testing.F) {
	fuzzControlCodec(f, []string{"control_object"}, KindControl, DecodeControl, EncodeControl)
}

func FuzzGrantObject(f *testing.F) {
	fuzzControlCodec(f, []string{"grant_object"}, KindGrant, DecodeGrant, EncodeGrant)
}

func FuzzLossIdentityObject(f *testing.F) {
	fuzzControlCodec(f, []string{"loss_identity_object"}, KindLossIdentity, DecodeLossIdentity, EncodeLossIdentity)
}

func FuzzLaunchEvidenceObject(f *testing.F) {
	fuzzControlCodec(f, []string{"launch_evidence_object"}, KindLaunchEvidence, DecodeLaunchEvidence, EncodeLaunchEvidence)
}

func FuzzRevocationObject(f *testing.F) {
	fuzzControlCodec(f, []string{"revocation_object"}, KindRevocation, DecodeRevocation, EncodeRevocation)
}

func FuzzRegistryFrontierObject(f *testing.F) {
	fuzzControlCodec(f, []string{"frontier_object"}, KindRegistryFrontier, DecodeRegistryFrontier, EncodeRegistryFrontier)
}

func FuzzPointer(f *testing.F) {
	raw, err := os.ReadFile("testdata/control/control_pointer.hex")
	if err != nil {
		f.Fatal(err)
	}
	b, err := decodeHexLine(raw)
	if err != nil {
		f.Fatal(err)
	}
	f.Add(b)
	f.Fuzz(func(t *testing.T, in []byte) {
		for _, k := range []Kind{KindControl, KindPublication, KindRegistryFrontier} {
			ref, err := DecodePointer(in, k)
			if err != nil {
				continue
			}
			out, err := EncodePointer(ref)
			if err != nil || !bytes.Equal(out, in) {
				t.Fatalf("accepted pointer is not canonical: %v", err)
			}
		}
	})
}
