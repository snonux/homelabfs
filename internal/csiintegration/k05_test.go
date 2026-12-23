//go:build linux

package csiintegration

import (
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
)

// The command as it is asks one host API, and that serves one volume. A pod with
// two volumes needs two, so today it cannot start (docs/spec/CSI.md, "Multi-volume
// pods"). The other K05 cases use the routed driver of this package.
func TestK05OneHostAPIPerDriver(t *testing.T) {
	l := newLab(t, "r0")
	l.volume("a", "r0")
	l.volume("b", "r0")
	w := l.workers["r0"]
	a, b := w.export("a"), w.export("b")
	w.startDriver() // with the host API of a
	a.works("stage a", a.stage)
	l.wantError(b.stage(), codes.NotFound, "view-not-allowed")
	b.wantClaim("", 0)
	l.step("the second volume is NOT_FOUND (view-not-allowed) and nothing was claimed")
	a.down()
	l.end()
}

// One of a pod's volumes is not ready: the other is published, the pod waits, and
// then only the missing one is made.
func TestK05UnevenReadiness(t *testing.T) {
	l := newLab(t, "r0")
	l.volume("a", "r0")
	l.volume("b", "r0")
	w := l.workers["r0"]
	a, b := w.export("a"), w.export("b")
	b.killDaemon()
	w.startRoutedDriver()
	a.up("pod-1")
	ready := a.generations()
	for range 2 {
		l.wantError(b.stage(), codes.Unavailable, "")
	}
	l.wantError(b.publish("pod-1"), codes.Unavailable, "")
	if n := len(l.mountsAt(b.staging())) + len(l.mountsAt(b.target("pod-1"))); n != 0 {
		t.Fatalf("%d mounts of the volume that is not ready", n)
	}
	a.wantSame(ready)
	must(t, save(filepath.Join(a.target("pod-1"), "data"), "a\n"))
	l.step("b is not ready: UNAVAILABLE and no mount, so no container starts; a is not touched")
	b.hangup()
	b.up("pod-1")
	must(t, save(filepath.Join(b.target("pod-1"), "data"), "b\n"))
	a.wantSame(ready)
	l.wantFile(filepath.Join(a.target("pod-1"), "data"), "a\n")
	l.step("b became ready: both volumes are published, a is still the same")
	b.down("pod-1")
	a.down("pod-1")
	l.end()
}

// Two pods on two workers need the same two volumes and each has one. Every call
// ends, no claim moves, and the end of one pod lets the other start.
func TestK05ClaimsWaitOnEachOther(t *testing.T) {
	l := newLab(t, "r0", "r1")
	l.volume("a", "r0", "r1")
	l.volume("b", "r0", "r1")
	r0, r1 := l.workers["r0"], l.workers["r1"]
	r0.startRoutedDriver()
	r1.startRoutedDriver()
	r0.export("a").up("pod-0")
	r1.export("b").up("pod-1")
	s0, s1 := r0.export("a").generations(), r1.export("b").generations()
	for range 3 {
		start := time.Now()
		l.wantError(r0.export("b").stage(), codes.Unavailable, "claim-held")
		l.wantError(r1.export("a").stage(), codes.Unavailable, "claim-held")
		if took := time.Since(start); took > 20*time.Second {
			t.Fatalf("two calls took %s", took)
		}
	}
	r1.export("a").wantClaim("r0", s0.stage)
	r0.export("b").wantClaim("r1", s1.stage)
	r0.export("a").wantSame(s0)
	r1.export("b").wantSame(s1)
	l.step("each worker holds one volume and is UNAVAILABLE for the other; nothing moves")

	r1.stopDriver(syscall.SIGTERM) // not even a driver restart changes it
	r1.startRoutedDriver()
	l.wantError(r1.export("a").stage(), codes.Unavailable, "claim-held")
	r1.export("b").down("pod-1") // pod-1 is deleted
	r0.export("b").up("pod-0")
	r0.export("a").wantSame(s0)
	r1.export("b").wantClaim("r0", r0.export("b").generations().stage)
	l.step("pod-1 was deleted: pod-0 has both volumes")
	r0.export("b").down("pod-0")
	r0.export("a").down("pod-0")
	l.end()
}
