//go:build linux

package daemoncli

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/transport"
)

// C is cut off while A waits for its choice or result, so every other write waits (docs/spec/Transactions/18-one-node-away.md, item 8). If C is back
// all goes on. If C ended and starts again, or if A is lost, a takeover ends the waiting, and each write that a client was told of is there.
func TestAThirdNodeEndsWithItsGrant(t *testing.T) {
	for name, goes := range map[string]func(l *coldLab, comes func()){
		"C is back": func(l *coldLab, comes func()) {
			comes()
			l.p.moves(1)
			l.p.moves(2)
		},
		"C starts again": func(l *coldLab, comes func()) {
			l.goesDown(2)
			comes()
			l.rises(2, 42)
			l.takesOver("--stops-recorded")
		},
		"A is lost": func(l *coldLab, comes func()) {
			l.goesDown(0)
			comes()
			l.takesOver("--stops-recorded")
		},
	} {
		t.Run(name, func(t *testing.T) {
			mark := filepath.Join(t.TempDir(), "cut")
			var third string
			l := &coldLab{}
			l.wholeLab = newWholeLabWith(t, func(m int, c *Config) {
				withTransactionsInstead(m, c)
				if m == 2 {
					third = c.NodeID
				}
			}, func(o *serveOptions) {
				o.network = func(c Config, below transport.Network) transport.Network {
					if c.NodeID == third {
						return slowNet{cutNet{below, mark}}
					}
					return below
				}
			})
			l.p.write(1, 2)
			l.root = l.p.root(2)
			comes := func() {
				if err := os.Remove(mark); err != nil && !errors.Is(err, os.ErrNotExist) {
					t.Fatal(err)
				}
			}
			l.cutsWithAGrant(2, mark)
			goes(l, comes)
		})
	}
}

// cutsWithAGrant cuts node m off, B or C, whose network hears of mark and is slow, while it has a grant for one of the writes that its client makes.
// It stays cut off.
func (l *wholeLab) cutsWithAGrant(m int, mark string) {
	l.t.Helper()
	waits := func() error { return l.serves[0].node.Replication().SlotWait() }
	for try := 0; waits() == nil; try++ {
		if try == 40 {
			l.t.Fatal("it never had a grant")
		}
		if err := os.Remove(mark); err != nil && !errors.Is(err, os.ErrNotExist) {
			l.t.Fatal(err)
		}
		l.p.moves(m)
		heard := time.Now()
		l.p.moves(m)
		// It has just heard of a write. It gets the grant of the next one within about the time that each of these took, whatever this machine is busy with.
		time.Sleep(time.Since(heard) / proofWrites * time.Duration(1+try*3%7) / 8)
		if err := os.WriteFile(mark, nil, 0o600); err != nil {
			l.t.Fatal(err)
		}
		time.Sleep(700 * time.Millisecond)                       // for what was on its way
		for before := l.p.acknowledged(3 - m); waits() == nil; { // up to 5 s, or the other goes on, so it had none
			time.Sleep(700 * time.Millisecond)
			if l.p.acknowledged(3-m) != before {
				break
			}
		}
	}
	l.t.Log(waits())
}

// slowNet makes each word of a node late, so its slot of the order is open nearly all the time.
type slowNet struct{ transport.Network }

type slowConn struct{ net.Conn }

type slowListener struct{ net.Listener }

func (n slowNet) Dial(ctx context.Context, local, remote netip.AddrPort) (net.Conn, error) {
	c, err := n.Network.Dial(ctx, local, remote)
	if err != nil {
		return nil, err
	}
	return slowConn{c}, nil
}

func (n slowNet) Listen(ctx context.Context, at netip.AddrPort) (net.Listener, error) {
	l, err := n.Network.Listen(ctx, at)
	if err != nil {
		return nil, err
	}
	return slowListener{l}, nil
}

func (l slowListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return slowConn{c}, nil
}

func (c slowConn) Write(b []byte) (int, error) {
	time.Sleep(20 * time.Millisecond)
	return c.Conn.Write(b)
}

// takesOver is the one command at C, up to a volume that serves with all that its clients were told of.
func (l *coldLab) takesOver(more ...string) {
	l.t.Helper()
	attempt := ""
	l.p.await("the start of the attempt", func() bool {
		r, _, err := l.give(2, "takeover-start", append(l.named(), more...)...)
		attempt = r.Attempt
		return err == nil
	})
	if c := l.goesThroughIt(attempt); c.State != "FINISHED" {
		l.t.Fatalf("%+v", c)
	}
	l.servesAgain()
}
