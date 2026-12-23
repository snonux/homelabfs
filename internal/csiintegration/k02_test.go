//go:build linux

package csiintegration

import (
	"errors"
	"path/filepath"
	"syscall"
	"testing"

	"google.golang.org/grpc/codes"

	"git.buetow.org/homelabfs/internal/csihostapi"
)

// The volume stays with a worker that is gone: neither its silence nor a request for
// a fence moves it. Only its own normal unstage does.
func TestK02ClaimStaysBlocked(t *testing.T) {
	l := newLab(t, "r0", "r1")
	l.volume("a", "r0", "r1")
	x, y := l.workers["r0"].export("a"), l.workers["r1"].export("a")
	x.w.startDriver()
	y.w.startDriver()
	x.up("pod-1")
	s := x.generations().stage
	blocked := func(when string) {
		t.Helper()
		l.wantError(y.stage(), codes.Unavailable, "claim-held")
		y.wantClaim("r0", s)
		if left := l.mountsAt(y.staging()); len(left) != 0 {
			t.Fatalf("mounted at r1: %+v", left)
		}
		l.step("r1 is UNAVAILABLE (claim-held) %s", when)
	}
	blocked("while r0 has the volume")
	y.wantNoExclusion("r0", s)

	x.w.stopDriver(syscall.SIGKILL)
	x.killDaemon()
	blocked("with r0's driver and daemon killed")
	x.sup.signal(syscall.SIGKILL)
	_ = x.sup.wait()
	blocked("with nothing of r0 left but its mount")
	y.wantNoExclusion("r0", s)
	if n := len(l.mountsAt(x.target("pod-1"))); n != 1 {
		t.Fatalf("r0 has %d mounts for the pod, so this showed nothing", n)
	}

	x.supervise()
	x.wantState("serving", 0)
	x.ready()
	x.w.startDriver()
	x.down("pod-1")
	y.up("pod-2")
	y.wantClaim("r1", y.generations().stage)
	must(t, save(filepath.Join(y.target("pod-2"), "data"), "r1\n"))
	l.step("after r0's normal unstage r1 has the volume")
	l.wantError(x.stage(), codes.Unavailable, "claim-held")
	y.down("pod-2")
	l.end()
}

// wantNoExclusion asks this host to exclude the other worker, which no host can.
func (e *export) wantNoExclusion(worker string, stage uint64) {
	e.w.l.t.Helper()
	q := csihostapi.ExclusionRequest{Volume: e.volume, View: viewName, Worker: worker, Stage: stage}
	var r csihostapi.ExclusionResult
	err := e.ask(csihostapi.OpRequestExclusion, q, &r)
	var refusal *csihostapi.Error
	if !errors.As(err, &refusal) || refusal.Code != csihostapi.CodeRefused || refusal.Reason != "exclusion-unavailable" {
		e.w.l.t.Fatalf("RequestExclusion: %v, want refused exclusion-unavailable", err)
	}
	must(e.w.l.t, e.ask(csihostapi.OpExclusionStatus, q, &r))
	if r.State != csihostapi.ExclusionNone {
		e.w.l.t.Fatalf("ExclusionStatus %+v", r)
	}
	e.w.l.step("RequestExclusion is refused, ExclusionStatus is none")
}
