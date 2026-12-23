//go:build linux

package csidriver

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/sys/unix"
	"google.golang.org/grpc/codes"

	"git.buetow.org/homelabfs/internal/csidriver/fakehost"
	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/nodemount"
)

// pair makes two workers whose hosts share the claim store.
func pair(t *testing.T) (r, x *rig) {
	t.Helper()
	claims := fakehost.Claims(t, volA, volB)
	r, x = newRig(t), newRig(t)
	r.host, x.host = fakehost.New(t, claims, "r0", 2, hostAddr), fakehost.New(t, claims, "r1", 3, hostAddr)
	r.restart()
	x.restart()
	return r, x
}

func (r *rig) wantHolder(v view) {
	r.t.Helper()
	s, c := r.host.Current(v.Volume), r.host.Claim(v.Volume)
	if s == nil || c.Worker != "r0" || c.Stage != s.Generation || !r.guest.Mounted[r.staging(v)] {
		r.t.Fatalf("stage %+v, claim %+v, mounts %v", s, c, r.guest.Mounted)
	}
}

// B1: an Unstage that got no answer runs after the view was staged again. It
// must name an ended generation.
func TestNodeLateUnstage(t *testing.T) {
	late := func(r *rig) { // the later look and the call each send one
		r.host.Fail(csihostapi.OpUnstage, fakehost.Late)
		r.host.Fail(csihostapi.OpUnstage, fakehost.Late)
	}
	for name, prepare := range map[string]func(*rig){
		"Stage reply lost": func(r *rig) {
			r.host.Fail(csihostapi.OpStage, fakehost.Reply)
			r.want(r.stage(viewA), codes.Unavailable, "host-unreachable")
			late(r)
			r.want(r.unstage(viewA), codes.Unavailable, "host-unreachable")
		},
		"driver died before the record": func(r *rig) {
			r.host.Fail(csihostapi.OpStage, fakehost.Reply)
			r.want(r.stage(viewA), codes.Unavailable, "host-unreachable")
			r.restart()
			late(r)
			r.want(r.unstage(viewA), codes.Unavailable, "host-unreachable")
			r.restart()
		},
		"after a mount": func(r *rig) {
			r.ok(r.stage(viewA))
			r.host.Fail(csihostapi.OpUnstage, fakehost.Late)
			r.want(r.unstage(viewA), codes.Unavailable, "host-unreachable")
		},
		"sent by the later look": func(r *rig) {
			r.host.Fail(csihostapi.OpStage, fakehost.Late)
			r.want(r.stage(viewA), codes.Unavailable, "host-unreachable")
			r.ok(r.unstage(viewA))
			r.host.Deliver()
			r.host.Fail(csihostapi.OpUnstage, fakehost.Late)
			r.ok(r.stage(viewB))
		},
		"no directory to mount on": func(r *rig) {
			r.guest.RefuseErr = refuse(nodemount.CodeRefused, "target-directory")
			r.want(r.stage(viewA), codes.Unavailable, "target-directory")
			late(r)
			r.want(r.unstage(viewA), codes.Unavailable, "host-unreachable")
		},
	} {
		t.Run(name, func(t *testing.T) {
			r, x := pair(t)
			prepare(r)
			if r.host.Waiting() == 0 {
				t.Fatal("no Unstage is late")
			}
			r.ok(r.stage(viewA))
			r.ok(r.publish(viewA, "pod-1"), r.unpublish(viewA, "pod-1"))
			r.host.Deliver()
			r.wantHolder(viewA)
			x.want(x.stage(viewA), codes.Unavailable, "claim-held")
			r.ok(r.publish(viewA, "pod-1"), r.unpublish(viewA, "pod-1"), r.unstage(viewA))
			x.ok(x.stage(viewA))
		})
	}
}

