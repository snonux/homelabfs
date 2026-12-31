package codec

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite golden vectors")

func checkGolden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", name+".hex")
	if *update {
		if err := os.WriteFile(path, []byte(hex.EncodeToString(got)+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden %s: %v", path, err)
	}
	want, err := hex.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatalf("golden %s: %v", path, err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s: encoding differs from golden vector", name)
	}
}

func goldenVectors(t *testing.T) map[string][]byte {
	allow, _ := mustAllowlist(t)
	r1, r2 := fixtureRequest1(t), fixtureRequest2(t)
	return map[string][]byte{
		"allowlist":           allow,
		"request_form1":       mustRequest(t, r1),
		"request_form2":       mustRequest(t, r2),
		"attestation_form1":   mustSigned(t, fixtureBody(t, r1), brokerKey),
		"attestation_form2":   mustSigned(t, fixtureBody(t, r2), brokerKey),
		"recorded_stop":       mustRecorded(t, fixtureStop(t)),
		"recorded_host_boot":  mustRecorded(t, fixtureRestart(t)),
		"recorded_later":      mustRecorded(t, fixtureLater(t)),
		"recorded_later_cold": mustRecorded(t, atCold(fixtureLater(t))),
		"question_later":      func() []byte { b, _ := EncodeStopQuestion(fixtureLater(t).Question); return b }(),
		"policy_digest":       func() []byte { d := PolicyDigest(); return d[:] }(),
		"mechanism":           Mechanism[:],
		"allowlist_sha256":    func() []byte { d := sha256.Sum256(allow); return d[:] }(),
		"attestation_key_pub": func() []byte { k := fixtureAllowlist().AttestationKey; return k[:] }(),
	}
}

func TestGoldenVectors(t *testing.T) {
	for name, got := range goldenVectors(t) {
		checkGolden(t, name, got)
	}
}

// The pinned constants are part of the spec text.
func TestPinnedConstants(t *testing.T) {
	if got := hex.EncodeToString(Mechanism[:]); got != "31562d83ba9a477d9c71404bc8fa4b76" {
		t.Fatalf("mechanism UUID %s", got)
	}
	policy := []byte{0, 0, 0, 17}
	policy = append(policy, "native-vm-stop-v1"...)
	policy = append(policy, Mechanism[:]...)
	policy = append(policy, 0, 1, 0xd4, 0xc0, 0, 0, 0x27, 0x10, 3)
	if PolicyDigest() != sha256.Sum256(policy) {
		t.Fatal("policy digest does not match the spec byte layout")
	}
}
