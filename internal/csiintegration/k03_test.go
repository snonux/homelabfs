//go:build linux

package csiintegration

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"google.golang.org/grpc/codes"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
)

// wantRefusal checks the host API's own answer.
func (l *lab) wantRefusal(what string, err error, reason string) {
	l.t.Helper()
	var e *csihostapi.Error
	if !errors.As(err, &e) || e.Reason != reason {
		l.t.Fatalf("%s: %v, want %s", what, err, reason)
	}
}

// Each call twice, a second pod, and a second identity for a target in use.
func TestK03RepeatedCalls(t *testing.T) {
	l := newLab(t, "r0")
	l.volume("a", "r0")
	w := l.workers["r0"]
	a := w.export("a")
	w.startDriver()
	a.up("pod-1")
	one := a.generations()
	must(t, a.stage())
	must(t, a.publish("pod-1"))
	a.wantSame(one)
	l.step("stage and publish repeated: the same generations and mounts")

	must(t, a.publish("pod-2"))
	two := a.generations()
	if two.stage != one.stage || two.pods["pod-1"] != one.pods["pod-1"] || two.pods["pod-2"] <= one.pods["pod-1"] {
		t.Fatalf("%+v after %+v", two, one)
	}
	other := a.publication(two, "pod-1")
	other.Pod = "pod-3"
	var g csihostapi.PublishResult
	l.wantRefusal("another pod at a target in use", a.ask(csihostapi.OpPublish, other, &g), "target-busy")
	a.wantSame(two)
	l.step("a second pod has its own generation; another identity for its target is refused")

	if err := a.unstage(); err == nil {
		t.Fatal("unstaged under two pods")
	}
	a.wantSame(two) // at the host too: the stage is not retired
	if n := len(l.mountsAt(a.target("pod-1"))) + len(l.mountsAt(a.target("pod-2"))); n != 2 {
		t.Fatalf("%d of 2 pods have their mount", n)
	}
	l.step("unstage under running pods fails and changes nothing for them")
	for range 2 {
		a.works("unpublish", func() error { return a.unpublish("pod-1") })
	}
	must(t, save(filepath.Join(a.target("pod-2"), "data"), "still\n"))
	a.works("unpublish", func() error { return a.unpublish("pod-2") })
	for range 2 {
		a.works("unstage", a.unstage)
	}
	a.wantClaim("", 0)
	l.step("unpublish and unstage repeated: they succeed")
	l.end()
}

// publication is the request that made a pod's publication, under the authority
// of now.
func (e *export) publication(g generations, pod string) csirecord.PublishRequest {
	e.w.l.t.Helper()
	return csirecord.PublishRequest{StageRef: e.ref(g), Pod: pod, Target: e.target(pod), Mode: csirecord.SingleNodeWriter, Authority: e.ready().Authority}
}

func (e *export) ref(g generations) csirecord.StageRef {
	return csirecord.StageRef{Volume: e.volume, View: viewName, Boot: e.w.l.boot, Stage: g.stage}
}

// A mount that nobody answers outlives the call and the driver. The next driver
// joins it, so there is one mount. Meanwhile no second call works on the volume.
func TestK03InterruptedStage(t *testing.T) {
	l := newLab(t, "r0")
	l.volume("a", "r0")
	w := l.workers["r0"]
	a := w.export("a")
	w.startDriver()
	mend := l.cut(a.port)
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	first := make(chan error, 1)
	go func() { first <- a.stageIn(ctx) }()
	l.until("the stage is recorded", func() error {
		if st, err := a.status(); err != nil || st.Stage == nil {
			return fmt.Errorf("%+v, %v", st, err)
		}
		return nil
	})
	// UNAVAILABLE for a stage: after any other code kubelet would forget the device.
	l.wantError(a.stage(), codes.Unavailable, "call-running")
	l.wantError(a.unstage(), codes.Aborted, "call-running")
	l.wantError(<-first, codes.DeadlineExceeded, "")
	st, err := a.status()
	must(t, err)
	l.step("the export does not answer: a second call is refused as call-running, then the first is DEADLINE_EXCEEDED")

	w.stopDriver(syscall.SIGKILL)
	w.startDriver()
	mend()
	a.works("stage", a.stage)
	if g := a.generations(); g.stage != st.Stage.Generation {
		t.Fatalf("stage %d, the interrupted call had %d", g.stage, st.Stage.Generation)
	}
	if n := len(nfsMounts(t)); n != 1 {
		t.Fatalf("%d NFS mounts", n)
	}
	l.step("a new driver finished the interrupted stage: one mount, the same generation")
	a.works("publish", func() error { return a.publish("pod-1") })
	a.down("pod-1")
	l.end()
}

// Requests of an ended stage arrive late, under the old authority and under the
// one of now. None touches the stage that is current.
func TestK03StaleCalls(t *testing.T) {
	l := newLab(t, "r0")
	l.volume("a", "r0")
	w := l.workers["r0"]
	a := w.export("a")
	w.startDriver()
	a.up("pod-1")
	old := a.generations()
	oldPod := csihostapi.UnpublishRequest{PublishRequest: a.publication(old, "pod-1"), Publication: old.pods["pod-1"]}
	oldStage := csihostapi.UnstageRequest{StageRef: a.ref(old), Authority: oldPod.Authority}
	a.down("pod-1")
	a.up("pod-1")
	now := a.generations()
	if now.stage <= old.stage || now.pods["pod-1"] <= old.pods["pod-1"] {
		t.Fatalf("%+v after %+v", now, old)
	}
	l.step("the same pod again: a new stage and publication")

	none := &csihostapi.Empty{}
	for _, authority := range []csirecord.Authority{oldPod.Authority, a.ready().Authority} {
		oldPod.Authority, oldStage.Authority = authority, authority
		// An ended generation is a success whatever the authority; anything else
		// must be a refusal.
		for what, err := range map[string]error{"Unpublish": a.ask(csihostapi.OpUnpublish, oldPod, none), "Unstage": a.ask(csihostapi.OpUnstage, oldStage, none)} {
			if err != nil {
				l.wantRefusal("a late "+what, err, "stale-authority")
			}
			t.Logf("late %s: %v", what, err)
		}
		a.wantSame(now)
	}
	l.step("late Unpublish and Unstage of the ended stage: the current one stays")

	before := a.ready().Authority
	a.hangup()
	l.wantRefusal("the current stage under the authority before the restart",
		a.ask(csihostapi.OpUnstage, csihostapi.UnstageRequest{StageRef: a.ref(now), Authority: before}, none), "stale-authority")
	publish := a.publication(now, "pod-2")
	publish.Authority = before
	l.wantRefusal("a publish under it", a.ask(csihostapi.OpPublish, publish, &csihostapi.PublishResult{}), "stale-authority")
	a.wantSame(now)
	must(t, save(filepath.Join(a.target("pod-1"), "data"), "now\n"))
	l.step("requests from before a daemon restart are refused as stale-authority")
	a.down("pod-1")
	l.end()
}