// B1 for a publication: a late Unpublish must not end the one that is bound.
func TestNodeLateUnpublish(t *testing.T) {
	for name, restart := range map[string]bool{"same driver": false, "driver restart": true} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.ok(r.stage(viewA))
			r.host.Fail(csihostapi.OpPublish, fakehost.Reply)
			r.want(r.publish(viewA, "pod-1"), codes.Unavailable, "host-unreachable")
			r.host.Fail(csihostapi.OpUnpublish, fakehost.Late)
			r.want(r.unpublish(viewA, "pod-1"), codes.Unavailable, "host-unreachable")
			if restart {
				r.restart()
			}
			r.ok(r.publish(viewA, "pod-1"))
			r.host.Deliver()
			rec := r.guest.Known[r.target("pod-1")]
			if p := r.host.Current(volA).Publications; len(p) != 1 || p[0].Generation != rec.ID.Publication {
				t.Fatalf("publications %+v, bound %+v", p, rec.ID)
			}
			r.ok(r.publish(viewA, "pod-1"), r.unpublish(viewA, "pod-1"), r.unstage(viewA))
			r.clean(viewA)
		})
	}
}

// A record whose generation the host retired already is ended, never used.
func TestNodeRecordOfRetiredGeneration(t *testing.T) {
	r := newRig(t)
	r.guest.MountErr = errMount
	r.want(r.stage(viewA), codes.Unavailable, "mount-failed")
	r.ok(r.endAtHost(viewA))
	r.host.Fail(csihostapi.OpStage, fakehost.Reply)
	r.want(r.stage(viewA), codes.Unavailable, "host-unreachable") // generation 2 is nowhere recorded
	r.ok(r.stage(viewA))
	r.wantHolder(viewA)
	if s := r.host.Current(volA); s.Generation != 3 {
		t.Fatalf("stage %+v", s)
	}
	// N2: a publish that failed under a stage that ended does not keep its target.
	r.guest.MountErr = errMount
	r.want(r.publish(viewA, "pod-1"), codes.Unavailable, "mount-failed")
	r.ok(r.unstage(viewA), r.stage(viewA), r.publish(viewA, "pod-1"))
	// The host no longer lists a publication that is bound here: it stays as it is.
	g := r.guest.Known[r.target("pod-1")].ID.Publication
	r.ok(r.unpublishAtHost(viewA, g))
	r.want(r.publish(viewA, "pod-1"), codes.Unavailable, "older-mount")
	if !r.guest.Mounted[r.target("pod-1")] || len(r.host.Current(volA).Publications) != 0 {
		t.Fatal("the bind mount was replaced")
	}
	r.ok(r.unpublish(viewA, "pod-1"), r.unstage(viewA))
	r.clean(viewA)
}

func (r *rig) unpublishAtHost(v view, g uint64) error {
	st, err := r.host.Status(r.t.Context(), v.Volume, v.Name)
	if err != nil {
		return err
	}
	for _, p := range st.Stage.Publications {
		if p.Generation == g {
			return r.node.retire(r.t.Context(), st, p)
		}
	}
	return errors.New("no such publication")
}

// B2: a late Stage is found at the next contact although the first look saw
// nothing, any number of contacts later, and after a driver restart.
func TestNodeLateStageIsFound(t *testing.T) {
	for name, between := range map[string]func(*rig){
		"next contact":          func(*rig) {},
		"many contacts":         func(r *rig) { r.ok(r.stage(viewB), r.unstage(viewB), r.stage(viewB), r.unstage(viewB)) },
		"driver restart":        func(r *rig) { r.restart() },
		"restart, then contact": func(r *rig) { r.restart(); r.ok(r.stage(viewB), r.unstage(viewB)) },
		"contacts, authority change": func(r *rig) {
			r.ok(r.stage(viewB), r.unstage(viewB))
			r.host.Transition()
			r.ok(r.stage(viewB), r.unstage(viewB))
		},
		"authority change, driver restart": func(r *rig) {
			r.host.Transition()
			r.ok(r.stage(viewA), r.unstage(viewA))
			r.restart()
			r.ok(r.stage(viewB), r.unstage(viewB))
		},
		"answered stage since": func(r *rig) {
			r.ok(r.stage(viewA), r.unstage(viewA), r.stage(viewB), r.unstage(viewB))
		},
		"another stage since": func(r *rig) { r.ok(r.stage(viewA), r.unstage(viewA)); r.restart() },
	} {
		for _, unstage := range []bool{true, false} {
			t.Run(name, func(t *testing.T) {
				r, x := pair(t)
				r.host.Fail(csihostapi.OpStage, fakehost.Running)
				r.want(r.stage(viewA), codes.Unavailable, "host-unreachable")
				if unstage {
					r.ok(r.unstage(viewA))
				}
				between(r)
				r.host.Deliver()
				x.want(x.stage(viewA), codes.Unavailable, "claim-held")
				r.ok(r.stage(viewB), r.unstage(viewB))
				r.clean(viewA)
				x.ok(x.stage(viewA))
			})
		}
	}
	// A look that failed is made again (N1), also for another view of the volume
	// that the call works on.
	r := newRig(t)
	other := view{volA, "music-state"}
	r.host.Fail(csihostapi.OpStage, fakehost.Late)
	r.want(r.stage(viewA), codes.Unavailable, "host-unreachable")
	r.host.Deliver()
	r.host.Fail(csihostapi.OpUnstage, fakehost.Lost)
	r.ok(r.stage(viewB))
	r.ok(r.stage(other), r.unstage(other), r.unstage(viewB))
	r.clean(viewA)
}

