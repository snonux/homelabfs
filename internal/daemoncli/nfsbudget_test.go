package daemoncli

import (
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/nfsbudget"
)

// The 4 MiB controlled profile stays byte-identical (task e55): every limit
// serviceConfig sets is pinned here as it was before e55, and building an NFS
// budget config from the same identity does not change it.
func TestControlledProfileUnchangedByNFSBudget(t *testing.T) {
	c, path := fixtureConfig(t)
	v, err := initVolume(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	before, err := serviceConfig(v)
	if err != nil {
		t.Fatal(err)
	}
	got := fmt.Sprintf("%+v|%+v|%+v|%+v|%v|%v|%+v", before.Limits, before.Segment.MaximumBytes, before.Segment.Recovery.Limits, before.Apply.MaxBytes, before.Apply.MaxFrames, before.Apply.MaxProgressBytes, before.Storage.Limits)
	const want = "{Queue:0 IOBytes:65536 Handles:0 Lookups:0 Reservations:0 Locks:0 LogicalBytes:4194304}|1048576|{Segments:0 Bytes:0}|0|0|0|{Objects:0 Entries:0 Operations:0 Pins:0 FileBytes:0}"
	if got != want {
		t.Fatalf("controlled profile changed:\n got %s\nwant %s", got, want)
	}
	nfs, err := nfsServiceConfig(v, nfsbudget.Default())
	if err != nil {
		t.Fatal(err)
	}
	if err := nfsbudget.Check(nfs); err != nil {
		t.Fatal(err)
	}
	if nfs.Limits.LogicalBytes != 64<<20 || nfs.Apply.MaxBytes != 256<<20 || nfs.Stream != before.Stream || nfs.Storage.Root != before.Storage.Root {
		t.Fatalf("NFS budget config %+v", nfs.Limits)
	}
	after, err := serviceConfig(v)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprintf("%+v|%+v|%+v|%+v", after.Limits, after.Segment, after.Apply, after.Storage.Limits) != fmt.Sprintf("%+v|%+v|%+v|%+v", before.Limits, before.Segment, before.Apply, before.Storage.Limits) {
		t.Fatal("NFS budget changed the controlled profile")
	}
	// The controlled opener still takes only the full 4 MiB canary.
	big := fsservice.Limits{Queue: 8, IOBytes: 65536, Handles: 64, Lookups: 128, Reservations: 128, Locks: 64, LogicalBytes: 64 << 20}
	if owner, err := OpenControlled(t.Context(), path, big); err == nil {
		_ = owner.Close()
		t.Fatal("controlled profile accepted the NFS budget")
	}
}

func TestNFSServiceConfigRefusesAboveTheBound(t *testing.T) {
	c, _ := fixtureConfig(t)
	v, err := initVolume(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []int64{0, 2 << 20, 256 << 20, 1 << 30} {
		if _, err := nfsServiceConfig(v, nfsbudget.Budget{LogicalBytes: n}); !errors.Is(err, nfsbudget.ErrBudget) {
			t.Errorf("budget %d accepted: %v", n, err)
		}
	}
}
