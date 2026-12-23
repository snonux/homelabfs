package vmproc

import (
	"net/netip"
	"os"
	"testing"
	"time"
)

// TestRealClient follows the whole chain on the host that it runs on. It only reads. It
// needs the VM's name and the client's address, and a frame of the guest in the last ten
// seconds, so ping it first:
//
//	HOMELABFS_GUEST_VM=rocky HOMELABFS_GUEST_CLIENT=192.0.2.123
//
// With HOMELABFS_GUEST_WRONG=1 the VM or address is a wrong one, and a proof is the error.
func TestRealClient(t *testing.T) {
	vm, address := os.Getenv("HOMELABFS_GUEST_VM"), os.Getenv("HOMELABFS_GUEST_CLIENT")
	if vm == "" || address == "" {
		t.Skip("HOMELABFS_GUEST_VM and HOMELABFS_GUEST_CLIENT name no guest")
	}
	client, err := netip.ParseAddr(address)
	if err != nil {
		t.Fatal(err)
	}
	o, err := New(vm, client)
	if err != nil {
		t.Fatal(err)
	}
	launch, err := o.Current(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Log("launch:", launch)
	begun := time.Now()
	err = o.Client(t.Context(), launch)
	t.Log("the chain took", time.Since(begun), "and says:", err)
	if wrong := os.Getenv("HOMELABFS_GUEST_WRONG") != ""; wrong != (err != nil) {
		t.Error("a wrong guest:", wrong)
	}
}