// B3: from the moment a stage may exist, kubelet gets no code that makes it
// forget the device.
func TestNodeStageKeepsKubeletInterested(t *testing.T) {
	noTable := func(r *rig) { r.filter = errors.New("no table") }
	noViews := func(r *rig) { r.host.SetReady(csihostapi.ReasonEnforcement) }
	uncertain := func(r *rig) {
		r.host.Fail(csihostapi.OpStage, fakehost.Late)
		r.want(r.stage(viewA), codes.Unavailable, "host-unreachable")
	}
	staged := func(r *rig) { r.ok(r.stage(viewA)) }
	for name, c := range map[string]struct {
		before, fault func(*rig)
		reason        string
	}{
		"mount fails":                    {nil, func(r *rig) { r.guest.MountErr = errMount }, "mount-failed"},
		"no directory":                   {nil, func(r *rig) { r.guest.RefuseErr = refuse(nodemount.CodeRefused, "target-directory") }, "target-directory"},
		"record not written":             {nil, func(r *rig) { r.guest.RefuseErr = refuse(nodemount.CodeInternal, "record-write") }, "record-write"},
		"filter missing, uncertain":      {uncertain, noTable, "guest-filter-missing"},
		"filter missing, staged":         {staged, noTable, "guest-filter-missing"},
		"enforcement missing, uncertain": {uncertain, noViews, "view-enforcement-missing"},
		"enforcement missing, staged":    {staged, noViews, "view-enforcement-missing"},
		"older mount busy": {func(r *rig) { r.ok(r.stage(viewA), r.endAtHost(viewA)) },
			func(r *rig) { r.guest.UmountErr = refuse(nodemount.CodeInternal, "umount-busy") }, "umount-busy"},
		"mount gone": {staged, func(r *rig) { delete(r.guest.Mounted, r.staging(viewA)) }, "mount-gone"},
	} {
		for _, restart := range []bool{false, true} {
			t.Run(name, func(t *testing.T) {
				r, x := pair(t)
				if c.before != nil {
					c.before(r)
				}
				if restart {
					r.restart()
				}
				c.fault(r)
				r.want(r.stage(viewA), codes.Unavailable, c.reason)
				// So the pod's end brings an unstage, and the other worker can go on.
				r.filter = nil
				r.host.SetReady("")
				r.host.Deliver()
				r.ok(r.unstage(viewA))
				r.clean(viewA)
				x.ok(x.stage(viewA))
			})
		}
	}
	r := newRig(t)
	r.host.Garble = true // Stage took effect; its answer cannot be read
	r.want(r.stage(viewA), codes.Unavailable, "malformed-response")
	r.ok(r.unstage(viewA))
	r.clean(viewA)
	noTable(r)
	r.want(r.stage(viewA), codes.FailedPrecondition, "guest-filter-missing") // nothing can be left
}

