package csihost

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
)

// newUnprovisioned is a host whose volume never had a claim.
func newUnprovisioned(t *testing.T) *host {
	t.Helper()
	h := newHost(t)
	h.memory = csirecord.NewMemoryClaims(testCluster)
	h.claims.ClaimStore = h.memory
	h.mustSettle()
	return h
}

// TestProvision: the first call makes the free claim, a repeat changes nothing, and
// then the volume can be staged.
func TestProvision(t *testing.T) {
	h := newUnprovisioned(t)
	_, err := h.Stage(t.Context(), h.request(boot1))
	wantErr(t, "Stage without a claim", err, csirecord.ErrNoClaim)
	c, created, err := h.Provision(t.Context())
	if err != nil || !created || c.Worker != "" || c.Highest != 0 || c.Volume != volA {
		t.Fatal(c, created, err)
	}
	if c, created, err = h.Provision(t.Context()); err != nil || created || c.Volume != volA {
		t.Fatal("repeat:", c, created, err)
	}
	h.want("provisioned", "", csihostapi.AnswerRefusing)
	h.mustStage(boot1)
	h.want("staged", "", csihostapi.AnswerServing)
}

// TestProvisionKeepsAnExistingClaim, whoever holds it: the exact record and its
// revision stay.
func TestProvisionKeepsAnExistingClaim(t *testing.T) {
	for name, hold := range map[string]func(*host){
		"own stage": func(h *host) { h.mustStage(boot1) },
		"other worker": func(h *host) {
			newOtherWorker(t, h.memory, h).stage()
		},
		"unproven stage": func(h *host) {
			h.mustStage(boot1)
			h.launches.reboot()
			h.mustSettle()
		},
		"used and free": func(h *host) {
			if err := h.unstage(boot1, h.mustStage(boot1)); err != nil {
				t.Fatal(err)
			}
		},
	} {
		h := newHost(t)
		h.mustSettle()
		hold(h)
		before, err := csirecord.ReadClaim(t.Context(), h.memory, volA)
		if err != nil {
			t.Fatal(err)
		}
		c, created, err := h.Provision(t.Context())
		if err != nil || created || !reflect.DeepEqual(c, before.Claim) {
			t.Fatal(name, c, created, err)
		}
		if after, err := csirecord.ReadClaim(t.Context(), h.memory, volA); err != nil || !reflect.DeepEqual(after, before) {
			t.Fatalf("%s: %+v, before %+v, %v", name, after, before, err)
		}
	}
}

// TestProvisionRefusesALostClaim: this host's records show that the volume had a
// claim. A new one would let another worker stage under a live mount.
func TestProvisionRefusesALostClaim(t *testing.T) {
	for _, staged := range []bool{true, false} {
		h := newHost(t)
		h.mustSettle()
		s := h.mustStage(boot1)
		if !staged {
			if err := h.unstage(boot1, s); err != nil {
				t.Fatal(err)
			}
		}
		h.memory = csirecord.NewMemoryClaims(testCluster)
		h.claims.ClaimStore = h.memory
		for _, restart := range []bool{false, true} {
			if restart {
				h.start()
			}
			_, created, err := h.Provision(t.Context())
			wantErr(t, "lost claim", err, ErrClaimLost)
			if _, err := csirecord.ReadClaim(t.Context(), h.memory, volA); created || !errors.Is(err, csirecord.ErrNoClaim) {
				t.Fatal("provisioned a lost claim again", err)
			}
		}
	}
}

// TestProvisionFailures: nothing is written while the store cannot be read or the
// records failed; a lost reply is told apart and a repeat clears it up.
func TestProvisionFailures(t *testing.T) {
	h := newUnprovisioned(t)
	h.memory.SetAvailable(false)
	_, _, err := h.Provision(t.Context())
	wantErr(t, "store down", err, coord.ErrUnavailable)
	if errors.Is(err, ErrUncertain) {
		t.Fatal("a failed read is reported as uncertain")
	}
	h.memory.SetAvailable(true)
	h.memory.LoseNextReply()
	_, created, err := h.Provision(t.Context())
	wantErr(t, "lost reply", err, ErrUncertain)
	if created {
		t.Fatal("a lost reply is reported as created")
	}
	if c, created, err := h.Provision(t.Context()); err != nil || created || c.Worker != "" {
		t.Fatal("after the lost reply:", c, created, err)
	}

	h = newUnprovisioned(t)
	h.failed = true
	_, _, err = h.Provision(t.Context())
	wantErr(t, "failed records", err, csirecord.ErrFailed)
	h.failed = false
	h.turn <- struct{}{}
	_, _, err = h.Provision(t.Context())
	wantErr(t, "during a step", err, csirecord.ErrBusy)
	<-h.turn
	if _, err := csirecord.ReadClaim(t.Context(), h.memory, volA); !errors.Is(err, csirecord.ErrNoClaim) {
		t.Fatal("written by a refused call", err)
	}
}

// TestProvisionReadWithoutAnswer: a store that does not even answer the read left nothing
// uncertain, and the error says so.
func TestProvisionReadWithoutAnswer(t *testing.T) {
	h := newUnprovisioned(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, created, err := h.Provision(ctx)
	if created || errors.Is(err, ErrUncertain) || !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "nothing was written") {
		t.Fatal(created, err)
	}
}

// TestProvisionPanics: a panic before the write leaves nothing in doubt, one after it
// does.
func TestProvisionPanics(t *testing.T) {
	for _, after := range []bool{false, true} {
		h := newUnprovisioned(t)
		reads := 0
		h.memory.AfterRead(func() {
			if reads++; after && reads == 1 {
				// The key appears before the write, so the claim is read once more.
				if err := csirecord.ProvisionClaim(t.Context(), h.memory, volA); err != nil {
					t.Error(err)
				}
				return
			}
			panic("inside a read")
		})
		_, _, err := h.Provision(t.Context())
		wantErr(t, "panic", err, errBroken)
		if errors.Is(err, ErrUncertain) != after {
			t.Errorf("after the write %v: %v", after, err)
		}
	}
}

// TestProvisionRace: another host provisions between the look and the write. Its
// claim stays, held or not.
func TestProvisionRace(t *testing.T) {
	h := newUnprovisioned(t)
	h.memory.AfterRead(func() {
		h.memory.AfterRead(nil)
		if err := csirecord.ProvisionClaim(t.Context(), h.memory, volA); err != nil {
			t.Error(err)
		}
		newOtherWorker(t, h.memory, h).stage()
	})
	c, created, err := h.Provision(t.Context())
	if err != nil || created || c.Worker != "r1" {
		t.Fatal(c, created, err)
	}
	if now := h.claim(); now.Worker != "r1" || now.Stage == 0 {
		t.Fatalf("claim %+v", now)
	}
}
