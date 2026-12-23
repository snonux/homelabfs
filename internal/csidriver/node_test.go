//go:build linux

package csidriver

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"reflect"
	"slices"
	"testing"

	"github.com/container-storage-interface/spec/lib/go/csi"
	"google.golang.org/grpc/codes"

	"git.buetow.org/homelabfs/internal/csidriver/fakehost"
	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/nodemount"
)

// Every call twice: the second has no new effect (K03).
func TestNodeLifecycleIsIdempotent(t *testing.T) {
	r := newRig(t)
	twice := func(f func() error) { r.t.Helper(); r.ok(f(), f()) }
	twice(func() error { return r.stage(viewA) })
	twice(func() error { return r.publish(viewA, "pod-1") })
	twice(func() error { return r.publish(viewA, "pod-2") }) // pods share the staged mount
	s := r.host.Current(volA)
	if r.guest.Made != 3 || s.Generation != 1 || len(s.Publications) != 2 || s.Publications[0].Pod != "pod-1" {
		t.Fatalf("%d mounts, stage %+v", r.guest.Made, s)
	}
	r.want(r.unstage(viewA), codes.FailedPrecondition, "live-publications")
	twice(func() error { return r.unpublish(viewA, "pod-1") })
	if _, err := os.Stat(r.target("pod-1")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the target is still there: %v", err)
	}
	r.ok(r.unpublish(viewA, "pod-2"))
	twice(func() error { return r.unstage(viewA) })
	r.clean(viewA)
	r.ok(r.stage(viewA)) // and again, with a new stage
	if s := r.host.Current(volA); s.Generation != 2 {
		t.Fatalf("stage %+v", s)
	}
	r.checkBoots(boot1)
}