// The same for a pod's target.
func TestNodePublishKeepsKubeletInterested(t *testing.T) {
	r := newRig(t)
	r.ok(r.stage(viewA))
	r.want(r.publish(viewB, "pod-9"), codes.FailedPrecondition, "not-staged") // nothing can be left
	r.guest.MountErr = errMount
	r.want(r.publish(viewA, "pod-1"), codes.Unavailable, "mount-failed")
	r.guest.RefuseErr = refuse(nodemount.CodeRefused, "target-directory")
	r.want(r.publish(viewA, "pod-2"), codes.Unavailable, "target-directory")
	r.ok(r.publish(viewA, "pod-3"))
	delete(r.guest.Mounted, r.target("pod-3"))
	r.want(r.publish(viewA, "pod-3"), codes.Unavailable, "mount-gone")
	r.ok(r.publish(viewA, "pod-4"))
	r.host.SetReady(csihostapi.ReasonEnforcement)
	r.want(r.publish(viewA, "pod-2"), codes.Unavailable, "view-enforcement-missing")
	r.want(r.publish(viewA, "pod-4"), codes.Unavailable, "view-enforcement-missing")
	r.want(r.publish(viewA, "pod-5"), codes.FailedPrecondition, "view-enforcement-missing")
	r.restart()
	r.want(r.publish(viewA, "pod-4"), codes.Unavailable, "view-enforcement-missing")
	r.host.SetReady("")
	for _, pod := range []string{"pod-1", "pod-2", "pod-3", "pod-4", "pod-5"} {
		r.ok(r.unpublish(viewA, pod))
	}
	r.ok(r.unstage(viewA))
	r.clean(viewA)
}

// A failed record is no mount: what the guest still has must be proven absent
// again. And no publication is asked for beside the wrong stage (N1).
func TestNodeChecksBeforeUse(t *testing.T) {
	r := newRig(t)
	r.guest.MountErr = errMount
	r.want(r.stage(viewA), codes.Unavailable, "mount-failed")
	r.host.Calls()
	r.want(r.publish(viewA, "pod-1"), codes.FailedPrecondition, "not-staged") // the record is not mounted
	r.guest.Leaked = true
	r.want(r.stage(viewA), codes.Unavailable, "older-mount")
	r.guest.Leaked = false
	if calls := r.host.Calls(); len(calls) != 0 {
		t.Fatalf("calls %v", calls)
	}
	r.ok(r.stage(viewA), r.endAtHost(viewA))
	r.host.Calls()
	r.want(r.publish(viewA, "pod-1"), codes.FailedPrecondition, "not-staged") // the host has none
	st, err := r.host.Status(t.Context(), volA, viewA.Name)
	r.ok(err)
	_, err = r.host.Stage(t.Context(), csirecord.StageRequest{Volume: volA, View: viewA.Name, Boot: r.boot, Mode: csirecord.SingleNodeWriter, Authority: st.Authority})
	r.ok(err)
	r.host.Calls()
	r.want(r.publish(viewA, "pod-1"), codes.FailedPrecondition, "not-staged") // the host has another one
	if calls := r.host.Calls(); len(calls) != 0 {
		t.Fatalf("calls %v", calls)
	}
}

// A look that failed is made again, also when no Stage is unanswered (N1).
func TestNodeFailedLookIsRepeated(t *testing.T) {
	r := newRig(t)
	r.guest.RefuseErr = refuse(nodemount.CodeRefused, "target-directory")
	r.want(r.stage(viewA), codes.Unavailable, "target-directory")
	r.host.Fail(csihostapi.OpUnstage, fakehost.Lost)
	r.ok(r.stage(viewB))
	if r.host.Current(volA) == nil {
		t.Fatal("the look did not fail")
	}
	r.ok(r.stage(viewB), r.unstage(viewB))
	r.clean(viewA)
}

