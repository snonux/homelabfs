package fencebroker

import (
	"crypto/sha256"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
)

// ReadGuard returns the binding the broker attested, and refuses a VM
// without a tombstone, a tombstone stored under another VM's name, one
// that does not revoke the launch asked for, and undecodable bytes.
func TestReadGuard(t *testing.T) {
	r := newRig(t)
	res := mustComplete(t, r, encode(t, request(t, 0, 0x5a)))
	signed, err := codec.DecodeAttestation(res.Attestation, codec.Form1)
	if err != nil {
		t.Fatal(err)
	}
	g, err := ReadGuard(r.store, uid(0x10), oldLaunch(0))
	if err != nil || g != signed.Body.Guard {
		t.Fatalf("ReadGuard = %+v, %v; attested %+v", g, err, signed.Body.Guard)
	}
	raw, err := r.store.Get(guardPath(uid(0x10)))
	if err != nil || g.SHA256 != sha256.Sum256(raw) {
		t.Fatalf("guard digest is not that of the stored bytes: %v", err)
	}
	if _, err := ReadGuard(r.store, uid(0x11), oldLaunch(1)); !errors.Is(err, ErrIncident) {
		t.Fatalf("VM that was never fenced: %v, want ErrIncident", err)
	}
	if _, err := ReadGuard(r.store, uid(0x10), oldLaunch(1)); !errors.Is(err, ErrInhibited) {
		t.Fatalf("launch the tombstone does not revoke: %v, want ErrInhibited", err)
	}
	if err := r.store.Put(guardPath(uid(0x11)), raw); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadGuard(r.store, uid(0x11), oldLaunch(0)); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("tombstone of another VM: %v, want ErrCorrupt", err)
	}
	if err := r.store.Put(guardPath(uid(0x11)), raw[:len(raw)-1]); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadGuard(r.store, uid(0x11), oldLaunch(1)); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("truncated tombstone: %v, want ErrCorrupt", err)
	}
	if AttestationPath(res.Ref) != attestPath(res.Ref) {
		t.Fatal("AttestationPath differs from the broker's own name")
	}
}
