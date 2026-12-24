package fencebroker

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Attacks of the review of N1 to N4 (REVIEW-mb5-authorizer.md, ninth part).

func (r *rig) setFile(name string, data []byte) {
	r.store.mu.Lock()
	defer r.store.mu.Unlock()
	if data == nil {
		delete(r.store.files, name)
		return
	}
	r.store.files[name] = data
}

func (r *rig) opened() []OpenOperation {
	r.t.Helper()
	open, _, err := OpenOperations(r.store, r.clock.Now())
	if err != nil {
		r.t.Fatal(err)
	}
	return open
}

// signedExit is a store whose broker was killed after the proof about guest vm was stored and before COMPLETED. It
// returns the name of the proof.
func signedExit(t *testing.T, r *rig, vm, nonce byte) string {
	t.Helper()
	before, err := r.store.List("attest/")
	if err != nil {
		t.Fatal(err)
	}
	raw := encode(t, request(t, vm, nonce))
	d := sha256.Sum256(raw)
	for left := 1; left < 20; left++ {
		files := map[string][]byte{}
		r.store.mu.Lock()
		for n, b := range r.store.files {
			files[n] = b
		}
		r.store.mu.Unlock()
		r.store.CrashAfter(left)
		_, err := r.b.Submit(t.Context(), raw)
		r.restart()
		names, listErr := r.store.List("attest/")
		st, stateErr := readState(r.store, d)
		if errors.Is(err, ErrCrashed) && errors.Join(listErr, stateErr) == nil && st.Step == StepObserved && len(names) == len(before)+1 {
			i := slices.IndexFunc(names, func(n string) bool { return !slices.Contains(before, n) })
			return names[i]
		}
		r.store.mu.Lock()
		clear(r.store.files)
		for n, b := range files {
			r.store.files[n] = b
		}
		r.store.mu.Unlock()
		r.exec.vms = map[record.UUID]*vmState{}
		r.restart()
	}
	t.Fatal("no kill leaves a stored proof")
	return ""
}

// What proofStored says is what sign does: with an inventory that is gone the run completes the operation exactly if the
// proof counts as stored. Each variant is a proof with a good signature that says something else.
func TestProofStoredIsWhatSignAccepts(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*codec.AttestationBody){
		"own":              func(*codec.AttestationBody) {},
		"ordinal":          func(b *codec.AttestationBody) { b.Ordinal++ },
		"broker boot":      func(b *codec.AttestationBody) { b.BrokerBoot = uid(0xe1) },
		"host boot":        func(b *codec.AttestationBody) { b.HostBoot = uid(0xe2) },
		"guard revision":   func(b *codec.AttestationBody) { b.Guard.Revision++ },
		"guard bytes":      func(b *codec.AttestationBody) { b.Guard.SHA256[0] ^= 1 },
		"observed later":   func(b *codec.AttestationBody) { b.Observed.Nanoseconds++ },
		"stopped earlier":  func(b *codec.AttestationBody) { b.Stopped.Seconds-- },
		"requested before": func(b *codec.AttestationBody) { b.Requested.Seconds-- },
		"another request": func(b *codec.AttestationBody) {
			b.Request = encode(t, request(t, 0, 0x99))
		},
	} {
		r := newRig(t)
		r.exec.exitAfter = 0
		file := signedExit(t, r, 0, 1)
		raw, err := r.store.Get(file)
		if err != nil {
			t.Fatal(err)
		}
		a, err := codec.OpenAttestation(raw, brokerKey.Public().(ed25519.PublicKey))
		if err != nil {
			t.Fatal(err)
		}
		change(&a.Body)
		signed, err := codec.SignAttestation(a.Body, brokerKey)
		if err != nil {
			t.Logf("%s: cannot be signed: %v", name, err)
			continue
		}
		r.setFile(file, nil)
		r.setFile(attestPath(sha256.Sum256(signed)), signed)
		if (name == "own") != bytes.Equal(signed, raw) {
			t.Fatalf("%s: the variant is none", name)
		}
		r.agree(name, name == "own")
	}
}

// agree fails unless the one open exit counts as proven, and is completed without a look, exactly if want.
func (r *rig) agree(what string, want bool) {
	r.t.Helper()
	open := r.opened()
	if len(open) != 1 || !open[0].Exit || open[0].Proof != want {
		r.t.Errorf("%s: %+v, want a proof: %v", what, open, want)
	}
	r.exec.inventoryErr = errGone
	err := r.b.EndExpired(r.t.Context())
	if done := err == nil && len(r.opened()) == 0; done != want {
		r.t.Errorf("%s: completed %v (%v), want %v", what, done, err, want)
	}
}

