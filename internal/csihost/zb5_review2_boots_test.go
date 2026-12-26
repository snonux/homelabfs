package csihost

import (
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/csirecord"
)

// Round 2 of zb5: launchOf and put share one Boots across view backends.
// Concurrent readers must not race the map or lose a durable boot.
func TestReview2SharedBootsLaunchOfDuringPut(t *testing.T) {
	h := newHost(t)
	boots := h.c.Boots
	backend := &Backend{c: Config{Boots: boots, Launches: h.launches}}
	for i := 0; i < 200; i++ {
		var pending sync.WaitGroup
		pending.Add(3)
		go func() {
			defer pending.Done()
			if err := boots.put(t.Context(), boot1, "vm1", csirecord.ID{}); err != nil {
				t.Error(err)
			}
		}()
		go func() {
			defer pending.Done()
			if err := boots.put(t.Context(), boot2, "vm1", csirecord.ID{}); err != nil {
				t.Error(err)
			}
		}()
		go func() {
			defer pending.Done()
			for n := 0; n < 32; n++ {
				_, _ = backend.launchOf(boot1)
				_, _ = backend.launchOf(boot2)
			}
		}()
		pending.Wait()
		if launch, ok := backend.launchOf(boot1); !ok || launch != "vm1" {
			t.Fatalf("round %d: boot1 %q %v", i, launch, ok)
		}
		if launch, ok := backend.launchOf(boot2); !ok || launch != "vm1" {
			t.Fatalf("round %d: boot2 %q %v", i, launch, ok)
		}
	}
	reopened, err := OpenBoots(t.Context(), boots.fs)
	if err != nil {
		t.Fatal(err)
	}
	reader := &Backend{c: Config{Boots: reopened, Launches: h.launches}}
	for _, boot := range []csirecord.ID{boot1, boot2} {
		if launch, ok := reader.launchOf(boot); !ok || launch != "vm1" {
			t.Fatalf("reopened boots lost %s: %q %v", boot, launch, ok)
		}
	}
}
