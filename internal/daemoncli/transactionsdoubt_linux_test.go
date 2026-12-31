//go:build linux

package daemoncli

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/transport"
)

// C did a change and is cut off before A's word that it is published, so its client has no answer. A and B go on behind more than one start, and trim
// their journals below it. Then C is back: its client is told what became of that one change, and it was done once.
func TestAnAnswerInDoubtBehindAStart(t *testing.T) {
	met := 0
	for n := 0; n < 6 && met == 0 && !t.Failed(); n++ {
		t.Run(itoa(n), func(t *testing.T) {
			if answerInDoubt(t, n) {
				met++
			}
		})
	}
	if met == 0 && !t.Failed() {
		t.Error("no answer was in doubt")
	}
}

// answerInDoubt says whether the cut left an answer in doubt with the volume going on.
func answerInDoubt(t *testing.T, n int) bool {
	mark := filepath.Join(t.TempDir(), "cut")
	o := txnServeOptions()
	trimsSoon(&o)
	var over atomic.Bool
	next := 0
	o.network = func(_ Config, below transport.Network) transport.Network {
		if next++; next == 3 { // they start in order
			return lateNet{cutNet{below, mark}, mark, &over}
		}
		return below
	}
	x, s := mountTransactions(t, o)
	x.create(2, "a")
	had := x.lastResult(2)
	status := make(chan uint32, 1)
	go func() {
		args := append(opaque(opaque(nil, x.root), []byte("dir")), make([]byte, 6*4)...)
		st, _ := x.nfs(2, 9, args)
		for comesAgain(st) { // of a change that was done, the next MKDIR would say NFS3ERR_EXIST
			time.Sleep(20 * time.Millisecond)
			st, _ = x.nfs(2, 9, args)
		}
		status <- st
	}()
	x.await("C's result", func() bool { return x.lastResult(2) > had })
	time.Sleep(20 * time.Millisecond) // A has it, and its word is on the way
	if err := os.WriteFile(mark, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_ = x.rpc[2].conn.SetDeadline(time.Now().Add(10 * time.Minute)) // the call waits, as with a hard mount
	time.Sleep(200 * time.Millisecond)
	early := len(status) == 1
	s.number++
	q := s.request(s.number, "a", "b")
	goes := false
	for end := time.Now().Add(2 * time.Second); !early && !goes && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		goes = waitFor(s, s.service().Execute(q)).State == fsapi.Committed
	}
	done, name := false, "b"
	if goes && !early {
		done = s.rename("dir", "moved").State == fsapi.Committed // then a second MKDIR would make a second one
	}
	for m := range changesOver(3) {
		if early || !goes {
			break
		}
		to := "to" + itoa(m)
		if out := s.rename(name, to); out.State != fsapi.Committed {
			t.Fatalf("transaction %d without C: %+v", m, out)
		}
		name = to
	}
	over.Store(true)
	if err := os.Remove(mark); err != nil {
		t.Fatal(err)
	}
	select {
	case st := <-status:
		t.Logf("cut %d: answered before the cut %v, the volume goes on %v, the change was done %v: MKDIR %d", n, early, goes, done, st)
		if st != 0 {
			t.Fatalf("MKDIR: %d", st)
		}
	case <-time.After(60 * time.Second):
		t.Fatalf("cut %d, the volume goes on %v: the change was done %v: no answer to the MKDIR", n, goes, done)
	}
	if done {
		if st, _ := x.finds(2, "dir"); st != 2 {
			t.Fatalf("LOOKUP of what a transaction moved: %d, so the change was done twice", st)
		}
	}
	return done
}

// C is cut off right behind a sync, whose frame is the last of its journal. The volume goes on: A and B have all of C's frames, so transactions go on over
// their starts. The mount at C waits, and the one at A, which went through C, has ended. (B takes no client beside a mount, so nobody reads here.)
func TestTransactionsBehindTheLastSyncOfC(t *testing.T) {
	mark := filepath.Join(t.TempDir(), "cut")
	o := txnServeOptions()
	next := 0
	o.network = func(_ Config, below transport.Network) transport.Network {
		if next++; next == 3 { // they start in order
			return cutNet{below, mark}
		}
		return below
	}
	x, s := mountTransactions(t, o)
	file := x.create(2, "file")
	for n := range 10 {
		if st := x.write(2, file, "turn "+itoa(n)); st != 0 {
			t.Fatalf("WRITE: %d", st)
		}
	}
	if err := os.WriteFile(mark, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	name := "file"
	for n := range changesOver(2) {
		to := "to" + itoa(n)
		if out := s.rename(name, to); out.State != fsapi.Committed {
			t.Fatalf("transaction %d without C: %+v", n, out)
		}
		name = to
	}
}

// lateNet brings what a node hears late, so a cut can come between a word of A and the node, until over.
type lateNet struct {
	transport.Network
	mark string
	over *atomic.Bool
}

type lateConn struct {
	net.Conn
	mark string
	over *atomic.Bool
}

type lateListener struct {
	net.Listener
	mark string
	over *atomic.Bool
}

func (n lateNet) Dial(ctx context.Context, local, remote netip.AddrPort) (net.Conn, error) {
	c, err := n.Network.Dial(ctx, local, remote)
	if err != nil {
		return nil, err
	}
	return lateConn{c, n.mark, n.over}, nil
}

func (n lateNet) Listen(ctx context.Context, at netip.AddrPort) (net.Listener, error) {
	l, err := n.Network.Listen(ctx, at)
	if err != nil {
		return nil, err
	}
	return lateListener{l, n.mark, n.over}, nil
}

func (l lateListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return lateConn{c, l.mark, l.over}, nil
}

func (c lateConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if !c.over.Load() {
		time.Sleep(60 * time.Millisecond)
	}
	if err == nil && isThere(c.mark) {
		_ = c.Close()
		return 0, errors.New("cut")
	}
	return n, err
}
