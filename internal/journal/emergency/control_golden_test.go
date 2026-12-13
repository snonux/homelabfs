package emergency

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

func mustHex32(s string) [32]byte {
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != 32 {
		panic("bad hex32")
	}
	return [32]byte(b)
}

// TestControlGoldenManifest checks every EM04 fixture against its manifest.
func TestControlGoldenManifest(t *testing.T) {
	raw, err := os.ReadFile("testdata/control/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest map[string]vectorInfo
	if err = json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	if len(manifest) != 11 {
		t.Fatalf("control manifest has %d vectors, want 11", len(manifest))
	}
	for name, info := range manifest {
		b := golden(t, "control/"+name)
		sum := sha256.Sum256(b)
		if len(b) != info.Bytes || hex.EncodeToString(sum[:]) != info.SHA256 {
			t.Errorf("%s: fixture bytes do not match manifest", name)
		}
	}
}

// controlCase pins one kind: the Go value must encode to the golden object
// bytes, and decoding the golden bytes must return exactly that value.
type controlCase struct {
	name   string
	minor  uint16
	value  any
	encode func(uint16) ([]byte, error)
	decode func([]byte, uint16) (any, error)
}

func controlCases() []controlCase {
	plan20, plan21 := ctlPlan20(), ctlPlan21()
	sel, ctl, grant := ctlSelection(), ctlControl(), ctlGrant()
	loss, ev, rev, fr := ctlLossIdentity(), ctlLaunchEvidence(), ctlRevocation(), ctlFrontier()
	return []controlCase{
		{"plan_object", Minor20, plan20, func(m uint16) ([]byte, error) { return EncodePlanObject(plan20, m) },
			func(b []byte, m uint16) (any, error) { return DecodePlanObject(b, m) }},
		{"plan21_object", Minor21, plan21, func(m uint16) ([]byte, error) { return EncodePlanObject(plan21, m) },
			func(b []byte, m uint16) (any, error) { return DecodePlanObject(b, m) }},
		{"selection_object", Minor20, sel, func(m uint16) ([]byte, error) { return EncodeSelectionObject(sel, m) },
			func(b []byte, m uint16) (any, error) { return DecodeSelectionObject(b, m) }},
		{"control_object", Minor20, ctl, func(m uint16) ([]byte, error) { return EncodeControlObject(ctl, m) },
			func(b []byte, m uint16) (any, error) { return DecodeControlObject(b, m) }},
		{"grant_object", Minor20, grant, func(m uint16) ([]byte, error) { return EncodeGrantObject(grant, m) },
			func(b []byte, m uint16) (any, error) { return DecodeGrantObject(b, m) }},
		{"loss_identity_object", Minor20, loss, func(m uint16) ([]byte, error) { return EncodeLossIdentityObject(loss, m) },
			func(b []byte, m uint16) (any, error) { return DecodeLossIdentityObject(b, m) }},
		{"launch_evidence_object", Minor20, ev, func(m uint16) ([]byte, error) { return EncodeLaunchEvidenceObject(ev, m) },
			func(b []byte, m uint16) (any, error) { return DecodeLaunchEvidenceObject(b, m) }},
		{"revocation_object", Minor20, rev, func(m uint16) ([]byte, error) { return EncodeRevocationObject(rev, m) },
			func(b []byte, m uint16) (any, error) { return DecodeRevocationObject(b, m) }},
		{"frontier_object", Minor20, fr, func(m uint16) ([]byte, error) { return EncodeRegistryFrontierObject(fr, m) },
			func(b []byte, m uint16) (any, error) { return DecodeRegistryFrontierObject(b, m) }},
	}
}

func TestControlGoldenRoundTrip(t *testing.T) {
	for _, c := range controlCases() {
		t.Run(c.name, func(t *testing.T) {
			want := golden(t, "control/"+c.name)
			got, err := c.encode(c.minor)
			if err != nil {
				t.Fatalf("encode: %v", err)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("encode differs from golden\n got %x\nwant %x", got, want)
			}
			back, err := c.decode(want, c.minor)
			if err != nil {
				t.Fatalf("decode: %v", err)
			}
			if !reflect.DeepEqual(back, c.value) {
				t.Fatalf("decode differs\n got %+v\nwant %+v", back, c.value)
			}
			// The other minor never reads these bytes.
			if _, err := c.decode(want, c.minor^1); err == nil {
				t.Fatal("other minor decoded the object")
			}
		})
	}
}

// TestControlGoldenHistory3 decodes the EM01 2.1 history3 and cut vectors.
func TestControlGoldenHistory3(t *testing.T) {
	b := golden(t, "v21/history3")
	h, err := DecodeHistory3(b)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(h, ctlHistory3()) {
		t.Fatalf("history3 differs: %+v", h)
	}
	again, err := h.Encode()
	if err != nil || !bytes.Equal(again, b) {
		t.Fatalf("history3 re-encode: %v", err)
	}
	for _, name := range []string{"v21/normal3_cut", "v21/emergency_cut"} {
		raw := golden(t, name)
		c, err := DecodeCut(raw)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if again, err := c.Encode(); err != nil || !bytes.Equal(again, raw) {
			t.Fatalf("%s re-encode: %v", name, err)
		}
	}
	obs := golden(t, "v21/policy_observation")
	o, err := DecodePolicyObservation(obs)
	if err != nil || !reflect.DeepEqual(o, ctlPlan21().Observed) {
		t.Fatalf("policy observation: %v %+v", err, o)
	}
}

func TestControlGoldenFrontierSigningInput(t *testing.T) {
	got, err := FrontierSigningInput(ctlFrontier(), Minor20)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, golden(t, "control/frontier_signing_input")) {
		t.Fatalf("signing input differs: %x", got)
	}
}

func TestControlGoldenPointer(t *testing.T) {
	want := golden(t, "control/control_pointer")
	got, err := EncodePointer(ctlControlRef())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) || len(got) != PointerLength {
		t.Fatalf("pointer differs: %x", got)
	}
	ref, err := DecodePointer(want, KindControl)
	if err != nil || ref != ctlControlRef() {
		t.Fatalf("decode pointer: %v %+v", err, ref)
	}
}
