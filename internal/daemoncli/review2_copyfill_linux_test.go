//go:build linux

package daemoncli

// Attacks of the second look at copy_fill.go and own_frames.go, with real daemons.

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/transport"
)

// tornNetwork can end every connection of its node at once.
type tornNetwork struct {
	transport.Network
	mu   sync.Mutex
	open []net.Conn
}

func (n *tornNetwork) keep(c net.Conn, err error) (net.Conn, error) {
	if err == nil {
		n.mu.Lock()
		defer n.mu.Unlock()
		n.open = append(n.open, c)
	}
	return c, err
}

func (n *tornNetwork) Dial(ctx context.Context, from, to netip.AddrPort) (net.Conn, error) {
	return n.keep(n.Network.Dial(ctx, from, to))
}

func (n *tornNetwork) Listen(ctx context.Context, at netip.AddrPort) (net.Listener, error) {
	l, err := n.Network.Listen(ctx, at)
	return tornListener{l, n}, err
}

type tornListener struct {
	net.Listener
	n *tornNetwork
}

func (l tornListener) Accept() (net.Conn, error) { return l.n.keep(l.Listener.Accept()) }

func (n *tornNetwork) tear() {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, c := range n.open {
		_ = c.Close()
	}
	n.open = nil
}

// TestReviewStop2TornHelper is TestUndeliveredHelper whose connections all end once a second behind the end of the delivery.
func TestReviewStop2TornHelper(t *testing.T) {
	config := os.Getenv(liveDaemon)
	if config == "" {
		t.Skip("only a helper")
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()
	c, err := loadConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	opts, torn := undeliveredOptions(), &tornNetwork{}
	cut := &bulkCut{to: os.Args[len(os.Args)-1]}
	opts.bulk = cut.dial
	opts.network = func(_ Config, below transport.Network) transport.Network { torn.Network = below; return torn }
	go func() {
		for ; !present(filepath.Join(filepath.Dir(config), noDelivery)) && ctx.Err() == nil; time.Sleep(proofPause) {
		}
		cut.set(true)
		fmt.Println("cut off")
		for range 4 {
			time.Sleep(700 * time.Millisecond)
			torn.tear()
			fmt.Println("torn", "off")
		}
	}()
	serve, err := startReplicationServe(ctx, c, slog.New(slog.NewJSONHandler(os.Stderr, nil)), opts)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Println("launch", serve.node.Identity().Incarnation)
	go victimClient(ctx, serve, func(int) bool { return present(filepath.Join(filepath.Dir(config), noWrite)) })
	if err := serve.run(ctx); err != nil {
		t.Fatal(err)
	}
}

// B's sessions end four times while A's copy lacks more and more of B's frames, and B writes on. Then B is killed. What was on its
// way as a session ended was lost, so A only has it if B sent it again.
func TestReviewStop2SessionsEndInTheGap(t *testing.T) {
	for i := range 3 {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			p := newProof(t, startEtcdMembers(t, 1), "", func(c *catchUpCluster) { c.retirement(true) })
			p.often = true
			p.serveBeside(1, exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestReviewStop2TornHelper$", p.configs[0].NodeID))
			b := p.victim()
			puts := func(name string) {
				if err := os.WriteFile(filepath.Join(filepath.Dir(configName(p.configs[1])), name), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			time.Sleep(3 * time.Second)
			puts(noDelivery)
			p.await("the ends of the sessions", func() bool { return len(b.said("torn")) == 4 })
			before := len(b.said("done"))
			time.Sleep(1500 * time.Millisecond)
			t.Log("B's writes behind the last end:", len(b.said("done"))-before)
			puts(noWrite)
			for before := -1; before != len(b.said("done")); time.Sleep(400 * time.Millisecond) {
				before = len(b.said("done"))
			}
			b.kill9(t, p.configs[1])
			if wrote, last := p.lastPass(2); wrote < 150 {
				t.Errorf("C wrote %d; A says %q", wrote, last)
			}
		})
	}
}
