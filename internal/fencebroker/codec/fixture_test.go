package codec

import (
	"crypto/ed25519"
	"crypto/sha256"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Fixtures are deterministic so the golden vectors are stable: Ed25519
// signing is deterministic for a fixed seed and message.

func uid(b byte) record.UUID { return record.UUID{15: b, 0: 0x40} }

func hashOf(b byte) record.Hash {
	var h record.Hash
	for i := range h {
		h[i] = b
	}
	return h
}

func seedKey(b byte) ed25519.PrivateKey {
	seed := make([]byte, ed25519.SeedSize)
	for i := range seed {
		seed[i] = b
	}
	return ed25519.NewKeyFromSeed(seed)
}

var brokerKey = seedKey(0x11)

func fixtureAllowlist() Allowlist {
	targets := make([]EnrolledTarget, 0, 3)
	for i, name := range []string{"hfs-test0", "hfs-test1", "hfs-test2"} {
		n := byte(i)
		targets = append(targets, EnrolledTarget{
			Name: name, VM: uid(0x10 + n), Node: uid(0x20 + n), Cluster: uid(0x30),
			ConfigPath:   "/zroot/bhyve/homelabfs-lab/" + name + "/" + name + ".conf",
			ConfigSHA256: hashOf(0xc0 + n),
			Datasets:     []uint64{1000 + uint64(n), 2000 + uint64(n)},
			Disks:        []record.Hash{hashOf(0xd0 + n)},
		})
	}
	var key [32]byte
	copy(key[:], brokerKey.Public().(ed25519.PublicKey))
	return Allowlist{
		HostKeySHA256: hashOf(0xa1), Datastore: Datastore, Root: DatastoreRoot,
		AttestationKey: key, Targets: targets,
	}
}

func mustAllowlist(t testing.TB) ([]byte, record.Hash) {
	t.Helper()
	b, err := EncodeAllowlist(fixtureAllowlist())
	if err != nil {
		t.Fatalf("EncodeAllowlist: %v", err)
	}
	return b, sha256.Sum256(b)
}

func authority(volume byte, epoch uint64) record.Authority {
	return record.Authority{
		Volume: uid(volume), Generation: uid(0x51), Configuration: uid(0x52),
		Epoch: epoch, Owner: uid(0x20), Partner: uid(0x21),
		Members:         []record.UUID{uid(0x20), uid(0x21), uid(0x22)},
		CoordinatorTerm: 7, OwnerIncarnation: uid(0x60), PartnerIncarnation: uid(0x61),
	}
}

func baseRequest(t testing.TB, form uint8) Request {
	_, digest := mustAllowlist(t)
	return Request{
		Form: form, Run: uid(0x70), PolicySHA256: PolicyDigest(), AllowlistSHA256: digest,
		Recovery:           uid(0x71),
		Target:             Target{VM: uid(0x10), Launch: NodeLaunch{Node: uid(0x20), Incarnation: uid(0x60), Launch: uid(0x72)}},
		ServingGenerations: []record.UUID{uid(0x73), uid(0x74)},
		Views:              []record.UUID{uid(0x75), uid(0x76)},
		Nonce:              hashOf(0x5a),
		Authorization:      record.Artifact{Kind: 6, ID: uid(0x77), Length: 512, SHA256: hashOf(0x66)},
	}
}

func fixtureRequest1(t testing.TB) Request {
	r := baseRequest(t, Form1)
	r.Form1 = Form1Binding{
		PlanSHA256:   hashOf(0x99),
		Predecessors: []record.Authority{authority(0x01, 4), authority(0x02, 4)},
		Successors:   []record.Authority{authority(0x01, 5), authority(0x02, 5)},
	}
	return r
}

func fixtureDescriptor(volume byte) []byte {
	b, err := appendAuthority(nil, authority(volume, 9))
	if err != nil {
		panic(err)
	}
	return append([]byte{1}, b...)
}

func fixtureRequest2(t testing.TB) Request {
	r := baseRequest(t, Form2)
	d1, d2 := fixtureDescriptor(0x01), fixtureDescriptor(0x02)
	r.Form2 = Form2Binding{
		Plan: ObjectRef{Kind: 2, Length: 4096, SHA256: hashOf(0x98)},
		FencePredecessors: []PredecessorAuthority{
			{Volume: uid(0x01), Authority: AuthorityRef{Tag: 1, Normal: authority(0x01, 4)}},
			{Volume: uid(0x02), Authority: AuthorityRef{Tag: 2, Volume: uid(0x02), Emergency: ObjectRef{Kind: 1, Length: 900, SHA256: hashOf(0x97)}}},
		},
		SuccessorRefs: []ProspectiveRef{{Index: 0, DescriptorSHA256: sha256.Sum256(d1)}, {Index: 1, DescriptorSHA256: sha256.Sum256(d2)}},
		Descriptors:   [][]byte{d1, d2},
	}
	return r
}

func mustRequest(t testing.TB, r Request) []byte {
	t.Helper()
	b, err := EncodeRequest(r)
	if err != nil {
		t.Fatalf("EncodeRequest: %v", err)
	}
	return b
}

func fixtureBody(t testing.TB, r Request) AttestationBody {
	return AttestationBody{
		Form: r.Form, Request: mustRequest(t, r),
		Observation: Observation{Exit: 1, NoDomain: 1, NoReplacement: 1},
		Guard:       GuardBinding{Guard: uid(0x80), Revision: 3, SHA256: hashOf(0x81)},
		HostBoot:    uid(0x82), BrokerBoot: uid(0x83), Ordinal: 42,
		Requested: record.Time{Seconds: 1_800_000_000},
		Stopped:   record.Time{Seconds: 1_800_000_001, Nanoseconds: 5},
		Observed:  record.Time{Seconds: 1_800_000_030, Nanoseconds: 999_999_999},
	}
}

func mustSigned(t testing.TB, b AttestationBody, key ed25519.PrivateKey) []byte {
	t.Helper()
	s, err := SignAttestation(b, key)
	if err != nil {
		t.Fatalf("SignAttestation: %v", err)
	}
	return s
}
