//go:build linux

package csidriver

import (
	"slices"
	"testing"

	"github.com/container-storage-interface/spec/lib/go/csi"
	"google.golang.org/grpc/codes"

	"git.buetow.org/homelabfs/internal/csidriver/fakehost"
	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
)

func rox() *csi.VolumeCapability {
	return capability(csi.VolumeCapability_AccessMode_MULTI_NODE_READER_ONLY)
}

func (r *rig) stageAs(v view, c *csi.VolumeCapability) error {
	q := r.stageRequest(v)
	q.VolumeCapability = c
	_, err := r.node.NodeStageVolume(r.t.Context(), q)
	return err
}

func (r *rig) publishAs(v view, pod string, c *csi.VolumeCapability, readonly bool) error {
	q := r.publishRequest(v, pod)
	q.VolumeCapability, q.Readonly = c, readonly
	_, err := r.node.NodePublishVolume(r.t.Context(), q)
	return err
}

// TestNodeReadOnlyView: both mounts are read-only, whatever the pod asks for, every call
// can be repeated, and a restarted driver goes on.
func TestNodeReadOnlyView(t *testing.T) {
	r := newRig(t)
	r.host.SetReadOnly(true)
	r.ok(r.stageAs(viewA, rox()), r.stageAs(viewA, rox()))
	r.ok(r.publishAs(viewA, "pod-1", rox(), true), r.publishAs(viewA, "pod-2", rox(), false), r.publishAs(viewA, "pod-2", rox(), true))
	r.restart()
	r.ok(r.stageAs(viewA, rox()), r.publishAs(viewA, "pod-1", rox(), true))
	for _, path := range []string{r.staging(viewA), r.target("pod-1"), r.target("pod-2")} {
		if m := r.guest.Known[path]; !m.ReadOnly || !r.guest.Mounted[path] {
			t.Errorf("%s: %+v", path, m)
		}
	}
	s := r.host.Current(volA)
	if r.guest.Made != 3 || !s.ReadOnly || len(s.Publications) != 2 || s.Publications[0].Mode != csirecord.MultiNodeReaderOnly {
		t.Fatalf("%d mounts, stage %+v", r.guest.Made, s)
	}
	r.ok(r.unpublish(viewA, "pod-1"), r.unpublish(viewA, "pod-2"), r.unstage(viewA))
	r.clean(viewA)
}

// TestNodeViewOfTheOtherKind: a PV that does not fit the host's view is final. Nothing is
// asked of the host or mounted, also when the host is not ready, and what was staged stays.
func TestNodeViewOfTheOtherKind(t *testing.T) {
	for _, c := range []struct {
		name      string
		readOnly  bool
		good, bad *csi.VolumeCapability
		reason    string
	}{
		{"a reader's PV for a writer's view", false, rwo(), rox(), "view-enforcement-missing"},
		{"a writer's PV for a read-only view", true, rox(), rwo(), "access-mode-refused"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			r.host.SetReadOnly(c.readOnly)
			for _, ready := range []csihostapi.Reason{csihostapi.ReasonRecovering, ""} {
				r.host.SetReady(ready)
				r.want(r.stageAs(viewA, c.bad), codes.FailedPrecondition, c.reason)
			}
			if calls := r.host.Calls(); len(calls) != 0 || r.guest.Made != 0 {
				t.Fatalf("calls %v, %d mounts", calls, r.guest.Made)
			}
			r.ok(r.stageAs(viewA, c.good), r.publishAs(viewA, "pod-1", c.good, false))
			r.host.Calls()
			r.want(r.stageAs(viewA, c.bad), codes.Unavailable, c.reason) // its mount must not be forgotten
			r.want(r.publishAs(viewA, "pod-2", c.bad, true), codes.FailedPrecondition, c.reason)
			if calls := r.host.Calls(); len(calls) != 0 || r.guest.Made != 2 {
				t.Fatalf("calls %v, %d mounts", calls, r.guest.Made)
			}
			r.ok(r.unpublish(viewA, "pod-1"), r.unstage(viewA))
			r.clean(viewA)
		})
	}
}

// TestNodeViewChangesDuringACall: ending a leftover takes time, and the daemon may have been
// restarted with the other kind meanwhile. So the kind is looked at again before anything
// new is asked for.
func TestNodeViewChangesDuringACall(t *testing.T) {
	r := newRig(t)
	other := func() { r.host.SetReadOnly(true) }
	r.host.Fail(csihostapi.OpStage, fakehost.Reply)
	r.want(r.stageAs(viewA, rwo()), codes.Unavailable, "host-unreachable")
	r.host.Calls()
	r.host.Ended = other
	r.host.Fail(csihostapi.OpUnstage, fakehost.Lost) // of the look before the call; the call's own arrives
	r.want(r.stageAs(viewA, rwo()), codes.Unavailable, "access-mode-refused")
	if calls := r.host.Calls(); slices.Contains(calls, string(csihostapi.OpStage)) || len(calls) != 2 || r.guest.Made != 0 {
		t.Fatalf("stage: calls %v, %d mounts", calls, r.guest.Made)
	}

	r.host.SetReadOnly(false)
	r.ok(r.stageAs(viewA, rwo()))
	r.host.Fail(csihostapi.OpPublish, fakehost.Reply)
	r.want(r.publishAs(viewA, "pod-1", rwo(), false), codes.Unavailable, "host-unreachable")
	r.host.Calls()
	r.host.Ended = other
	r.want(r.publishAs(viewA, "pod-1", rwo(), false), codes.FailedPrecondition, "access-mode-refused")
	if calls := r.host.Calls(); len(calls) != 1 || calls[0] != string(csihostapi.OpUnpublish) || r.guest.Made != 1 {
		t.Fatalf("publish: calls %v, %d mounts", calls, r.guest.Made)
	}
}