// Finding O1: sign asks only whether a file with the name of the proof is there. If its bytes are damaged it completes the operation
// with them: the proof, which it could sign again at that moment, is lost for good, and no record is called
// damaged. broker-show says no to that proof, so broker-end refuses. When this fails the gap is closed: turn it round.
func TestKnownGapADamagedProofIsCompleted(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.exec.exitAfter = 0
	file := signedExit(t, r, 0, 1)
	good, err := r.store.Get(file)
	if err != nil {
		t.Fatal(err)
	}
	r.setFile(file, append(bytes.Clone(good[:len(good)-1]), good[len(good)-1]^1))
	if open := r.opened(); len(open) != 1 || !open[0].Exit || open[0].Proof {
		t.Errorf("it counts as stored: %+v", open)
	}
	if err := r.b.EndExpired(t.Context()); err != nil || len(r.opened()) != 0 {
		t.Errorf("%v: the gap is closed", err)
	}
	r.restart()
	if _, err := r.b.Submit(t.Context(), encode(t, request(t, 0, 1))); !errors.Is(err, ErrCorrupt) {
		t.Errorf("the proof: %v", err)
	}
	if err := CheckRecords(r.store, uid(0x10)); err != nil {
		t.Errorf("the records say so: %v", err)
	}
}

// Two guests: the stored proof of one does not speak for the exit of the other, and a file beside them that is no proof
// changes nothing.
func TestAProofSpeaksForOneExit(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.exec.exitAfter = 0
	first := signedExit(t, r, 0, 1)
	second := signedExit(t, r, 1, 2)
	junk := []byte("no proof")
	r.setFile(attestPath(sha256.Sum256(junk)), junk)
	for _, gone := range []string{"", second, first} {
		raw := []byte(nil)
		if gone != "" {
			raw = r.store.files[gone]
			r.setFile(gone, nil)
		}
		for _, o := range r.opened() {
			if missing := gone == first && o.Target.VM == uid(0x10) || gone == second && o.Target.VM == uid(0x11); o.Proof == missing {
				t.Errorf("without %q: %+v", gone, o)
			}
		}
		if gone != "" {
			r.setFile(gone, raw)
		}
	}
	r.exec.inventoryErr = errGone
	if err := r.b.EndExpired(t.Context()); err != nil || len(r.opened()) != 0 {
		t.Errorf("%v: %+v", err, r.opened())
	}
}

// What the refusal for another allowlist costs, and what it saves. An operation without a recorded exit ends UNKNOWN
// under any allowlist, and that end is final; a stored proof is completed under the old one only, and still can be.
func TestAnotherAllowlistEndsWhatTheOldOneCouldFinish(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.exec.exitAfter = 0
	signedExit(t, r, 0, 1)
	r.store.CrashAfter(4)
	if _, err := r.b.Submit(t.Context(), encode(t, request(t, 1, 2))); !errors.Is(err, ErrCrashed) {
		t.Fatal(err)
	}
	r.clock.Advance(TotalBudget)
	old := r.store.files[AllowlistPath]
	list, err := codec.DecodeAllowlist(old)
	if err != nil {
		t.Fatal(err)
	}
	list.HostKeySHA256[0] ^= 1
	other, err := codec.EncodeAllowlist(list)
	if err != nil {
		t.Fatal(err)
	}
	r.setFile(AllowlistPath, other)
	r.restart()
	for _, o := range r.opened() {
		if o.Other != "allowlist" {
			t.Errorf("not named: %+v", o)
		}
	}
	if err := r.b.EndExpired(t.Context()); !errors.Is(err, ErrTarget) || countEvents(r, EventUnknown) != 1 {
		t.Errorf("%v, %d ended UNKNOWN", err, countEvents(r, EventUnknown))
	}
	r.setFile(AllowlistPath, old)
	r.restart()
	r.exec.inventoryErr = errGone
	if err := r.b.EndExpired(t.Context()); err != nil || len(r.opened()) != 0 {
		t.Errorf("with the old one back: %v %+v", err, r.opened())
	}
}

// An operation that an earlier build accepted under another policy is named, and never as the allowlist.
func TestAnotherPolicyIsNamed(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	req := request(t, 0, 1)
	req.PolicySHA256[0] ^= 1
	raw := encode(t, req)
	if err := r.store.Put(requestPath(sha256.Sum256(raw)), raw); err != nil {
		t.Fatal(err)
	}
	if open := r.opened(); len(open) != 1 || open[0].Other != "policy" {
		t.Errorf("%+v", open)
	}
}
