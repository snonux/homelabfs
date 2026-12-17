package viewcontrol

import (
	"testing"

	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/guestbridge"
)

// Per-op State hashing (task g45, docs/lab/G45-per-op-cost.md).
//
// A retained cut's State is hashed when it is captured (keyOf) or loaded
// (loadCuts, validateLedger); its key holds that hash. Finding a retained
// cut by target, pruning and remembering must not hash its megabytes again.

// retainedHashRig is a two-domain rig with retained cuts (mutations of
// domain 0) and one READ lease of domain 0, whose target pins a cut.
func retainedHashRig(t *testing.T) (*rig, *guestbridge.ViewLease) {
	t.Helper()
	r := newRig(t)
	m := newMutator(r, 0)
	m.run(3)
	_, read := r.acquire(0, page(m.description, 0), "READ")
	if read.Status != "GRANTED" || read.Lease == nil {
		t.Fatalf("READ lease: %+v", read)
	}
	if len(r.controller.state.Sources) == 0 {
		t.Fatal("no retained cut")
	}
	return r, read.Lease
}

// hashesDuring returns how many State hashes f's request paths computed.
func hashesDuring(c *Controller, f func()) uint64 {
	before := c.stateHashes.Load()
	f()
	return c.stateHashes.Load() - before
}

// TestRetainedCutLookupsHashNoState: CheckTarget, retainedTarget,
// retainedSource and the prune scan find retained cuts by target without
// hashing any retained State again.
func TestRetainedCutLookupsHashNoState(t *testing.T) {
	r, lease := retainedHashRig(t)
	c := r.controller
	scope := c.config.Authorization.Enrollment.Domains[0].Scope
	if n := hashesDuring(c, func() { must(t, c.CheckTarget(t.Context(), scope, lease.Target)) }); n != 0 {
		t.Fatalf("CheckTarget hashed %d States", n)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if n := hashesDuring(c, func() {
		if !c.retainedTarget(scope, lease.Target) {
			t.Fatal("lease target not retained")
		}
	}); n != 0 {
		t.Fatalf("retainedTarget hashed %d States", n)
	}
	if n := hashesDuring(c, func() {
		if _, _, ok := c.retainedSource(scope, lease.Target); !ok {
			t.Fatal("lease source not found")
		}
	}); n != 0 {
		t.Fatalf("retainedSource hashed %d States", n)
	}
	if n := hashesDuring(c, func() { c.dropUnpinnedSources("") }); n != 0 {
		t.Fatalf("dropUnpinnedSources hashed %d States", n)
	}
	if len(c.state.Sources) == 0 {
		t.Fatal("the lease's cut was dropped")
	}
}

// TestRememberHashesCaptureOnce: a lease-free mutation hashes its captured
// State once, and remembering a fresh capture hashes it once (its key).
func TestRememberHashesCaptureOnce(t *testing.T) {
	r := newRig(t)
	m := newMutator(r, 0)
	m.run(3)
	c := r.controller
	if n := hashesDuring(c, func() { m.run(1) }); n != 1 {
		t.Errorf("one mutation hashed %d States, want 1", n)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	source, err := c.capture(t.Context())
	must(t, err)
	key := sourceKey(source)
	delete(c.state.Sources, key) // after the mutation the current cut is new
	if n := hashesDuring(c, func() { must(t, c.remember(source)) }); n != 1 {
		t.Fatalf("remember hashed %d States, want 1", n)
	}
	if _, ok := c.state.Sources[key]; !ok {
		t.Fatal("remember did not retain the cut under its key")
	}
}

// requireHeldHashesBound checks every retained cut of c: its key is
// sourceKey of its real bytes, and heldTarget equals target computed from
// those bytes for every domain.
func requireHeldHashesBound(t *testing.T, c *Controller) {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.state.Sources) == 0 {
		t.Fatal("no retained cut")
	}
	for key, source := range c.state.Sources {
		if key != sourceKey(source) {
			t.Fatalf("retained key %s is not the key of its bytes", key)
		}
		held, ok := heldStateHash(key, source)
		if !ok || held != hash(source.State) {
			t.Fatalf("held state hash %q (%v), real %s", held, ok, hash(source.State))
		}
		for _, d := range c.config.Authorization.Enrollment.Domains {
			if !equal(c.heldTarget(d.Scope, key, source), c.target(d.Scope, source)) {
				t.Fatalf("held target of %s differs from the real one", key)
			}
		}
	}
}

// TestHeldStateHashesBindTheirBytes runs mutations, a two-domain recall
// and leases, then reopens the ledger: before and after the reopen, every
// retained cut's key-derived hash is the hash of its real bytes.
func TestHeldStateHashesBindTheirBytes(t *testing.T) {
	r := newRig(t)
	m0 := newMutator(r, 0)
	m0.run(5)
	m0.cleanTwoDomainRecall(openClose(r))
	if _, read := r.acquire(0, page(m0.description, 0), "READ"); read.Status != "GRANTED" {
		t.Fatalf("READ lease: %+v", read)
	}
	requireHeldHashesBound(t, r.controller)
	r.reopen()
	requireHeldHashesBound(t, r.controller)
}

// TestHeldStateHashRefusesForeignKeys: a key that is not
// digest(Through) plus one SHA-256 hex of this cut yields no held hash,
// and heldTarget then hashes the real bytes.
func TestHeldStateHashRefusesForeignKeys(t *testing.T) {
	r, _ := retainedHashRig(t)
	c := r.controller
	c.mu.Lock()
	defer c.mu.Unlock()
	var key string
	var source fsservice.ControlledViewSource
	for key, source = range c.state.Sources {
		break
	}
	other := source
	other.Through.Position.Sequence++
	scope := c.config.Authorization.Enrollment.Domains[0].Scope
	for name, bad := range map[string]string{
		"another cut's Through": sourceKey(other),
		"truncated":             key[:len(key)-1],
		"extended":              key + "0",
		"state hash alone":      hash(source.State),
		"Through digest alone":  digest(source.Through),
		"empty":                 "",
	} {
		if got, ok := heldStateHash(bad, source); ok {
			t.Fatalf("%s: held hash %q", name, got)
		}
		var target guestbridge.ViewTarget
		if n := hashesDuring(c, func() { target = c.heldTarget(scope, bad, source) }); n != 1 {
			t.Fatalf("%s: heldTarget hashed %d States, want 1 (the real bytes)", name, n)
		}
		if !equal(target, c.target(scope, source)) {
			t.Fatalf("%s: fallback target differs", name)
		}
	}
}