func TestNodeRefusals(t *testing.T) {
	flags := rwo()
	flags.GetMount().MountFlags = []string{"soft"}
	group := rwo()
	group.GetMount().VolumeMountGroup = "100"
	fsType := rwo()
	fsType.GetMount().FsType = "ext4"
	block := &csi.VolumeCapability{AccessMode: rwo().AccessMode, AccessType: &csi.VolumeCapability_Block{Block: &csi.VolumeCapability_BlockVolume{}}}
	for name, c := range map[string]struct {
		capability *csi.VolumeCapability
		code       codes.Code
		reason     string
	}{
		"RWX":           {capability(csi.VolumeCapability_AccessMode_MULTI_NODE_MULTI_WRITER), codes.FailedPrecondition, "access-mode-refused"},
		"ROX":           {capability(csi.VolumeCapability_AccessMode_MULTI_NODE_READER_ONLY), codes.FailedPrecondition, "view-enforcement-missing"},
		"RWOP":          {capability(csi.VolumeCapability_AccessMode_SINGLE_NODE_SINGLE_WRITER), codes.InvalidArgument, "access-mode-refused"},
		"one RO node":   {capability(csi.VolumeCapability_AccessMode_SINGLE_NODE_READER_ONLY), codes.InvalidArgument, "access-mode-refused"},
		"one writer":    {capability(csi.VolumeCapability_AccessMode_MULTI_NODE_SINGLE_WRITER), codes.InvalidArgument, "access-mode-refused"},
		"unknown mode":  {capability(99), codes.InvalidArgument, "access-mode-refused"},
		"no mode":       {&csi.VolumeCapability{AccessType: rwo().AccessType}, codes.InvalidArgument, "capability-missing"},
		"no type":       {&csi.VolumeCapability{AccessMode: rwo().AccessMode}, codes.InvalidArgument, "capability-missing"},
		"mount options": {flags, codes.InvalidArgument, "mount-options-refused"},
		"mount group":   {group, codes.InvalidArgument, "mount-group-refused"},
		"file system":   {fsType, codes.InvalidArgument, "fs-type-refused"},
		"block":         {block, codes.InvalidArgument, "block-access-refused"},
		"no capability": {nil, codes.InvalidArgument, "capability-missing"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			q := r.stageRequest(viewA)
			q.VolumeCapability = c.capability
			_, err := r.node.NodeStageVolume(t.Context(), q)
			r.want(err, c.code, c.reason)
			r.ok(r.stage(viewA))
			r.host.Calls()
			p := r.publishRequest(viewA, "pod-1")
			p.VolumeCapability = c.capability
			_, err = r.node.NodePublishVolume(t.Context(), p)
			r.want(err, c.code, c.reason)
			if calls := r.host.Calls(); len(calls) != 0 || r.guest.Made != 1 {
				t.Fatalf("calls %v, %d mounts", calls, r.guest.Made)
			}
		})
	}
	r := newRig(t)
	r.ok(func() error {
		q := r.stageRequest(viewA)
		q.VolumeCapability = capability(csi.VolumeCapability_AccessMode_SINGLE_NODE_MULTI_WRITER)
		_, err := r.node.NodeStageVolume(t.Context(), q)
		return err
	}())
	for _, c := range []struct {
		change func(*csi.NodePublishVolumeRequest)
		code   codes.Code
		reason string
	}{
		{func(q *csi.NodePublishVolumeRequest) { q.VolumeId = "" }, codes.InvalidArgument, "volume-id-missing"},
		{func(q *csi.NodePublishVolumeRequest) { q.VolumeId = "x" }, codes.NotFound, "volume-unknown"},
		{func(q *csi.NodePublishVolumeRequest) { q.VolumeId = volA.String() + "/A" }, codes.NotFound, "volume-unknown"},
		{func(q *csi.NodePublishVolumeRequest) { q.TargetPath = "" }, codes.InvalidArgument, "target-path"},
		{func(q *csi.NodePublishVolumeRequest) { q.VolumeId, q.TargetPath = "x", "" }, codes.InvalidArgument, "target-path"},
		{func(q *csi.NodePublishVolumeRequest) { q.TargetPath = "/a/../b" }, codes.InvalidArgument, "target-path"},
		{func(q *csi.NodePublishVolumeRequest) { q.StagingTargetPath = "" }, codes.FailedPrecondition, "not-staged"},
		{func(q *csi.NodePublishVolumeRequest) { q.StagingTargetPath += "-other" }, codes.FailedPrecondition, "not-staged"},
		{func(q *csi.NodePublishVolumeRequest) { q.VolumeContext = nil }, codes.InvalidArgument, "pod-info-missing"},
		{func(q *csi.NodePublishVolumeRequest) { q.VolumeContext["nested"] = "/a" }, codes.InvalidArgument, "volume-attribute-refused"},
		{func(q *csi.NodePublishVolumeRequest) { q.VolumeContext[ephemeralKey] = "true" }, codes.InvalidArgument, "volume-attribute-refused"},
	} {
		q := r.publishRequest(viewA, "pod-1")
		c.change(q)
		_, err := r.node.NodePublishVolume(t.Context(), q)
		r.want(err, c.code, c.reason)
	}
}

// RO and subtree views are the host's to refuse (D8): as a reason for not being
// ready it is final, not a retry.
func TestNodeStageNotReady(t *testing.T) {
	r := newRig(t)
	for reason, code := range map[csihostapi.Reason]codes.Code{
		csihostapi.ReasonRecovering: codes.Unavailable, csihostapi.ReasonUnverified: codes.Unavailable, csihostapi.ReasonBlocked: codes.Unavailable,
		csihostapi.ReasonEnforcement: codes.FailedPrecondition,
	} {
		r.host.SetReady(reason)
		r.want(r.stage(viewA), code, string(reason))
	}
	r.host.SetReady("")
	r.filter = errors.New("no table")
	r.want(r.stage(viewA), codes.FailedPrecondition, "guest-filter-missing")
	r.filter = nil
	r.guest.Leaked = true
	r.want(r.stage(viewA), codes.Unavailable, "older-mount")
	if calls := r.host.Calls(); len(calls) != 0 || r.guest.Made != 0 {
		t.Fatalf("calls %v, %d mounts", calls, r.guest.Made)
	}
	r.guest.Leaked = false
	r.ok(r.stage(viewA))
	r.host.SetReady(csihostapi.ReasonRecovering)
	r.want(r.publish(viewA, "pod-1"), codes.Unavailable, "recovering")
	r.want(r.stage(viewA), codes.Unavailable, "recovering")
	if r.guest.Made != 1 || !r.guest.Mounted[r.staging(viewA)] {
		t.Fatal("a mount changed while the host was not ready")
	}
}