// A look beside a live record settles nothing: the record can end before the
// stage does.
func TestNodeLookBesideRecord(t *testing.T) {
	r := newRig(t)
	r.ok(r.stage(viewA), r.stage(viewB))
	r.guest.UmountErr = refuse(nodemount.CodeInternal, "umount-busy")
	r.want(r.unstage(viewA), codes.Internal, "umount-busy")
	r.host.Fail(csihostapi.OpStatus, 0)
	r.host.Fail(csihostapi.OpStatus, fakehost.Lost)
	r.want(r.stage(viewA), codes.Unavailable, "host-unreachable") // it unmounted, and could not ask further
	r.host.Interrupt()
	r.filter = errors.New("no table")
	r.want(r.stage(viewA), codes.Unavailable, "guest-filter-missing")
	r.filter = nil
	r.ok(r.unstage(viewA), r.unstage(viewB))
	r.clean(viewA)
}

// Even without its intents the driver looks again after an unstage.
func TestNodeLateStageWithoutIntent(t *testing.T) {
	r := newRig(t)
	r.host.Fail(csihostapi.OpStage, fakehost.Late)
	r.want(r.stage(viewA), codes.Unavailable, "host-unreachable")
	r.intents = t.TempDir()
	r.restart()
	r.ok(r.unstage(viewA))
	r.host.Deliver()
	r.ok(r.stage(viewB), r.unstage(viewB))
	r.clean(viewA)
}

// N6: an outage costs one call the wait of the look, not every call.
func TestNodeLookDuringOutage(t *testing.T) {
	r := newRig(t)
	r.host.Fail(csihostapi.OpStage, fakehost.Late)
	r.want(r.stage(viewA), codes.Unavailable, "host-unreachable")
	for range 6 { // the look's, and one for each of the five calls
		r.host.Fail(csihostapi.OpStatus, fakehost.Lost)
	}
	for range 5 {
		r.want(r.stage(viewB), codes.Unavailable, "host-unreachable")
	}
	r.host.Deliver()
	r.ok(r.stage(viewB)) // the host answers again
	r.ok(r.stage(viewB)) // and the look is made
	if r.host.Current(volA) != nil {
		t.Fatal("the late stage is left")
	}
}

// The intent is durable before the request, and one that cannot be written or
// read stops the driver from going on without it.
func TestNodeIntents(t *testing.T) {
	r := newRig(t)
	broken := errors.New("broken disk")
	old := fsync
	fsync = func(*os.File) error { return broken }
	err := r.stage(viewA)
	fsync = old
	r.want(err, codes.Internal, "intent-write")
	if calls := r.host.Calls(); len(calls) != 0 {
		t.Fatalf("calls %v", calls)
	}
	r.ok(r.stage(viewA))
	name := filepath.Join(r.intents, volA.String()+".music-writer.json")
	raw, err := os.ReadFile(name)
	r.ok(err)
	open := func() error { _, err := NewNode(r.node.c); return err }
	r.ok(open())
	for _, bad := range []string{"", "{}", strings.Replace(string(raw), "music-writer", "music-state", 1), strings.Replace(string(raw), `"Format":1`, `"Format":2`, 1)} {
		r.ok(os.WriteFile(name, []byte(bad), 0o600))
		if open() == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	r.ok(os.WriteFile(name, raw, 0o600), os.Chmod(r.intents, 0o777))
	if open() == nil {
		t.Error("accepted a directory that others can write to")
	}
	r.ok(os.Chmod(r.intents, 0o700))
	// The stage of an earlier boot is not looked for.
	r.boot = boot2
	r.guest.Reboot()
	r.restart()
	r.host.Calls()
	r.ok(r.stage(viewB))
	if r.host.Current(volA) == nil {
		t.Fatal("the stage of the old boot was ended")
	}
	if r.node.look[viewA] {
		t.Fatal("the view of the old boot is looked at")
	}
}

// N5: an unmount waits for a running statfs, and none starts beside one.
func TestNodeStatfsAndUnmount(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.ok(r.stage(viewA))
		good, gate := r.node.statfs, make(chan struct{})
		r.node.statfs = func(p string) (unix.Statfs_t, error) { <-gate; return good(p) }
		_, err := r.stats(viewA, r.staging(viewA))
		r.want(err, codes.DeadlineExceeded, "statfs-running")
		r.want(r.unstage(viewA), codes.DeadlineExceeded, "statfs-running")
		time.AfterFunc(time.Second, func() { close(gate) })
		r.ok(r.unstage(viewA), r.stage(viewA))
		if !r.node.take(volA) {
			t.Fatal("volume is busy")
		}
		_, err = r.stats(viewA, r.staging(viewA))
		r.want(err, codes.Aborted, "call-running")
	})
}

