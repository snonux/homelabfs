package launchguard

// Review of host-boot-succession (docs/reviews/REVIEW-ad5-hostboot.md). A test with Shows in its name passes while its finding is there.

import (
	"context"
	"crypto/sha256"
	"os"
	"runtime"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/fencebroker/filestore"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// looked is an inventory that looked at each guest in the launch that its own file of the guest launch names.
type looked struct {
	brokerHost
	launch codec.NodeLaunch
	views  []record.UUID
}

func (l looked) Present(_ context.Context, a codec.Allowlist, _ codec.EnrolledTarget, _ record.UUID) (out []codec.GuestViews, _ string, _ error) {
	for i, t := range a.Targets {
		g := codec.GuestViews{Target: codec.Target{VM: t.VM, Launch: codec.NodeLaunch{Node: t.Node, Incarnation: uid(0xd0 + byte(i)), Launch: uid(0xd8 + byte(i))}}}
		if t.VM == uid(0x10) {
			g.Target.Launch, g.Views = l.launch, l.views
		}
		out = append(out, g)
	}
	return out, "inventory", nil
}

// overAt asks a broker of boot n whether launch l is over, and lets the node check the answer.
func (w *world) overAt(n byte, l codec.NodeLaunch) (codec.RecordedStop, error) {
	w.t.Helper()
	s, err := filestore.OpenCopiedUnprivileged(w.store, w.copy)
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { must(w.t, s.Close()) }()
	views := []record.UUID{uid(0x75)}
	k := boot(n)
	b, err := fencebroker.New(fencebroker.Config{Profile: fencebroker.ProfileNative, Store: s, Executor: brokerHost{}, Collateral: looked{launch: l, views: views},
		Authorizer: brokerHost{}, Clock: &brokerClock{now: time.Unix(1_800_000_000, 0)}, Key: brokerKey, HostBoot: k.Boot, Boot: uid(0x83), Plans: []fencebroker.Plan{plan},
		Kernel: func() (fencebroker.Kernel, error) { return k, nil }})
	if err != nil {
		w.t.Fatal(err)
	}
	q := codec.StopQuestion{Run: plan.Run, Attempt: uid(1), Promise: hashOf(2), Nonce: hashOf(3), Target: codec.Target{VM: uid(0x10), Launch: l}, Views: views, HostBoot: true}
	answer, err := b.RecordedStop(w.t.Context(), q)
	if err != nil {
		return codec.RecordedStop{}, err
	}
	return codec.VerifyRecordedStop(codec.StopPins{Question: q, AllowlistSHA256: sha256.Sum256(w.allow), Allowlist: w.allow}, answer)
}

// Finding 1. The power fails between the permit and the moment in which the guard takes it away. The permit is synced, in the store, so it is
// there in the next boot, and a plain "vm start" brings the guest up in it: no guard runs and no start is recorded. The broker signs that
// the launch is over, although the store that it holds has the permit. arm, stop and observe refuse beside one.
func TestReviewHostBootShowsAPermitThatOutlivesThePowerCut(t *testing.T) {
	w := newWorld(t)
	id := identity(1)
	w.host.onStart = runtime.Goexit // the host is gone; the kernel lets go of the locks
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = w.launch("hfs-test0", id)
	}()
	<-done
	w.kernel = boot(3)
	if _, err := os.Lstat(w.guard().permitPath("hfs-test0")); err != nil {
		t.Fatal("no permit was left:", err)
	}
	// Here somebody types "vm start hfs-test0": bhyve finds its permit.
	s, err := w.overAt(3, codec.NodeLaunch{Node: uid(0x20), Incarnation: id.Incarnation, Launch: id.Launch})
	if err != nil || s.Succession.Ran != boot(2).Boot || s.Succession.Now != boot(3).Boot {
		t.Fatalf("finding 1 is cured, turn this round: %+v, %v", s.Succession, err)
	}
	if _, err := os.Lstat(w.guard().permitPath("hfs-test0")); err != nil {
		t.Fatal("the permit is gone behind the answer:", err)
	}
}

// Finding 2. rc.d/hostid of FreeBSD makes kern.hostuuid from smbios.system.uuid, unless that is one of 13 patterns that it knows to be shared.
// So for two boards that share another one the second UUID adds nothing: they are one machine here, without any cloned disk.
func TestReviewHostBootShowsTwoBoardsWithOneFirmwareUUID(t *testing.T) {
	const shared = "7b1f3c52-0a0b-4c0d-8e0f-101112131415"
	hostid := func(firmware string) string { return firmware } // hostid_hardware
	a, err := kernelOf(shared, hostid(shared), []byte("0123456789abcdef"))
	must(t, err)
	b, err := kernelOf(shared, hostid(shared), []byte("fedcba9876543210"))
	must(t, err)
	if a.Host != b.Host || a.Boot == b.Boot {
		t.Fatal("finding 2 is cured, turn this round")
	}
}