// quietHost refuses each Stage while it has no proof that the guest is the NFS client.
type quietHost struct {
	Host
	refuse bool
	asked  int
}

func (h *quietHost) Stage(ctx context.Context, q csirecord.StageRequest) (csihostapi.StageResult, error) {
	h.asked++
	if h.refuse {
		return csihostapi.StageResult{}, &csihostapi.Error{Code: csihostapi.CodeUnavailable, Reason: "guest-not-client"}
	}
	return h.Host.Stage(ctx, q)
}

// TestNodeStageAsksAgain: a guest that the host cannot prove (task cc5) gets UNAVAILABLE,
// which kubelet repeats, and mounts nothing. Every repeated call asks the host again, so
// it sends the frames that the proof needs, also for a stage that is mounted.
func TestNodeStageAsksAgain(t *testing.T) {
	r := newRig(t)
	h := &quietHost{Host: r.host, refuse: true}
	r.node.c.Host = h
	for range 3 {
		r.want(r.stage(viewA), codes.Unavailable, "guest-not-client")
	}
	if h.asked != 3 || r.guest.Made != 0 {
		t.Fatalf("asked %d times, %d mounts", h.asked, r.guest.Made)
	}
	h.refuse = false
	r.ok(r.stage(viewA), r.stage(viewA))
	if h.asked != 5 || r.guest.Made != 1 {
		t.Fatalf("asked %d times, %d mounts", h.asked, r.guest.Made)
	}
	h.refuse = true
	r.want(r.stage(viewA), codes.Unavailable, "guest-not-client")
	if !r.guest.Mounted[r.staging(viewA)] {
		t.Fatal("the refusal took the mount away")
	}
}

func TestNodeClaimHeldElsewhere(t *testing.T) {
	claims := fakehost.Claims(t, volA, volB)
	r := newRig(t)
	r.host = fakehost.New(t, claims, "r0", 2, hostAddr)
	r.restart()
	x := newRig(t)
	x.host = fakehost.New(t, claims, "r1", 3, hostAddr)
	x.restart()
	x.ok(x.stage(viewA))
	r.want(r.stage(viewA), codes.Unavailable, "claim-held")
	if r.guest.Made != 0 {
		t.Fatal("mounted without the claim")
	}
	x.ok(x.unstage(viewA))
	r.ok(r.stage(viewA))
	if c := r.host.Claim(volA); c.Worker != "r0" || len(c.Unproven) != 0 {
		t.Fatalf("claim %+v", c)
	}
}

// Every request of every call is lost once, before or after it took effect, with
// and without a driver restart. The repeated call completes, and nothing is left
// at the end.
func TestNodeInterruptedCalls(t *testing.T) {
	steps := []func(*rig) error{
		func(r *rig) error { return r.stage(viewA) },
		func(r *rig) error { return r.publish(viewA, "pod-1") },
		func(r *rig) error { return r.unpublish(viewA, "pod-1") },
		func(r *rig) error { return r.unstage(viewA) },
	}
	for i, ops := range [][]csihostapi.Operation{
		{csihostapi.OpStatus, csihostapi.OpStage}, {csihostapi.OpStatus, csihostapi.OpPublish},
		{csihostapi.OpStatus, csihostapi.OpUnpublish}, {csihostapi.OpStatus, csihostapi.OpUnstage},
	} {
		for _, o := range ops {
			for _, f := range []fakehost.Fault{fakehost.Lost, fakehost.Reply} {
				for _, restart := range []bool{false, true} {
					t.Run(fmt.Sprint(i, o, f, restart), func(t *testing.T) {
						r := newRig(t)
						for j, step := range steps {
							if j == i {
								r.host.Fail(o, f)
								r.want(step(r), codes.Unavailable, "host-unreachable")
								if restart {
									r.restart()
								}
							}
							r.ok(step(r))
						}
						r.clean(viewA)
						if r.guest.Made != 2 {
							t.Fatalf("%d mounts", r.guest.Made)
						}
					})
				}
			}
		}
	}
}

