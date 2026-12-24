package fencebroker

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// ask is a question of an attempt about a completed stop of launch l.
func (r *rig) ask(l codec.NodeLaunch, res Result) ([]byte, error) {
	return r.b.RecordedStop(codec.StopQuestion{Run: fixturePlan().Run, Attempt: uid(1), Nonce: hashOf(1), Target: codec.Target{VM: uid(0x10), Launch: l}, Proof: res.Ref})
}

// A new allowlist, or a run whose plan does not name the guest, gives no answer about
// an earlier stop.
func TestRecordedStopUnderAnotherConfiguration(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.exec.exitAfter = 0
	res := mustComplete(t, r, encode(t, request(t, 0, 1)))
	if _, err := r.ask(oldLaunch(0), res); err != nil {
		t.Fatal(err)
	}
	cfg := r.config()
	cfg.Plans[0].Targets = cfg.Plans[0].Targets[1:]
	b, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	right := r.b
	r.b = b
	if answer, err := r.ask(oldLaunch(0), res); !errors.Is(err, ErrTarget) || answer != nil {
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
	r.restart()
	if answer, err := r.ask(oldLaunch(0), res); !errors.Is(err, ErrTarget) || answer != nil {
		t.Errorf("another allowlist: %x %v", answer, err)
	}
}

// A launch that shares an identity with a revoked one cannot start either, but the
// tombstone does not name it: no answer about it, although its stop completed.
func TestRecordedStopNeedsItsOwnRevocation(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.exec.exitAfter = 0
	mustComplete(t, r, encode(t, request(t, 0, 1)))
	half := oldLaunch(0)
	half.Launch = uid(0xee)
	r.exec.vms = map[record.UUID]*vmState{}
	res := mustComplete(t, r, requestFor(t, half, 2))
	if answer, err := r.ask(half, res); !errors.Is(err, ErrNotFound) || answer != nil {
		t.Errorf("%x %v", answer, err)
	}
}
