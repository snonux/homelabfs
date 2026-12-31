package launchguard

// Review of host-boot-succession (docs/reviews/REVIEW-ad5-hostboot.md). Its findings 1 and 2 are cured, and the tests hold that.

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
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

// standing is the host of a broker that looks at the permit as the helper does. The guest is there or not, by its process.
type standing struct {
	brokerHost
	w    *world
	runs bool
}

func (h standing) Look(_ context.Context, t codec.EnrolledTarget, _ time.Time) (fencebroker.Standing, error) {
	_, err := os.Lstat(h.w.guard().permitPath(t.Name))
	return fencebroker.Standing{HostBoot: h.w.kernel.Boot, NoPermit: errors.Is(err, os.ErrNotExist), Closed: true, NoProcess: !h.runs, NoContext: !h.runs}, nil
}

// overAt asks a broker of boot n whether launch l is over, and lets the node check the answer.
func (w *world) overAt(n byte, l codec.NodeLaunch, runs bool) (codec.RecordedStop, error) {
	w.t.Helper()
	views := []record.UUID{uid(0x75)}
	return w.over(boot(n), standing{w: w, runs: runs}, looked{launch: l, views: views}, codec.StopQuestion{Target: codec.Target{VM: uid(0x10), Launch: l}, Views: views, HostBoot: true})
}

// over asks a broker in boot k, whose host and inventory these are.
func (w *world) over(k fencebroker.Kernel, host standing, inventory looked, q codec.StopQuestion) (codec.RecordedStop, error) {
	w.t.Helper()
	s, err := filestore.OpenCopiedUnprivileged(w.store, w.copy)
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { must(w.t, s.Close()) }()
	b, err := fencebroker.New(fencebroker.Config{Profile: fencebroker.ProfileNative, Store: s, Executor: host, Collateral: inventory,
		Authorizer: brokerHost{}, Clock: &brokerClock{now: time.Unix(1_800_000_000, 0)}, Key: brokerKey, HostBoot: k.Boot, Boot: uid(0x83), Plans: []fencebroker.Plan{plan},
		Kernel: func() (fencebroker.Kernel, error) { return k, nil }})
	if err != nil {
		w.t.Fatal(err)
	}
	q.Run, q.Attempt, q.Promise, q.Nonce = plan.Run, uid(1), hashOf(2), hashOf(3)
	answer, err := b.RecordedStop(w.t.Context(), q)
	if err != nil {
		return codec.RecordedStop{}, err
	}
	return codec.VerifyRecordedStop(codec.StopPins{Question: q, AllowlistSHA256: sha256.Sum256(w.allow), Allowlist: w.allow}, answer)
}

// Finding 1. The power fails between the permit and the moment in which the guard takes it away. The boot empties the place of the permits. If
// one is there all the same, as it was while they lay on the disk, the broker signs nothing: a plain "vm start" brings the guest up with no guard
// and no record. Nor does it after that start, when somebody took the permit away behind the guest.
func TestReviewHostBootAPermitThatOutlivesThePowerCut(t *testing.T) {
	w := newWorld(t)
	id := identity(1)
	l := codec.NodeLaunch{Node: uid(0x20), Incarnation: id.Incarnation, Launch: id.Launch}
	w.host.onStart = runtime.Goexit // the host is gone; the kernel lets go of the locks
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = w.launch("hfs-test0", id)
	}()
	<-done
	w.kernel = boot(3)
	w.wantPermit("hfs-test0", true, "after the cut, if nothing empties its place")
	if s, err := w.overAt(3, l, false); !errors.Is(err, fencebroker.ErrStanding) || !strings.Contains(err.Error(), "permit") {
		t.Fatalf("beside a permit: %+v, %v", s.Succession, err)
	}
	must(t, os.Remove(w.guard().permitPath("hfs-test0"))) // the boot does this, and later a person or the next guard
	if s, err := w.overAt(3, l, true); !errors.Is(err, fencebroker.ErrStanding) || !strings.Contains(err.Error(), "went round") {
		t.Fatalf("while the guest runs: %+v, %v", s.Succession, err)
	}
	if s, err := w.overAt(3, l, false); err != nil || s.Succession.Ran != boot(2).Boot || s.Succession.Now != boot(3).Boot {
		t.Fatalf("with no permit and no guest: %+v, %v", s.Succession, err)
	}
}

// The guard starts nothing where a permit would stay over a boot.
func TestNoPermitWhereABootLeavesIt(t *testing.T) {
	w := newWorld(t)
	w.onDisk = errors.New("a file system on the disk")
	w.refused("on the disk", "hfs-test0", identity(1), ErrPermit)
	w.onDisk = nil
	must(t, os.Remove(w.guard().permits()))
	w.refused("no place", "hfs-test0", identity(1), ErrPermit)
	must(t, os.Mkdir(w.guard().permits(), 0o700))
	if _, err := w.launch("hfs-test0", identity(1)); err != nil {
		t.Error(err)
	}
	if got := w.guard().permitPath("hfs-test0"); filepath.Dir(got) != filepath.Join(w.store, "permits") {
		t.Error(got)
	}
}

// Finding 2. rc.d/hostid of FreeBSD makes kern.hostuuid from smbios.system.uuid, unless that is one of 13 patterns that it knows to be shared.
// So for two boards that share another one the second UUID adds nothing. The one that the installation draws tells them apart.
func TestReviewHostBootTwoBoardsWithOneFirmwareUUID(t *testing.T) {
	const shared = "7b1f3c52-0a0b-4c0d-8e0f-101112131415"
	hostid := func(firmware string) string { return firmware } // hostid_hardware
	a, err := kernelOf(shared, hostid(shared), "9b2f6c1e-3d57-4a08-b1c4-7e60d2a95f13", []byte("0123456789abcdef"))
	must(t, err)
	b, err := kernelOf(shared, hostid(shared), "2c8e5a70-6b1f-4d93-a2e7-51f0c94b7d68", []byte("fedcba9876543210"))
	must(t, err)
	if a.Host == b.Host {
		t.Fatal("two boards are one machine")
	}
}