// An unmount that was interrupted is finished first when the volume is wanted
// again, because its generation cannot be mounted twice.
func TestNodeResumesAfterInterruptedUnmount(t *testing.T) {
	busy := refuse(nodemount.CodeInternal, "umount-busy")
	for name, interrupt := range map[string]func(*rig){
		"busy":             func(r *rig) { r.guest.UmountErr = busy },
		"superblock alive": func(r *rig) { r.guest.UmountErr = refuse(nodemount.CodeUnavailable, "superblock-alive") },
		"lost call":        func(r *rig) { r.host.Fail(csihostapi.OpStatus, fakehost.Lost) },
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.ok(r.stage(viewA))
			interrupt(r)
			if r.unstage(viewA) == nil {
				t.Fatal("not interrupted")
			}
			r.restart()
			r.ok(r.stage(viewA))
			if s := r.host.Current(volA); s.Generation != 2 || !r.guest.Mounted[r.staging(viewA)] {
				t.Fatalf("stage %+v", s)
			}
			r.ok(r.publish(viewA, "pod-1"))
			interrupt(r)
			if r.unpublish(viewA, "pod-1") == nil {
				t.Fatal("not interrupted")
			}
			r.restart()
			r.ok(r.publish(viewA, "pod-1"))
			if s := r.host.Current(volA); len(s.Publications) != 1 || s.Publications[0].Generation != 2 {
				t.Fatalf("stage %+v", s)
			}
			r.ok(r.unpublish(viewA, "pod-1"), r.unstage(viewA))
			r.clean(viewA)
		})
	}
	// While it stays busy, everything stays.
	r := newRig(t)
	r.ok(r.stage(viewA))
	r.guest.UmountErr = busy
	r.want(r.unstage(viewA), codes.Internal, "umount-busy")
	r.guest.UmountErr = busy
	r.want(r.stage(viewA), codes.Unavailable, "umount-busy")
	if calls := r.host.Calls(); !reflect.DeepEqual(calls, []string{"Stage"}) || r.host.Claim(volA).Worker != "r0" {
		t.Fatalf("calls %v", calls)
	}
}

// The host began to end the stage and the node's record is lost: the next stage
// finishes that first instead of getting stage-ending for ever.
func TestNodeStageWhileHostIsClosing(t *testing.T) {
	r := newRig(t)
	r.ok(r.stage(viewA))
	r.guest.Known, r.guest.Mounted = map[string]nodemount.Record{}, map[string]bool{}
	r.host.Interrupt()
	r.host.Interrupt()
	r.want(r.unstage(viewA), codes.Internal, "internal")
	if s := r.host.Current(volA); s.State != csirecord.Closing {
		t.Fatalf("stage %+v", s)
	}
	r.ok(r.stage(viewA))
	if s := r.host.Current(volA); s.Generation != 2 {
		t.Fatalf("stage %+v", s)
	}
}

func TestNodeMountFailure(t *testing.T) {
	r := newRig(t)
	r.guest.MountErr = errMount
	r.want(r.stage(viewA), codes.Unavailable, "mount-failed")
	r.ok(r.stage(viewA)) // the same stage
	r.guest.MountErr = errMount
	r.want(r.publish(viewA, "pod-1"), codes.Unavailable, "mount-failed")
	r.ok(r.publish(viewA, "pod-1"))
	if s := r.host.Current(volA); s.Generation != 1 || len(s.Publications) != 1 {
		t.Fatalf("stage %+v", s)
	}
	r.ok(r.unpublish(viewA, "pod-1"), r.unstage(viewA))
	// A pod that gives up after the failure leaves nothing either.
	r.guest.MountErr = errMount
	r.want(r.stage(viewA), codes.Unavailable, "mount-failed")
	r.ok(r.unstage(viewA))
	r.clean(viewA)
	// A failed mount whose stage has ended meanwhile does not block a new one.
	r.guest.MountErr = errMount
	r.want(r.stage(viewA), codes.Unavailable, "mount-failed")
	r.ok(r.endAtHost(viewA))
	r.ok(r.stage(viewA))
}

