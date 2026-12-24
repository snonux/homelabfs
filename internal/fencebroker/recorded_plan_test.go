package fencebroker

import (
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// ask is a question of an attempt about a completed stop of launch l.
func (r *rig) ask(l codec.NodeLaunch) ([]byte, error) {
	return r.b.RecordedStop(r.t.Context(), codec.StopQuestion{Run: fixturePlan().Run, Attempt: uid(1), Promise: hashOf(2), Nonce: hashOf(1), Target: codec.Target{VM: uid(0x10), Launch: l}, Views: []record.UUID{uid(0x75), uid(0x76)}})
}

// withCopy restarts the broker over its store and a fresh copy of the tombstones.
func (r *rig) withCopy() Store {
	r.t.Helper()
	other := NewMemStore()
	names, err := r.store.List("")
	if err != nil {
		r.t.Fatal(err)
	}
	for _, name := range names {
		if name != AllowlistPath && !strings.HasPrefix(name, guardPrefix) {
			continue
		}
		raw, err := r.store.Get(name)
		if err == nil {
			err = other.Put(name, raw)
		}
		if err != nil {
			r.t.Fatal(err)
		}
	}
	cfg := r.config()
	if cfg.Store, err = WithCopy(r.store, other); err != nil {
		r.t.Fatal(err)
	}
	if r.b, err = New(cfg); err != nil {
		r.t.Fatal(err)
	}
	return cfg.Store
}

// A new allowlist, or a run whose plan does not name the guest, gives no answer about
// an earlier stop.
func TestRecordedStopUnderAnotherConfiguration(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.exec.exitAfter = 0
	mustComplete(t, r, encode(t, request(t, 0, 1)))
	if answer, err := r.ask(oldLaunch(0)); !errors.Is(err, ErrConfig) || answer != nil {
		t.Errorf("without an external copy: %x %v", answer, err)
	}
	copied := r.withCopy()
	if _, err := r.ask(oldLaunch(0)); err != nil {
		t.Fatal(err)
	}
	cfg := r.config()
	cfg.Store = copied
	cfg.Plans[0].Targets = cfg.Plans[0].Targets[1:]
	b, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	right := r.b
	r.b = b
	if answer, err := r.ask(oldLaunch(0)); !errors.Is(err, ErrTarget) || answer != nil {
		t.Errorf("guest not in the plan: %x %v", answer, err)
	}
	r.b = right
	allow := fixtureAllowlist()
	allow.HostKeySHA256[0]++
	raw, err := codec.EncodeAllowlist(allow)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.store.Put(AllowlistPath, raw); err != nil {
		t.Fatal(err)
	}
	r.withCopy()
	if answer, err := r.ask(oldLaunch(0)); !errors.Is(err, ErrTarget) || answer != nil {
		t.Errorf("another allowlist: %x %v", answer, err)
	}
}

// A launch that shares an identity with a revoked one cannot start either, so that revocation is
// enough (L2): no answer before a stop of exactly this launch is COMPLETED, and then one, but
// not with an inventory that shows the views in the other launch.
func TestARecordedStopTakesASharedRevocation(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.exec.exitAfter = 0
	mustComplete(t, r, encode(t, request(t, 0, 1)))
	half := oldLaunch(0)
	half.Launch = uid(0xee)
	r.exec.vms = map[record.UUID]*vmState{}
	right := r.b
	r.withCopy()
	if answer, err := r.ask(half); !errors.Is(err, ErrNotFound) || answer != nil {
		t.Errorf("never stopped: %x %v", answer, err)
	}
	r.b = right
	mustComplete(t, r, requestFor(t, half, 2))
	r.withCopy()
	if answer, err := r.ask(half); !errors.Is(err, ErrCollateral) || answer != nil {
		t.Errorf("the views in the other launch: %x %v", answer, err)
	}
	r.exec.present = presentAt(fixtureAllowlist(), half, uid(0x75), uid(0x76))
	if answer, err := r.ask(half); err != nil || answer == nil {
		t.Errorf("%x %v", answer, err)
	}
}
