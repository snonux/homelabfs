//go:build linux

package csiintegration

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// By default the command asks one host API, and that serves one volume: a second one
// is refused (docs/spec/CSI.md, "Multi-volume pods"). A driver that is started again
// with the APIs of both keeps the first volume as it is and serves the second.
func TestK05OneHostAPIPerDriver(t *testing.T) {
	l := newLab(t, "r0")
	l.volume("a", "r0")
	l.volume("b", "r0")
	w := l.workers["r0"]
	a, b := w.export("a"), w.export("b")
	w.startDriver() // with the host API of a
	a.up("pod-1")
	l.wantError(b.stage(), codes.NotFound, "view-not-allowed")
	b.wantClaim("", 0)
	l.step("the second volume is NOT_FOUND (view-not-allowed) and nothing was claimed")
	before := a.generations()
	w.stopDriver(syscall.SIGTERM)
	w.startDriverForAll()
	b.up("pod-1")
	a.wantSame(before)
	l.step("the same state directory with both APIs: a is the same, and the pod has both volumes")
	b.down("pod-1")
	a.down("pod-1")
	l.end()
}

// Each API is checked against its own credentials and the guest's filter, and a
// volume that no API is named for is not guessed.
func TestK05EachAPIIsChecked(t *testing.T) {
	l := newLab(t, "r0")
	l.volume("a", "r0")
	l.volume("b", "r0")
	l.volume("c", "r0")
	w := l.workers["r0"]
	a, b, c := w.export("a"), w.export("b"), w.export("c")
	w.exports = []*export{a, b} // the driver is not told of c
	w.startDriverForAll()
	l.wantError(c.stage(), codes.NotFound, "view-not-allowed")
	c.wantClaim("", 0)
	l.step("a volume without an API is NOT_FOUND, though its API is there and would serve it")

	w.stopDriver(syscall.SIGTERM)
	ca := w.path("credentials", b.volume.String(), "host-ca.crt")
	other, err := os.ReadFile(newPKI(t, l.path("other-pki")).ca)
	must(t, err)
	must(t, os.WriteFile(ca, other, 0o600))
	w.startNode("--host-apis=" + a.volume.String() + "=" + a.address() + "," + b.volume.String() + "=" + b.address())
	a.up("pod-1")
	l.wantError(b.stage(), codes.Unavailable, "host-unreachable")
	b.wantClaim("", 0)
	l.step("b's API is not trusted by b's own CA file, and a's file does not take its place")

	w.stopDriver(syscall.SIGTERM)
	w.startDriverForAll() // which writes the good file again
	must(t, w.ns.run("", "/usr/sbin/nft", "delete", "table", "inet", "homelabfs_csi"))
	l.wantError(b.stage(), codes.FailedPrecondition, "guest-filter-missing")
	l.wantError(a.publish("pod-2"), codes.FailedPrecondition, "guest-filter-missing")
	b.wantClaim("", 0)
	must(t, w.ns.run(filterRules(t, w.guest.String(), w.host.String()), "/usr/sbin/nft", "-f", "-"))
	b.up("pod-1")
	l.step("without the guest's filter rules neither volume gets a new mount; with them b does")
	b.down("pod-1")
	a.down("pod-1")
	w.exports = []*export{a, b, c}
	l.end()
}

// The API of one volume does not answer: packets to it are dropped. The other volume
// goes through its whole life meanwhile, and the first one is ended afterwards.
func TestK05SilentAPIStopsNoOther(t *testing.T) {
	l := newLab(t, "r0")
	l.volume("a", "r0")
	l.volume("b", "r0")
	w := l.workers["r0"]
	a, b := w.export("a"), w.export("b")
	w.startDriverForAll()
	a.up("pod-1")
	mend := l.cut(a.api)
	stop, calls := make(chan struct{}), make(chan []error, 1)
	go func() { // kubelet repeats it all the time
		var answers []error
		for {
			answers = append(answers, a.unpublish("pod-1"))
			select {
			case <-stop:
				calls <- answers
				return
			case <-time.After(100 * time.Millisecond):
			}
		}
	}()
	start := time.Now()
	b.up("pod-1")
	must(t, save(filepath.Join(b.target("pod-1"), "data"), "b\n"))
	b.down("pod-1")
	took := time.Since(start)
	if took > 30*time.Second { // one look of 5 s, and a slow umount
		t.Fatalf("the life of the other volume took %s", took)
	}
	close(stop)
	answers := <-calls
	for _, err := range answers {
		if c := status.Code(err); c != codes.Unavailable && c != codes.DeadlineExceeded && c != codes.Aborted {
			t.Fatal("the silent API's volume: ", err)
		}
	}
	if len(l.mountsAt(a.target("pod-1"))) != 1 {
		t.Fatal("something was unmounted without the host's answer")
	}
	l.step("a's API is silent: b was staged, published, written, unpublished and unstaged in %.1f s; all %d calls for a were refused and its mount stays", took.Seconds(), len(answers))
	mend()
	a.down("pod-1")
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
	w.startDriverForAll()
	a.up("pod-1")
	ready := a.generations()
	for range 2 {
		l.wantError(b.stage(), codes.Unavailable, "not-ready")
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
	l.wantFile(filepath.Join(b.target("pod-1"), "data"), "b\n")
	l.step("b became ready: both volumes are published, a is still the same")
	b.killDaemon()
	b.down("pod-1")
	b.wantClaim("", 0)
	a.wantSame(ready)
	l.wantFile(filepath.Join(a.target("pod-1"), "data"), "a\n")
	l.step("b's daemon is killed: b is unpublished and unstaged by its supervisor's API, a goes on")
	b.hangup()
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
	r0.startDriverForAll()
	r1.startDriverForAll()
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
	r1.startDriverForAll()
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