// endAtHost ends the view's stage behind the driver's back.
func (r *rig) endAtHost(v view) error {
	st, err := r.host.Status(r.t.Context(), v.Volume, v.Name)
	if err != nil {
		return err
	}
	return r.host.Unstage(r.t.Context(), csihostapi.UnstageRequest{StageRef: r.node.ref(v, st.Stage), Authority: st.Authority})
}

// The node's own record of an older stage, or of another path, is unmounted by
// the rule before a new stage.
func TestNodeOlderMount(t *testing.T) {
	r := newRig(t)
	r.ok(r.stage(viewA), r.endAtHost(viewA))
	r.guest.UmountErr = refuse(nodemount.CodeInternal, "umount-busy")
	r.want(r.stage(viewA), codes.Unavailable, "umount-busy")
	if s := r.host.Current(volA); s != nil {
		t.Fatalf("staged beside the older mount: %+v", s)
	}
	r.ok(r.stage(viewA))
	q := r.stageRequest(viewA)
	other := r.staging(viewA) + "-other"
	q.StagingTargetPath = other
	_, err := r.node.NodeStageVolume(t.Context(), q)
	r.ok(err)
	if len(r.guest.Mounted) != 1 || !r.guest.Mounted[other] || r.host.Current(volA).Generation != 3 {
		t.Fatalf("mounts %v, stage %+v", r.guest.Mounted, r.host.Current(volA))
	}
	r.ok(r.unstage(viewA)) // the old path has nothing; the stage is the other path's
	if r.host.Current(volA) == nil {
		t.Fatal("the stage of another path was ended")
	}
}

// A Stage that was given up arrives after the Unstage and takes the claim again.
func TestNodeLateStage(t *testing.T) {
	for _, when := range []string{"before Unstage", "next contact", "driver restart"} {
		t.Run(when, func(t *testing.T) {
			r := newRig(t)
			r.host.Fail(csihostapi.OpStage, fakehost.Late)
			r.want(r.stage(viewA), codes.Unavailable, "host-unreachable")
			switch when {
			case "before Unstage":
				r.host.Deliver()
				r.ok(r.unstage(viewA))
			case "next contact":
				r.ok(r.stage(viewA), r.unstage(viewA))
				r.host.Deliver()
				if r.host.Claim(volA).Worker != "r0" {
					t.Fatal("the late stage did not take the claim")
				}
				r.ok(r.stage(viewB), r.unstage(viewB)) // any other call
			case "driver restart":
				r.restart()
				r.host.Deliver()
				r.ok(r.unstage(viewA))
			}
			r.clean(viewA)
		})
	}
	// Not while something could be mounted that no record explains.
	r := newRig(t)
	r.host.Fail(csihostapi.OpStage, fakehost.Reply)
	r.want(r.stage(viewA), codes.Unavailable, "host-unreachable")
	r.guest.Leaked = true
	r.want(r.unstage(viewA), codes.Unavailable, "older-mount")
	if r.host.Current(volA) == nil {
		t.Fatal("the stage was ended without proof")
	}
}

// A late Publish leaves a publication without a mount; it must not block the
// end of the stage.
func TestNodeLatePublish(t *testing.T) {
	r := newRig(t)
	r.ok(r.stage(viewA))
	r.host.Fail(csihostapi.OpPublish, fakehost.Late)
	r.want(r.publish(viewA, "pod-1"), codes.Unavailable, "host-unreachable")
	r.ok(r.unpublish(viewA, "pod-1"))
	r.host.Deliver()
	if len(r.host.Current(volA).Publications) != 1 {
		t.Fatal("the late publication is not there")
	}
	r.ok(r.unstage(viewA))
	r.clean(viewA)
}