func TestNodeRefusesPathsAndAttributesEarly(t *testing.T) {
	r := newRig(t)
	q := r.stageRequest(viewA)
	for _, path := range []string{"/a\nb", "/" + strings.Repeat("a", 4000)} {
		q.StagingTargetPath = path
		_, err := r.node.NodeStageVolume(t.Context(), q)
		r.want(err, codes.InvalidArgument, "staging-path")
	}
	q = r.stageRequest(viewA)
	q.VolumeContext = map[string]string{kubernetesPrefix + "serviceAccount.tokens": "x"}
	_, err := r.node.NodeStageVolume(t.Context(), q)
	r.want(err, codes.InvalidArgument, "volume-attribute-refused")
	if calls := r.host.Calls(); len(calls) != 0 {
		t.Fatalf("calls %v", calls)
	}
}

// A late Stage is given up when the daemon that had it is gone, not earlier.
func TestNodeGivesUpLateStage(t *testing.T) {
	r := newRig(t)
	r.host.Fail(csihostapi.OpStage, fakehost.Running)
	r.want(r.stage(viewA), codes.Unavailable, "host-unreachable")
	r.host.Transition()
	r.ok(r.unstage(viewA), r.stage(viewB))
	if !r.node.look[viewA] {
		t.Fatal("given up at an authority change of the same daemon")
	}
	r.host.Restart()
	r.ok(r.stage(viewB), r.stage(viewB))
	if len(r.node.late) != 0 || r.node.look[viewA] {
		t.Fatalf("still looked for: %v %v", r.node.late, r.node.look)
	}
	r.host.Deliver()
	if r.host.Current(volA) != nil {
		t.Fatal("the dead daemon staged")
	}
}

// N4: a Stage that was answered leaves nothing late, also for the next driver.
// Its stage is still looked for once: no record may exist.
func TestNodeAnsweredStageIsNotLate(t *testing.T) {
	r := newRig(t)
	r.guest.RefuseErr = refuse(nodemount.CodeRefused, "target-directory")
	r.want(r.stage(viewA), codes.Unavailable, "target-directory")
	r.restart()
	r.ok(r.stage(viewB), r.unstage(viewB))
	r.clean(viewA)
	r.ok(r.stage(viewB))
	if r.node.look[viewA] {
		t.Fatal("still looked for")
	}
	// If that cannot be written, the view counts as late, and the next Stage is
	// noted again.
	old, n := fsync, 0
	fsync = func(*os.File) error { // the note before the request is 1 and 2
		if n++; n == 4 {
			return errors.New("broken disk")
		}
		return nil
	}
	err := r.stage(viewA)
	fsync = old
	r.ok(err, r.unstage(viewA))
	r.host.Fail(csihostapi.OpStage, fakehost.Running)
	r.want(r.stage(viewA), codes.Unavailable, "host-unreachable")
	r.ok(r.unstage(viewA))
	r.restart()
	r.ok(r.stage(viewB))
	r.host.Deliver()
	r.ok(r.unstage(viewB))
	r.clean(viewA)
}

// N3: a view that the guest cannot clear does not stop the looks at others.
func TestNodeRefusedClearIsNoSilence(t *testing.T) {
	r := newRig(t)
	r.guest.RefuseErr = refuse(nodemount.CodeRefused, "target-directory")
	r.want(r.stage(viewA), codes.Unavailable, "target-directory")
	r.guest.Leaked = true
	r.node.lookAgain(t.Context(), csirecord.ID{})
	if len(r.node.silent) != 0 {
		t.Fatal("a refused Clear counts as an outage of the host")
	}
	r.guest.Leaked = false
	r.ok(r.unstage(viewB))
	r.clean(viewA)
}

// hostWith changes what one host answers.
type hostWith struct {
	Host
	status    func(view) error
	unstaging func()
}

