//go:build linux

package daemoncli

import (
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
)

// waits reports whether A's client only waits (its connection is dropped) for d.
func (x *labMounts) reviewWaits(file []byte, d time.Duration) (bool, uint32) {
	x.t.Helper()
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		x.rpc[0] = dialRPC(x.t, x.configs[0].AllOriginNFSLabListen)
		body, err := x.rpc[0].call(100003, 3, 1, opaque(nil, file))
		if err == nil && len(body) >= 4 {
			return false, uint32(body[0])<<24 | uint32(body[1])<<16 | uint32(body[2])<<8 | uint32(body[3])
		}
	}
	return true, 0
}

// C's second launch dies before A bound to it. A had taken it, so A's clients wait for a
// third one, past the limit of the return, and that one serves.
func TestReviewSecondLaunchEndsBeforeItServes(t *testing.T) {
	x, m, o := restartLab(t)
	file := x.create(0, "file")
	x.stopOne(2)
	x.await("A's word", func() bool { return strings.Contains(x.logs[0].String(), "node C is gone") })
	x.back(m, o, 8)
	x.stopOne(2) // at once: the restart pass is over when back returns
	if waits, st := x.reviewWaits(file, 7*o.timeout); !waits {
		t.Errorf("waits=%v status=%d", waits, st)
	}
	x.back(m, o, 9)
	x.goesOn(file, "")
}

// B is away when C comes back.
func TestReviewReturnWithoutB(t *testing.T) {
	x, m, o := restartLab(t)
	file := x.create(0, "file")
	if st := x.write(0, file, "kept"); st != 0 {
		t.Fatal(st)
	}
	x.stopOne(1)
	a := x.serves[0].node.Replication()
	x.await("B gone", func() bool { _, ok := a.SessionWith(x.auth.OwnerPartner.Node); return !ok })
	x.stopOne(2)
	x.await("A's word", func() bool { return strings.Contains(x.logs[0].String(), "node C is gone") })
	x.back(m, o, 8)
	x.again("A's client", func() bool { got, ok := x.tryRead(0, file); return ok && got == "kept" })
}

// Refused calls of every kind, then a return.
func TestReviewReturnAfterRefusedCalls(t *testing.T) {
	x, m, o := restartLab(t)
	file := x.create(0, "file")
	x.write(0, file, "kept")
	name := func(n string) []byte { return opaque(opaque(nil, x.root), []byte(n)) }
	sts := map[string]uint32{}
	sts["remove missing"], _ = x.nfs(0, 12, name("none"))
	sts["rmdir a file"], _ = x.nfs(0, 13, name("file"))
	sts["mkdir"], _ = x.nfs(0, 9, append(name("dir"), make([]byte, 6*4)...))
	sts["mkdir again"], _ = x.nfs(2, 9, append(name("dir"), make([]byte, 6*4)...))
	sts["rename missing"], _ = x.nfs(2, 14, append(name("none"), name("x")...))
	sts["rename"], _ = x.nfs(2, 14, append(name("file"), name("kept")...))
	sts["rename on dir"], _ = x.nfs(2, 14, append(name("kept"), name("dir")...))
	args := be32(be32(be32(be32(opaque(nil, file), 0xffffffff), 0), 4), 2)
	sts["write far"], _ = x.nfs(0, 7, opaque(args, []byte("far!")))
	x.create(0, "gone")
	sts["remove"], _ = x.nfs(0, 12, name("gone"))
	t.Log(sts)
	x.stopOne(2)
	x.await("A's word", func() bool { return strings.Contains(x.logs[0].String(), "node C is gone") })
	x.back(m, o, 8)
	x.again("A's client", func() bool { got, ok := x.tryRead(0, file); return ok && got == "kept" })
	if st, _ := x.nfs(0, 3, name("gone")); st != 2 {
		t.Fatalf("LOOKUP of a removed name: %d", st)
	}
}

// The volume is full, C comes back, and a sync still works.
func TestReviewReturnWhenFull(t *testing.T) {
	if proofRace { // C's start took 7 s on a loaded machine, and behind the 4 s of the lab A gives up
		testOrderedOptions = func(_ int, o *serveOptions) { o.timeout = defaultServeOptions.timeout }
		t.Cleanup(func() { testOrderedOptions = nil })
	}
	x, m, o := restartLab(t)
	if proofRace {
		o.timeout, x.limit = defaultServeOptions.timeout, 2*time.Minute
	}
	file := x.create(0, "file")
	st := uint32(0)
	n := 0
	for ; st == 0 && n < 100; n++ {
		st = x.write(0, file, "data"+itoa(n))
	}
	t.Logf("%d writes, then %d", n, st)
	x.stopOne(2)
	x.await("A's word", func() bool { return strings.Contains(x.logs[0].String(), "node C is gone") })
	began := time.Now()
	x.back(m, o, 8)
	t.Logf("the start with its restart pass took %v on memory disks, A's limit is %v here and %v by default", time.Since(began), o.timeout, defaultServeOptions.timeout)
	want := "data" + itoa(n-2)
	x.again("A's client", func() bool { got, ok := x.tryRead(0, file); return ok && got == want })
	if st := x.write(0, file, "more"); st != 28 {
		t.Fatalf("WRITE when full: %d", st)
	}
	x.rpc[0].commit(t, file)
	if st, got := x.read(0, file); st != 0 || got != want {
		t.Fatalf("%d %q", st, got)
	}
}

// Another program has a port that C's second launch needs. That start is refused
// and costs nothing.
func TestReviewReturnWithATakenPort(t *testing.T) {
	x, m, o := restartLab(t)
	file := x.create(0, "file")
	x.stopOne(2)
	x.await("A's word", func() bool { return strings.Contains(x.logs[0].String(), "node C is gone") })
	c := x.serves[2]
	ordered, err := c.restartAddress(nodeOf(t, x.configs[2]))
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := loadConfig(t.Context(), configName(x.configs[2]))
	if err != nil {
		t.Fatal(err)
	}
	for _, at := range []string{ordered.String(), net.JoinHostPort(ordered.Addr().String(), itoa(int(c.port))), x.configs[2].AllOriginNFSLabListen} {
		taken, err := net.Listen("tcp4", at)
		if err != nil {
			t.Fatal(err)
		}
		d := orderedConnection(t, m, coord.Daemon)
		o := o
		o.grants, o.activations, o.restart = d, d, true
		o.replicaBoot = func() string { return strings.Repeat("0", 31) + "8" }
		s, err := startReplicationServe(t.Context(), loaded, slog.New(slog.DiscardHandler), o)
		_ = taken.Close()
		if s != nil || err == nil || !strings.Contains(err.Error(), "cannot listen") {
			t.Fatalf("%s taken: %v", at, err)
		}
	}
	x.back(m, o, 8)
	x.again("A's client", func() bool { _, ok := x.tryRead(0, file); return ok })
}
