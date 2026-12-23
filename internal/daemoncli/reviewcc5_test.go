package daemoncli

import (
	"context"
	"net/netip"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/csihost"
	"git.buetow.org/homelabfs/internal/csirecord"
)

// heldProof is a proof that waits for the test.
type heldProof struct {
	*vmLaunches
	entered, leave chan struct{}
}

func (h *heldProof) Client(context.Context, string) error {
	h.entered <- struct{}{}
	<-h.leave
	return nil
}

// TestReview2StopDuringTheProof: the daemon is stopped while a guest is proved. It must
// wait for that Stage, so that nothing is granted or recorded after its end, and the next
// lifetime must find a state that it can go on with.
func TestReview2StopDuringTheProof(t *testing.T) {
	allowGuestVM(t)
	r := newCSIRig(t)
	vm := &heldProof{&vmLaunches{now: "run 1"}, make(chan struct{}, 9), make(chan struct{})}
	old := openLaunches
	t.Cleanup(func() { openLaunches = old })
	openLaunches = func(string, netip.Addr) (csihost.Launches, error) { return vm, nil }
	r.file.GuestVM = "rocky"
	r.save()
	r.init()
	_, stop := startNFSServe(t, r.config)
	boot := csirecord.ID(uuidN(43))
	asked := make(chan struct{})
	go func() { defer close(asked); _ = r.stageBoot(boot) }()
	<-vm.entered
	stopped := make(chan error, 1)
	go func() { stopped <- stop() }()
	select {
	case err := <-stopped:
		t.Fatal("the daemon ended beside a running Stage:", err)
	case <-time.After(500 * time.Millisecond):
	}
	close(vm.leave)
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	_, stop = startNFSServe(t, r.config)
	<-asked
	if e := r.stageBoot(boot); e != nil {
		t.Fatal(e)
	}
	r.wantNFS("staged again", 0)
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}
