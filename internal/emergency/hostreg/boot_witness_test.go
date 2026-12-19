package hostreg_test

import (
	"context"
	"errors"
	"os"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/emergency/hostreg"
	"git.buetow.org/homelabfs/internal/emergency/hostreg/hostregtest"
	"git.buetow.org/homelabfs/internal/emergency/registry"
	"git.buetow.org/homelabfs/internal/fsapi"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

type fixedGuard registry.Guard

func (g fixedGuard) Guard(context.Context, em.NodeLaunch) (registry.Guard, error) {
	return registry.Guard(g), nil
}

// A boot whose new witness cannot be made durable is a refusal: Boot
// returns ErrBootRefused and no decision, and the witness on disk is the
// old one.
func TestBootRefusesWhenWitnessNotPersisted(t *testing.T) {
	f := hostregtest.New(t)
	f.Enroll()
	uid := uint32(os.Geteuid())
	self := cluster.Identity{Cluster: fsapi.UUID(hostregtest.ID(1)), Node: fsapi.UUID(f.Designated()), Incarnation: fsapi.UUID(hostregtest.ID(0x71))}
	launch := hostregtest.UUIDString(hostregtest.ID(0x72))
	guard := fixedGuard{Revision: 1, SHA256: hostregtest.Hash(0x9a)}
	boot := func() (*hostreg.Boot, error) {
		in, err := hostreg.Open(t.Context(), f.Binding, f.Policy)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = in.Close() }()
		return in.Boot(t.Context(), self, launch, guard, uid)
	}
	stopped := errors.New("witness store failed")
	fail := func(at string) func() {
		return hostreg.SetWitnessHook(func(step string) error {
			if step == at {
				return stopped
			}
			return nil
		})
	}
	if b, err := boot(); err != nil || b == nil {
		t.Fatalf("boot with a working witness store: %v", err)
	}
	old, err := hostreg.ReadWitness(f.Binding.Witness, uid)
	if err != nil {
		t.Fatal(err)
	}
	guard.Revision = 2 // the guard moved, so the next boot needs a new witness
	for _, at := range []string{"create", "sync", "rename"} {
		restore := fail(at)
		b, err := boot()
		restore()
		if b != nil || !errors.Is(err, hostreg.ErrBootRefused) || !errors.Is(err, stopped) {
			t.Fatalf("witness stopped at %s: decision %v, error %v; want ErrBootRefused", at, b != nil, err)
		}
		if got, err := hostreg.ReadWitness(f.Binding.Witness, uid); err != nil || got != old {
			t.Fatalf("witness stopped at %s: witness %+v %v, want the old one", at, got, err)
		}
	}
	if b, err := boot(); err != nil || b == nil {
		t.Fatalf("boot after the store works again: %v", err)
	}
	if got, err := hostreg.ReadWitness(f.Binding.Witness, uid); err != nil || got == old {
		t.Fatalf("the completed boot did not move the witness: %v", err)
	}
}
