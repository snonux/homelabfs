package hostreg

import (
	"encoding/hex"
	"fmt"

	"git.buetow.org/homelabfs/internal/emergency/launchverify"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

// LaunchPins are the launch-evidence pins of a validated binding: its run,
// host boot and the three broker digests. Nothing else selects or
// parameterises the verifier (D11).
func (b Binding) LaunchPins() (launchverify.Pins, error) {
	if err := b.Validate(); err != nil {
		return launchverify.Pins{}, err
	}
	cfg, err := b.config()
	if err != nil {
		return launchverify.Pins{}, err
	}
	p := launchverify.Pins{Run: cfg.Enrollment.Run, HostBoot: cfg.HostBoot}
	for _, h := range []struct {
		field, value string
		into         *[32]byte
	}{{"broker_policy_sha256", b.BrokerPolicySHA256, &p.PolicySHA256},
		{"broker_allowlist_sha256", b.BrokerAllowlistSHA256, &p.AllowlistSHA256},
		{"broker_attestation_key_sha256", b.BrokerAttestationKeySHA256, &p.AttestationKeySHA256}} {
		raw, err := hex.DecodeString(h.value)
		if err != nil || len(raw) != len(h.into) {
			return launchverify.Pins{}, fmt.Errorf("hostreg: binding %s", h.field)
		}
		copy(h.into[:], raw)
	}
	return p, nil
}

// LaunchVerifier is the pinned form-2 launch-evidence verifier of this
// installation over a read-only view of the broker's records. Without a
// broker store, or with a binding whose pins do not parse, it is the
// refusing default. The daemon has no broker store yet (broker task W9),
// so it passes nil.
func (in *Installed) LaunchVerifier(broker launchverify.Reader) em.LaunchEvidenceVerifier {
	p, err := in.Binding.LaunchPins()
	if err != nil {
		return em.DefaultLaunchEvidenceVerifier()
	}
	return launchverify.New(p, broker)
}
