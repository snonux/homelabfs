//go:build linux || freebsd

package runtimeprep

import (
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/controlledruntime"
)

// TestGuestFloorDerivation pins the per-mount units to the kernel derivation
// (hfs_controlled_internal.h) and the two-mount lab minimum. et4 (kt4) adds
// the per-mount cleanup overflow pool and five prepaid cleanup units to the
// ordinary floor, which then sets the provisioning minimum.
func TestGuestFloorDerivation(t *testing.T) {
	if guestFloorControl != 95 || guestFloorOrdinary != 128 ||
		guestFloorControlReceived != 15 || guestFloorOrdinaryReceived != 25 {
		t.Fatalf("per-mount floor drifted: control %d ordinary %d received %d/%d",
			guestFloorControl, guestFloorOrdinary, guestFloorControlReceived, guestFloorOrdinaryReceived)
	}
	if reservations, received := guestSlotFloor(sessionCount); reservations != 512 || received != 100 {
		t.Fatalf("two-mount slot floor %d/%d, want 512/100", reservations, received)
	}
	if control, ordinary := guestByteFloor(sessionCount); control != 280<<20 || ordinary != 342<<20 {
		t.Fatalf("two-mount byte floor %d/%d, want 280/342 MiB", control, ordinary)
	}
	if guestClaimWindow != 48 {
		t.Fatalf("guest claim window %d, want the kernel's HFS_CLAIM_WINDOW 48", guestClaimWindow)
	}
}

// TestClaimWindowBoundary is et4's window oracle (T10): every domain's host
// claim window must hold the guest's 48 unretired claims plus the bridge
// snapshot owner the host keeps after a RETIRE, so 48 is refused, 49
// accepted, and zq3's 52 accepted. Each of the three host limits binds on
// its own.
func TestClaimWindowBoundary(t *testing.T) {
	zq3 := exampleSpec(t).Providers
	if got := hostClaimWindow(zq3); got != 52 {
		t.Fatalf("zq3 host window %d, want 52", got)
	}
	if err := checkClaimWindow(zq3); err != nil {
		t.Fatalf("zq3 Providers refused: %v", err)
	}
	for name, set := range map[string]func(*controlledruntime.ProviderLimits, uint64){
		"claims":   func(l *controlledruntime.ProviderLimits, n uint64) { l.Claims = int(n) },
		"retained": func(l *controlledruntime.ProviderLimits, n uint64) { l.RetainedBytes = n * l.ClaimCreditBytes },
		"source":   func(l *controlledruntime.ProviderLimits, n uint64) { l.SourceBytes = n * l.SourceCreditBytes },
	} {
		limits := zq3
		set(&limits, 49)
		if err := checkClaimWindow(limits); err != nil {
			t.Fatalf("%s window 49 refused: %v", name, err)
		}
		set(&limits, 48)
		if err := checkClaimWindow(limits); err == nil || !strings.Contains(err.Error(), "host claim window 48 below 49") {
			t.Fatalf("%s window 48: %v", name, err)
		}
	}
	// One credit byte short of the 49th claim is still a window of 48.
	limits := zq3
	limits.RetainedBytes = 49*limits.ClaimCreditBytes - 1
	if err := checkClaimWindow(limits); err == nil {
		t.Fatal("retained credit one byte short of 49 claims accepted")
	}
}

// TestGuestFloorBoundary accepts exactly the floor and refuses one below each
// bound, including zq3-r3's provisioned reservations 32.
func TestGuestFloorBoundary(t *testing.T) {
	floor := exampleSpec(t).Budget.Guest
	floor.Reservations, floor.Received = guestSlotFloor(sessionCount)
	floor.ControlBytes, floor.OrdinaryBytes = guestByteFloor(sessionCount)
	if err := checkGuestFloor(floor, sessionCount); err != nil {
		t.Fatalf("exact floor refused: %v", err)
	}
	below := floor
	below.Reservations = 32
	if err := checkGuestFloor(below, sessionCount); err == nil || !strings.Contains(err.Error(), "slot floor 512/100") {
		t.Fatalf("zq3-r3 reservations 32: %v", err)
	}
	for name, mutate := range map[string]func(*controlledruntime.GuestArtifactBudget){
		"reservations": func(b *controlledruntime.GuestArtifactBudget) { b.Reservations-- },
		"received":     func(b *controlledruntime.GuestArtifactBudget) { b.Received-- },
		"control":      func(b *controlledruntime.GuestArtifactBudget) { b.ControlBytes-- },
		"ordinary":     func(b *controlledruntime.GuestArtifactBudget) { b.OrdinaryBytes-- },
	} {
		below = floor
		mutate(&below)
		if err := checkGuestFloor(below, sessionCount); err == nil {
			t.Fatalf("%s one below the floor accepted", name)
		}
	}
	if err := checkGuestFloor(exampleSpec(t).Budget.Guest, sessionCount); err != nil {
		t.Fatalf("example spec below the floor: %v", err)
	}
}
