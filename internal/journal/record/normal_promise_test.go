package record

import (
	"bytes"
	"crypto/sha256"
	"testing"
)

func promiseFixture() TransitionPromise {
	return TransitionPromise{Transition: UUID{15: 9}, PredecessorAuthority: sha256.Sum256([]byte("pred")),
		RegistryRevision: 3, Epoch: 8, Term: 4,
		Exclusions: []NormalRef{{Stream: OriginStream{Cluster: UUID{15: 7}, Volume: UUID{15: 1}, Generation: UUID{15: 5}, Configuration: UUID{15: 6}, Epoch: 1, Origin: UUID{15: 2}, Journal: UUID{15: 4}}, Sequence: 1, Creator: Launch{Node: UUID{15: 2}, Incarnation: UUID{15: 3}}, Kind: NormalCloseKind, SHA256: sha256.Sum256([]byte("x"))}}}
}

func TestTransitionPromiseBodyRoundTrip(t *testing.T) {
	p := promiseFixture()
	b, err := EncodeTransitionPromise(p)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeTransitionPromise(b)
	if err != nil {
		t.Fatal(err)
	}
	again, err := EncodeTransitionPromise(got)
	if err != nil || !bytes.Equal(again, b) {
		t.Fatalf("round trip differs: %v", err)
	}
	// The body is the payload of a kind-13 record, without any envelope.
	if bytes.HasPrefix(b, []byte("HFSN")) {
		t.Fatal("body carries an envelope")
	}
}

func TestTransitionPromiseBodyRejects(t *testing.T) {
	p := promiseFixture()
	p.Epoch = 0
	if _, err := EncodeTransitionPromise(p); err == nil {
		t.Fatal("zero epoch encoded")
	}
	b, err := EncodeTransitionPromise(promiseFixture())
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]byte{nil, b[:len(b)-1], append(append([]byte(nil), b...), 0)} {
		if _, err := DecodeTransitionPromise(bad); err == nil {
			t.Fatalf("accepted %d bytes", len(bad))
		}
	}
}
