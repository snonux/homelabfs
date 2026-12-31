//go:build linux

package daemoncli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/diskfill"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/transport"
)

// disk-fill behind a takeover, and of a write that was cut in the middle: findings H1 and H2 of its review.

// firstReturn is a lab behind its first takeover. A is not back yet.
func firstReturn(t *testing.T) (l *coldAgain, s *snapshotLab, files []string) {
	t.Helper()
	besideTheBarrier(t)
	l = &coldAgain{from: 1, to: 2, coldLab: newColdLab(t), names: []string{"of1", "of2", "of the second authority"}}
	s = l.sets()
	l.second, files = l.comesBack()
	l.lost = l.node(1)
	return l, s, files
}

func (l *coldAgain) told(names ...string) {
	l.t.Helper()
	for _, name := range names {
		l.p.must(2, createCommand(l.root, name))
		l.names = append(l.names, name)
	}
}

// B leads, C is its partner, and A is the third node, which ran under them. A's disk is set back: to one from under this authority, or to the one from
// before the takeover. It is filled, starts, and follows. Then B is lost. A leads the next takeover, with every write that a client was told of.
func TestAThirdNodeIsFilled(t *testing.T) {
	for _, x := range []struct {
		name   string
		before bool
	}{{"under", false}, {"before", true}} {
		t.Run(x.name, func(t *testing.T) {
			l, s, files := firstReturn(t)
			older := s.diskOf(0)
			for _, name := range files {
				l.brings(name)
			}
			l.p.startsOnCopy(0)
			l.p.await("A under the successor", func() bool { return l.follows(l.second) })
			l.copied()
			if !x.before {
				older = s.diskOf(0)
			}
			l.told("late 1", "late 2")
			l.endsHere(0)
			l.rises(0, 50) // one more start on the last disk
			l.settled2(0)
			l.told("late 3")
			l.copied()
			l.endsHere(0)
			b, c := s.diskOf(1), s.diskOf(2)
			s.nodeIsOn(0, older)
			if x.before {
				if out, err := s.nodeFills(0, b, c); !errors.Is(err, normalnode.ErrSuccessorAbsent) || !strings.Contains(err.Error(), "takeover-base") {
					t.Fatalf("%v\n%s", err, out)
				}
				for _, name := range files {
					l.brings(name)
				}
			}
			if out, err := s.nodeFills(0, c, b); !errors.Is(err, diskfill.ErrRefused) || !strings.Contains(err.Error(), l.configs[1].NodeID) {
				t.Fatalf("the disks the wrong way round: %v\n%s", err, out)
			}
			out, err := s.nodeFills(0, b, c, "--confirm")
			t.Log(out)
			if err != nil {
				t.Fatal(err)
			}
			l.rises(0, 51)
			l.settled2(0)
			l.told("late 4")
			l.copied()
			l.endsHere(1)
			l.goesOver(0, "--stops-recorded")
			l.has(0)
		})
	}
}

