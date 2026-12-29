//go:build linux

package daemoncli

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// reviewHold keeps every connection of this process that has the port open past its
// Close, so that a daemon that stops looks like one whose power was cut: its peers
// get no FIN.
func reviewHold(t *testing.T, port int) (n int) {
	t.Helper()
	dir, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range dir {
		fd, _ := strconv.Atoi(e.Name())
		remote, err := syscall.Getpeername(fd)
		if err != nil {
			continue
		}
		local, err := syscall.Getsockname(fd)
		if err != nil {
			continue
		}
		at := func(a syscall.Sockaddr) (string, int) {
			if v, ok := a.(*syscall.SockaddrInet4); ok {
				return fmt.Sprint(v.Addr), v.Port
			}
			return "", 0
		}
		_, lp := at(local)
		_, rp := at(remote)
		if lp != port && rp != port {
			continue
		}
		d, err := syscall.Dup(fd)
		if err != nil {
			t.Fatal(err)
		}
		n++
		t.Cleanup(func() { _ = syscall.Close(d) })
	}
	return n
}

// C loses its power and is up again before A saw its session end. Is the return kept?
func TestReviewReturnBeforeAMissesC(t *testing.T) {
	x, m, o := restartLab(t)
	file := x.create(0, "file")
	n := reviewHold(t, x.configs[0].AllOriginPort)
	t.Logf("%d connections held", n)
	x.stopOne(2)
	a := x.serves[0].node.Replication()
	c := nodeOf(t, x.configs[2])
	if _, ok := a.SessionWith(c); !ok {
		t.Fatal("A saw the end: the model does not hold")
	}
	x.back(m, o, 8)
	t.Logf("C: %s", x.logs[2].String())
	x.await("A's word", func() bool { return strings.Contains(x.logs[0].String(), "node C is gone") })
	if waits, st := x.reviewWaits(file, 10*time.Second); waits || st != 0 {
		t.Errorf("C did not come back: waits=%v status=%d", waits, st)
	}
}