// After a guest reboot the old stage is never ended by the node service (K01).
func TestNodeGuestReboot(t *testing.T) {
	r := newRig(t)
	r.ok(r.stage(viewA), r.publish(viewA, "pod-1"))
	r.boot = boot2
	r.guest.Reboot()
	r.restart()
	r.host.Calls()
	r.ok(r.unpublish(viewA, "pod-1"), r.unstage(viewA)) // kubelet cleans up
	if s, calls := r.host.Current(volA), r.host.Calls(); s == nil || s.Boot != boot1 || len(s.Publications) != 1 || len(calls) != 0 {
		t.Fatalf("stage %+v, calls %v", s, calls)
	}
	r.want(r.stage(viewA), codes.Unavailable, "other-stage")
	r.host.EndBoot(volA)
	r.ok(r.stage(viewA), r.publish(viewA, "pod-1"))
	if c := r.host.Claim(volA); len(c.Unproven) != 1 || c.Stage != 2 {
		t.Fatalf("claim %+v", c)
	}
	r.checkBoots(boot1, boot2)
}

// s and g survive a daemon restart; requests carry the new authority.
func TestNodeDaemonRestart(t *testing.T) {
	r := newRig(t)
	r.ok(r.stage(viewA), r.publish(viewA, "pod-1"))
	r.host.Restart()
	r.ok(r.stage(viewA), r.publish(viewA, "pod-1"), r.publish(viewA, "pod-2"))
	if s := r.host.Current(volA); s.Generation != 1 || len(s.Publications) != 2 || r.guest.Made != 3 {
		t.Fatalf("stage %+v, %d mounts", s, r.guest.Made)
	}
	r.host.Restart()
	r.ok(r.unpublish(viewA, "pod-1"), r.unpublish(viewA, "pod-2"), r.unstage(viewA))
	r.clean(viewA)
}

func TestNodeConflicts(t *testing.T) {
	r := newRig(t)
	r.ok(r.stage(viewA), r.publish(viewA, "pod-1"), r.stage(viewB))
	other := r.publishRequest(viewA, "pod-1")
	other.VolumeCapability = capability(csi.VolumeCapability_AccessMode_SINGLE_NODE_MULTI_WRITER)
	_, err := r.node.NodePublishVolume(t.Context(), other)
	r.want(err, codes.Unavailable, "target-busy")
	readonly := r.publishRequest(viewA, "pod-1")
	readonly.Readonly = true
	_, err = r.node.NodePublishVolume(t.Context(), readonly)
	r.want(err, codes.Unavailable, "target-conflict")
	r.want(r.unpublish(viewB, "pod-1"), codes.FailedPrecondition, "path-conflict")
	_, err = r.node.NodeUnstageVolume(t.Context(), &csi.NodeUnstageVolumeRequest{VolumeId: viewB.handle(), StagingTargetPath: r.staging(viewA)})
	r.want(err, codes.FailedPrecondition, "path-conflict")
	// A mount that no record explains is preserved, and so is what lies in a target.
	r.guest.Mounted[r.target("unknown")] = true
	r.want(r.unpublish(viewA, "unknown"), codes.FailedPrecondition, "unknown-mount")
	r.ok(r.publish(viewA, "full"), os.WriteFile(r.target("full")+"/file", nil, 0o600))
	r.want(r.unpublish(viewA, "full"), codes.Internal, "target-not-removed")
	r.ok(os.Remove(r.target("full")+"/file"), r.unpublish(viewA, "full"))
	// The mount is gone below a record (K04).
	delete(r.guest.Mounted, r.staging(viewA))
	r.want(r.publish(viewA, "pod-3"), codes.FailedPrecondition, "mount-gone")
	if n := len(r.host.Current(volA).Publications); n != 1 {
		t.Fatalf("%d publications", n)
	}
	// One call per volume; other volumes go on.
	if !r.node.take(volA) {
		t.Fatal("volume is busy")
	}
	r.want(r.stage(view{volA, "music-state"}), codes.Aborted, "call-running")
	r.want(r.stage(viewA), codes.Unavailable, "call-running") // its mount must not be forgotten
	r.want(r.unpublish(viewA, "pod-1"), codes.Aborted, "call-running")
	r.ok(r.stage(viewB))
}

