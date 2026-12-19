package hostreg_test

import (
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/emergency/hostreg"
	"git.buetow.org/homelabfs/internal/emergency/hostreg/hostregtest"
	"git.buetow.org/homelabfs/internal/emergency/launchverify"
	"git.buetow.org/homelabfs/internal/fencebroker"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

// The verifier's pins are exactly the binding's run, host boot and three
// broker digests; a binding that does not validate yields no pins.
func TestLaunchPinsComeFromTheBinding(t *testing.T) {
	f := hostregtest.New(t)
	got, err := f.Binding.LaunchPins()
	want := launchverify.Pins{Run: hostregtest.ID(2), HostBoot: hostregtest.ID(0x63), PolicySHA256: hostregtest.Hash(0xb1),
		AllowlistSHA256: hostregtest.Hash(0xb4), AttestationKeySHA256: hostregtest.Hash(0xb5)}
	if err != nil || got != want {
		t.Fatalf("LaunchPins = %+v, %v; want %+v", got, err, want)
	}
	bad := f.Binding
	bad.BrokerAttestationKeySHA256 = strings.Repeat("0", 64)
	if p, err := bad.LaunchPins(); err == nil || p != (launchverify.Pins{}) {
		t.Fatalf("zero attestation key pin: %+v, %v", p, err)
	}
}

// Without a broker store the installation's verifier is the refusing
// default; with one it is the pinned verifier, which refuses evidence it
// cannot resolve for a reason other than "unimplemented".
func TestInstalledLaunchVerifier(t *testing.T) {
	f := hostregtest.New(t)
	f.Enroll()
	in, err := hostreg.Open(t.Context(), f.Binding, f.Policy)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = in.Close() })
	e := em.LaunchEvidence{VerifierVersion: 2, CoverageForm: 2, RequestMajor: 2}
	if err := in.LaunchVerifier(nil).VerifyLaunchEvidence(e, em.Plan{}, em.Minor20); !errors.Is(err, em.ErrVerifierUnimplemented) {
		t.Fatalf("no broker store: %v, want ErrVerifierUnimplemented", err)
	}
	err = in.LaunchVerifier(fencebroker.NewMemStore()).VerifyLaunchEvidence(e, em.Plan{}, em.Minor20)
	if !errors.Is(err, launchverify.ErrRefused) || errors.Is(err, em.ErrVerifierUnimplemented) {
		t.Fatalf("empty broker store: %v, want ErrRefused from the pinned verifier", err)
	}
}
