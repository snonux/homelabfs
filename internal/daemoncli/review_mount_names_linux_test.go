//go:build linux

package daemoncli

import (
	"encoding/binary"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// SYMLINK, LINK, SETATTR and REMOVE over a takeover, while a client of A is in the middle of a change too. What
// the client of A was told is there behind it, and no call at C gets an error.
func TestReviewMountOtherChangesOverATakeover(t *testing.T) {
	var mute, deaf atomic.Bool
	l := newMountLab(t, false, &mute, &deaf)
	one, two := l.mountAt(2, "one"), l.mountAt(2, "two")
	l.mountAt(0, "a") // so that it serves
	ofA := dialRPC(t, l.configs[0].AllOriginNFSLabListen)
	rootA := ofA.mountRoot(t)
	none := make([]byte, 24)
	var told []string
	var clients, clientA sync.WaitGroup
	var countA atomic.Int64
	clientA.Go(func() {
		for n := 0; ; n++ {
			name := fmt.Sprint("a-", n)
			_ = ofA.conn.SetDeadline(time.Now().Add(30 * time.Minute))
			body, err := ofA.call(100003, 3, 9, append(dirop(rootA, name), none...))
			if err != nil || len(body) < 4 || binary.BigEndian.Uint32(body) != 0 {
				t.Logf("the client of A ends after %d: %v %x", n, err, body[:min(len(body), 4)])
				return
			}
			told = append(told, name)
			countA.Add(1)
			time.Sleep(200 * time.Millisecond) // the volume is small, and removed names keep space
			if n > 12 {                        // the volume is small
				if body, err := ofA.call(100003, 3, 13, dirop(rootA, told[0])); err != nil || len(body) < 4 || binary.BigEndian.Uint32(body) != 0 {
					t.Logf("the client of A ends in a RMDIR: %v %x", err, body[:min(len(body), 4)])
					told = told[1:]
					return
				}
				told = told[1:]
			}
		}
	})
	stop := make(chan struct{})
	for _, c := range []*mountClient{one, two} {
		clients.Go(func() {
			for n := 0; ; n++ {
				select {
				case <-stop:
					return
				default:
				}
				f, s, h := fmt.Sprintf("x-%s-%d", c.name, n), fmt.Sprintf("s-%s-%d", c.name, n), fmt.Sprintf("h-%s-%d", c.name, n)
				body := c.ask("CREATE", 8, append(be32(dirop(c.root, f), 1), none...))
				if len(body) < 44 {
					return
				}
				fh := body[8:44]
				set := be32(be32(opaque(nil, fh), 1), 0o640)
				set = append(set, none...)
				if c.ask("SETATTR", 2, set) == nil ||
					c.ask("SYMLINK", 10, opaque(append(dirop(c.root, s), none...), []byte("to "+f))) == nil ||
					c.ask("LINK", 15, append(opaque(nil, fh), dirop(c.root, h)...)) == nil ||
					c.ask("REMOVE", 12, dirop(c.root, f)) == nil || c.ask("REMOVE", 12, dirop(c.root, s)) == nil || c.ask("REMOVE", 12, dirop(c.root, h)) == nil {
					return
				}
				c.mu.Lock()
				c.done++
				c.mu.Unlock()
				time.Sleep(300 * time.Millisecond)
			}
		})
	}
	l.p.await("changes of all clients", func() bool { return countA.Load() > 2 && one.count() > 1 && two.count() > 1 })
	mute.Store(true)
	l.p.await("C sees that A is gone", func() bool { return strings.Contains(l.logs[2].String(), "no session with a leading node") })
	deaf.Store(true)
	before := one.count() + two.count()
	l.stopOne(0)
	clientA.Wait()
	attempt := l.begins(2)
	l.approves(l.waitsForAPerson(), attempt)
	if c := l.isOver(); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	l.p.await("changes behind the takeover", func() bool { return one.count()+two.count() > before+4 })
	close(stop)
	clients.Wait()
	t.Logf("one %d rounds, waits %d, held %d; two %d, %d, %d; A was told %d", one.done, one.waits, one.held, two.done, two.waits, two.held, len(told))
	for _, name := range told {
		two.rpc.lookup(t, two.root, name)
	}
}