// C is the partner of the successor, and its disk is set back while A was away since. B has the later writes and runs. No fill is offered, as C is not
// the third node, and a takeover from B with A's empty hands is refused before anything is stopped: B itself says what C lacks.
func TestAPartnerIsNotFilled(t *testing.T) {
	l, s, files := firstReturn(t)
	l.p.await("the copies", func() bool { return l.p.behind(2, 1) == 0 && l.p.behind(1, 2) == 0 })
	older := s.diskOf(2)
	l.told("late 1", "late 2")
	l.p.await("the copies", func() bool { return l.p.behind(2, 1) == 0 && l.p.behind(1, 2) == 0 })
	l.endsHere(2)
	l.endsHere(1)
	last := l.configs[2].ControlDir
	s.isOn(older)
	for _, a := range []int{0, 1} {
		if out, err := s.fills(s.diskOf(a), s.diskOf(1-a), "--confirm"); !errors.Is(err, diskfill.ErrRefused) {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	l.rises(1, 51)
	l.rises(2, 52)
	l.settled2(1, 2)
	for _, name := range files {
		l.brings(name)
	}
	l.startsHere(0)
	l.settled2(0)
	l.leads(2)
	said := ""
	l.p.await("the refusal", func() bool {
		r, _, err := l.give(2, "takeover-start", append(l.named2(), "--cold")...)
		if said = fmt.Sprintf("%v %+v", err, r); err == nil {
			t.Fatal("it began: ", said)
		}
		return strings.Contains(said, takeover.BlockSetBack)
	})
	t.Log(said)
	// Its last disk does not help any more, as the start on the older one is not there. The text says so.
	if !strings.Contains(said, "does not help any more") {
		t.Fatal(said)
	}
	l.endsHere(2)
	s.isOn(last)
	l.rises(2, 53)
	l.settled2(2)
	l.p.await("the refusal of its last disk", func() bool {
		r, _, err := l.give(2, "takeover-start", append(l.named2(), "--cold")...)
		if said = fmt.Sprintf("%v %+v", err, r); err == nil {
			t.Fatal("it began: ", said)
		}
		return strings.Contains(said, takeover.BlockSetBack)
	})
}

// powerNet can take one node off the network at once, as its power cut looks to the others.
type powerNet struct {
	transport.Network
	off  atomic.Bool
	mu   sync.Mutex
	open []net.Conn
}

func (n *powerNet) keep(c net.Conn, err error) (net.Conn, error) {
	if err != nil {
		return c, err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.off.Load() {
		return nil, errors.Join(errors.New("off"), c.Close())
	}
	n.open = append(n.open, c)
	return c, nil
}

func (n *powerNet) Dial(ctx context.Context, from, to netip.AddrPort) (net.Conn, error) {
	if n.off.Load() {
		return nil, errors.New("off")
	}
	return n.keep(n.Network.Dial(ctx, from, to))
}

func (n *powerNet) Listen(ctx context.Context, at netip.AddrPort) (net.Listener, error) {
	l, err := n.Network.Listen(ctx, at)
	return powerListener{l, n}, err
}

type powerListener struct {
	net.Listener
	n *powerNet
}

func (l powerListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if c, err = l.n.keep(c, nil); err == nil {
			return c, nil
		}
	}
}

func (n *powerNet) cut() {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.off.Store(true)
	for _, c := range n.open {
		_ = c.Close()
	}
	n.open = nil
}

// C is gone right behind a certificate of A, in the middle of a write. A writes the frame that it names, and C's older disk can be filled.
func TestCIsGoneInTheMiddleOfAWrite(t *testing.T) {
	besideTheBarrier(t)
	cut, third := &powerNet{}, ""
	w := newWholeLabWith(t, func(m int, c *Config) {
		if m == 2 {
			third = c.NodeID
		}
	}, func(o *serveOptions) {
		o.network = func(c Config, below transport.Network) transport.Network {
			if c.NodeID != third {
				return below
			}
			cut.Network = below
			return cut
		}
	})
	w.p.write(1, 2)
	c := &coldLab{wholeLab: w}
	c.root = c.p.root(2)
	c.p.moves(1)
	c.p.moves(2)
	l := c.sets()
	older := l.diskOf(2)
	l.makes(3, 1, 2)
	journal := ""
	if err := filepath.WalkDir(filepath.Join(l.configs[0].ControlDir, "normal-journal", "origin-v3"), func(name string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && d.Name() == segment.FrameName(1) {
			journal = filepath.Dir(name)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	n, err := lastFrameFile(journal)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for i := range 40 {
			if _, err := l.p.call(2, clientRoot, createCommand(c.root, fmt.Sprintf("w-%d", i))); err != nil {
				return
			}
		}
	}()
	chosen := uint64(0)
	for end, certificates := time.Now().Add(20*time.Second), 0; certificates < 9; {
		if time.Now().After(end) {
			t.Fatal("too few certificates")
		}
		raw, err := os.ReadFile(filepath.Join(journal, segment.FrameName(n+1)))
		if err != nil {
			continue
		}
		r, err := record.DecodeNormal(raw)
		if err != nil {
			continue
		}
		n++
		if s, ok := r.Payload.(record.SlotSelection); ok && s.Choice.Stream.Origin == l.node(2) {
			certificates, chosen = certificates+1, s.Choice.Sequence
		}
	}
	cut.cut()
	l.isOn(older)
	said := ""
	l.p.await("the fill", func() bool {
		b := l.diskOf(1)
		out, err := l.fills(l.diskOf(0), b)
		if now := fmt.Sprint(err); now != said {
			t.Log(now)
			said = now
		}
		if err == nil {
			t.Logf("A certified frame %d\n%s", chosen, out)
		}
		return err == nil
	})
}
