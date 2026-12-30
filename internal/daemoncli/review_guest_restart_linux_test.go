//go:build linux

package daemoncli

// Independent review of 29d83b6fc: two guests at A and at C while C goes and comes back.

import (
	"encoding/binary"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func guestGuarded(root []byte, name string) []byte {
	return append(be32(opaque(opaque(nil, root), []byte(name)), 1), make([]byte, 6*4)...)
}

// guestRepeat sends one CREATE under xid from a guest, each time on a new connection, until
// daemon m answers it.
func (x *labMounts) guestRepeat(from string, m int, xid uint32, name string) (status uint32, sent int) {
	for sent = 1; sent < 4000; sent++ {
		c := x.dialFrom(from, m)
		c.xid = xid - 1
		body, err := c.call(100003, 3, 8, guestGuarded(x.root, name))
		_ = c.conn.Close()
		if err == nil && len(body) >= 4 {
			return binary.BigEndian.Uint32(body), sent
		}
		time.Sleep(10 * time.Millisecond)
	}
	return 1 << 31, sent
}

func TestReviewGuestTwoGuestsAcrossTheReturnOfC(t *testing.T) {
	x, m, o := restartLab(t, func(c *Config) { c.AllOriginNFSLabSecondClient = "127.0.0.2" })
	_ = x.rpc[0].conn.Close()
	_ = x.rpc[2].conn.Close()
	const one, two, exists = "127.0.0.1", "127.0.0.2", 17
	want := func(what, from string, m int, xid uint32, name string, status uint32) {
		t.Helper()
		if st, _ := x.guestRepeat(from, m, xid, name); st != status {
			t.Fatalf("%s: %s at %d under %d: %d, not %d", what, from, m, xid, st, status)
		}
	}
	want("first", two, 0, 900, "x", 0)
	want("first", one, 0, 900, "x", exists)
	want("first", one, 2, 901, "y", 0)
	want("first", two, 2, 901, "y", exists)
	want("repeat", one, 0, 900, "x", exists)
	want("repeat", two, 0, 900, "x", 0)
	want("repeat", one, 2, 901, "y", 0)
	want("repeat", two, 2, 901, "y", exists)

	x.stopOne(2)
	x.await("A's word", func() bool { return strings.Contains(x.logs[0].String(), "node C is gone") })
	want("while C is away", two, 0, 900, "x", 0) // A kept it
	var wg sync.WaitGroup
	got := [2]uint32{}
	for i, from := range []string{one, two} {
		wg.Go(func() { got[i], _ = x.guestRepeat(from, 0, 950, "z") }) // both wait at A for C
	}
	x.back(m, o, 8)
	x.await("C's return", x.allReady)
	wg.Wait()
	if got != [2]uint32{0, exists} && got != [2]uint32{exists, 0} {
		t.Fatalf("both guests waited for C: %v", got)
	}
	want("after C's return", two, 0, 900, "x", 0)
	want("after C's return", one, 0, 900, "x", exists)
	want("after C's return", one, 0, 950, "z", got[0])
	want("after C's return", two, 0, 950, "z", got[1])
	want("at the new C", two, 2, 902, "w", 0)
}

// Each guest makes files of its own at A while the session with C is cut, or while C stops
// cleanly. A file that a guest is told to exist although only that guest makes it is a call that
// ran twice. After a clean stop that can happen, as before this change: the answer of a call that
// ends while C closes is dropped, and C's new launch does not know it (docs/design/Lab-mount.md,
// "Node C comes back", Limits). A cut never does it: A tells the guest IO, for good.
func TestReviewGuestCallsUnderWayWhenCGoes(t *testing.T) {
	for _, clean := range []bool{false, true} {
		for round := range 3 {
			t.Run(fmt.Sprintf("clean=%v/%d", clean, round), func(t *testing.T) {
				guestsWhileCGoes(t, clean, time.Duration(60+35*round)*time.Millisecond)
			})
		}
	}
}

func guestsWhileCGoes(t *testing.T, clean bool, after time.Duration) {
	x, m, o := restartLab(t, func(c *Config) { c.AllOriginNFSLabSecondClient = "127.0.0.2" })
	_ = x.rpc[0].conn.Close()
	_ = x.rpc[2].conn.Close()
	var mu sync.Mutex
	counts := map[uint32]int{}
	var wg sync.WaitGroup
	for g, from := range []string{"127.0.0.1", "127.0.0.2"} {
		wg.Go(func() {
			for n := range 16 { // the volume has room for some 40
				name := fmt.Sprintf("g%d-%d", g, n)
				st, sent := x.guestRepeat(from, 0, 1000+uint32(n), name)
				if again, _ := x.guestRepeat(from, 0, 1000+uint32(n), name); again != st {
					t.Errorf("%s: %d, then %d", name, st, again)
				}
				if st != 0 && st != 5 && (!clean || st != 17) {
					t.Errorf("%s: status %d after %d sends", name, st, sent)
				}
				mu.Lock()
				counts[st]++
				mu.Unlock()
			}
		})
	}
	time.Sleep(after)
	if !clean {
		r := x.serves[0].node.Replication()
		session, ok := r.SessionWith(x.serves[2].node.Identity().Node)
		if !ok {
			t.Fatal("no session")
		}
		r.CloseSession(session)
		x.await("C's word", func() bool { return strings.Contains(x.logs[2].String(), "The run can go on") })
	}
	x.stopOne(2)
	x.back(m, o, 8)
	x.await("C's return", x.allReady)
	wg.Wait()
	t.Logf("answers by status: %v", counts)
}