// An unknown code must not become OK, the zero value.
func TestStatusOf(t *testing.T) {
	for _, c := range []struct {
		err    error
		code   codes.Code
		reason string
	}{
		{&csihostapi.Error{Code: "new", Reason: "x"}, codes.Internal, "x"},
		{errors.New("x"), codes.Internal, "internal"},
		{&csihostapi.Error{Code: csihostapi.CodeDenied, Reason: "certificate-expired"}, codes.PermissionDenied, "certificate-expired"},
		{&csihostapi.Error{Code: csihostapi.CodeDenied, Reason: "view-not-allowed"}, codes.NotFound, "view-not-allowed"},
		{&csihostapi.Error{Code: csihostapi.CodeDeadline, Reason: "host-deadline"}, codes.DeadlineExceeded, "host-deadline"},
		{&nodemount.Error{Code: nodemount.CodeUnavailable, Reason: "export-unknown", Err: &csihostapi.Error{Code: csihostapi.CodeInternal, Reason: "y"}}, codes.Unavailable, "export-unknown"},
		{&nodemount.Error{Code: nodemount.CodeDeadline, Reason: "mount-running"}, codes.DeadlineExceeded, "mount-running"},
	} {
		wantStatus(t, statusOf(c.err), c.code, c.reason)
	}
}

func TestExportState(t *testing.T) {
	r := newRig(t)
	id := viewA.identity(1, 0)
	before, err := Export{r.host}.ExportState(t.Context(), id)
	if err != nil || before.Answer != nodemount.AnswerRefusing || before.Authority == "" || before.Stop != nodemount.StopUnknown {
		t.Fatalf("%+v, %v", before, err)
	}
	r.ok(r.stage(viewA))
	r.host.Restart()
	after, err := Export{r.host}.ExportState(t.Context(), id)
	if err != nil || after.Answer != nodemount.AnswerServing || after.Authority == before.Authority {
		t.Fatalf("%+v, %v", after, err)
	}
	r.host.Fail(csihostapi.OpStatus, fakehost.Lost)
	if _, err := (Export{r.host}).ExportState(t.Context(), id); err == nil {
		t.Fatal("no error")
	}
}

func TestNewNodeNeedsEverything(t *testing.T) {
	r := newRig(t)
	for i, change := range []func(*NodeConfig){
		func(c *NodeConfig) { c.Worker = "" }, func(c *NodeConfig) { c.Boot = csirecord.ID{} }, func(c *NodeConfig) { c.Host = nil },
		func(c *NodeConfig) { c.Mounts = nil }, func(c *NodeConfig) { c.GuestFilter = nil }, func(c *NodeConfig) { c.StateDir = "" },
		func(c *NodeConfig) { c.KubeletDir = "" }, func(c *NodeConfig) { c.KubeletDir = "/" }, func(c *NodeConfig) { c.KubeletDir += "/" },
		func(c *NodeConfig) { c.KubeletDir = "var/lib/kubelet" },
	} {
		c := r.node.c
		change(&c)
		if _, err := NewNode(c); err == nil {
			t.Errorf("case %d: accepted", i)
		}
	}
	if id, err := BootID(); err != nil || !id.Valid() {
		t.Fatalf("%v, %v", id, err)
	}
	got, err := r.node.NodeGetCapabilities(t.Context(), nil)
	r.ok(err)
	var have []csi.NodeServiceCapability_RPC_Type
	for _, c := range got.Capabilities {
		have = append(have, c.GetRpc().GetType())
	}
	if want := []csi.NodeServiceCapability_RPC_Type{1, 2, 7, 5}; !slices.Equal(have, want) {
		t.Fatalf("capabilities %v", have)
	}
}