func (h hostWith) Status(ctx context.Context, volume csirecord.ID, name string) (csihostapi.StatusResult, error) {
	if h.status != nil {
		if err := h.status(view{volume, name}); err != nil {
			return csihostapi.StatusResult{}, err
		}
	}
	return h.Host.Status(ctx, volume, name)
}

func (h hostWith) Unstage(ctx context.Context, q csihostapi.UnstageRequest) error {
	err := h.Host.Unstage(ctx, q)
	if h.unstaging != nil {
		h.unstaging()
	}
	return err
}

// N5: a view that the host refuses is looked for only if a Stage was asked.
func TestNodeLookAtRefusedView(t *testing.T) {
	r := newRig(t)
	refused, asked := false, 0
	r.node.c.Host = hostWith{Host: r.host, status: func(v view) error {
		if v == viewA && refused {
			asked++
			return &csihostapi.Error{Code: csihostapi.CodeDenied, Reason: csihostapi.ReasonViewNotAllowed}
		}
		return nil
	}}
	refused = true
	if err := r.unstage(viewA); err == nil {
		t.Fatal("unstaged")
	}
	r.ok(r.unstage(viewB))
	asked = 0
	r.ok(r.unstage(viewB))
	if asked != 0 {
		t.Fatal("a view that was never staged is looked for")
	}
	refused = false
	r.guest.RefuseErr = refuse(nodemount.CodeRefused, "target-directory")
	r.want(r.stage(viewA), codes.Unavailable, "target-directory")
	refused = true
	r.ok(r.unstage(viewB), r.unstage(viewB))
	refused = false
	r.ok(r.unstage(viewB))
	r.clean(viewA)
}

// After it ended an unrecorded stage, the driver asks for the authority again.
func TestNodeAuthorityAfterEnd(t *testing.T) {
	r := newRig(t)
	r.ok(r.stage(viewA))
	r.guest.UmountErr = refuse(nodemount.CodeInternal, "umount-busy")
	r.want(r.unstage(viewA), codes.Internal, "umount-busy")
	r.node.c.Host = hostWith{Host: r.host, unstaging: r.host.Transition}
	r.ok(r.stage(viewA))
}

// A mount record alone keeps kubelet interested.
func TestNodeRecordKeepsKubeletInterested(t *testing.T) {
	r := newRig(t)
	r.ok(r.stage(viewA))
	r.intents = t.TempDir()
	r.restart()
	r.filter = errors.New("no table")
	r.want(r.stage(viewA), codes.Unavailable, "guest-filter-missing")
}

// Both the intent and its name are synced before anything is asked.
func TestNodeIntentIsSynced(t *testing.T) {
	r := newRig(t)
	old := fsync
	defer func() { fsync = old }()
	var synced []string
	fsync = func(f *os.File) error {
		if len(r.host.Calls()) == 0 {
			synced = append(synced, f.Name())
		}
		return nil
	}
	r.ok(r.stage(viewA))
	if len(synced) < 2 || filepath.Dir(synced[0]) != r.intents || synced[1] != r.intents {
		t.Fatalf("synced %v", synced)
	}
}

// rb5: a host whose record store failed does not know whether it staged. After
// the daemon's restart the stage is there, and other views of the volume wait
// for its end.
func TestNodeFailedRecordsAreNoOutcome(t *testing.T) {
	other := view{volA, "music-state"}
	for name, restart := range map[string]bool{"same driver": false, "driver restart": true} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.host.FailRecords()
			r.want(r.stage(viewA), codes.Unavailable, "records-failed")
			r.ok(r.unstage(viewA)) // the failed store shows no stage
			r.ok(r.unstage(viewB)) // nor at the next contact
			if len(r.node.silent) != 0 {
				t.Fatal("the host answered")
			}
			if restart {
				r.restart()
				r.ok(r.unstage(viewB)) // its first look finds nothing either
			}
			r.host.Restart()
			if r.host.Current(volA) == nil {
				t.Fatal("the restarted daemon finds no stage")
			}
			r.ok(r.stage(other), r.unstage(other))
			r.clean(viewA)
		})
	}
}
