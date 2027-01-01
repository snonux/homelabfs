//go:build linux

package daemoncli

// A mount at B too, that takes the calls of A's clients while C is gone (key all_origin_nfs_lab_partner, task 9d5;
// docs/design/Lab-mount.md, "Without node C").

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/transport"
)

// breaks is the network of a node whose sessions a test ends. The node connects again at once, but not while it is cut off.
type breaks struct {
	transport.Network
	off   atomic.Bool
	mu    sync.Mutex
	conns []net.Conn
}

func (b *breaks) keeps(c net.Conn, err error) (net.Conn, error) {
	if err == nil && b.off.Load() {
		return nil, errors.Join(errors.New("cut off"), c.Close())
	}
	if err == nil {
		b.mu.Lock()
		b.conns = append(b.conns, c)
		b.mu.Unlock()
	}
	return c, err
}

func (b *breaks) Dial(ctx context.Context, local, remote netip.AddrPort) (net.Conn, error) {
	return b.keeps(b.Network.Dial(ctx, local, remote))
}

func (b *breaks) Listen(ctx context.Context, at netip.AddrPort) (net.Listener, error) {
	l, err := b.Network.Listen(ctx, at)
	if err != nil {
		return nil, err
	}
	return &breaksListener{l, b}, nil
}

type breaksListener struct {
	net.Listener
	by *breaks
}

func (l *breaksListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if c, err = l.by.keeps(c, nil); err == nil {
			return c, nil
		}
	}
}

func (b *breaks) now() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, c := range b.conns {
		_ = c.Close()
	}
	b.conns = nil
}

// partnerLab is newMountLabWith with the key. The sessions of each node can be ended.
type partnerLab struct {
	*wholeLab
	nets [3]*breaks
}

func newPartnerLab(t *testing.T, nameless bool) *partnerLab {
	t.Helper()
	l := &partnerLab{}
	l.wholeLab = newMountLabWith(t, nameless, &atomic.Bool{}, &atomic.Bool{}, l.steps())
	return l
}

func (l *partnerLab) steps() labSteps {
	return labSteps{
		set: func(_ int, c *Config) { c.AllOriginNFSLabPartner = true },
		first: func(m int, below transport.Network) transport.Network {
			l.nets[m] = &breaks{Network: below}
			return l.nets[m]
		},
	}
}

// goesTo says to which node the calls of A's clients go.
func (l *partnerLab) goesTo() int {
	lines := strings.Split(l.logs[0].String(), "\n")
	for _, line := range slices.Backward(lines) {
		if !strings.Contains(line, "the calls of this node's clients go to another node") {
			continue
		}
		for m := range l.configs {
			if strings.Contains(line, l.configs[m].NodeID) {
				return m
			}
		}
	}
	return -1
}

// bindsTo has the calls of A's clients go to node m.
func (l *partnerLab) bindsTo(m int) {
	l.t.Helper()
	l.p.await("the calls at "+nameOf(m), func() bool {
		if at := l.goesTo(); at > 0 && at != m {
			l.nets[at].now()
			time.Sleep(300 * time.Millisecond)
		}
		return l.goesTo() == m
	})
}

// writes runs the changes of clients until done says so, and ends with each of them at the end of a round.
func (l *partnerLab) writes(what string, done func() bool, clients ...*mountClient) {
	l.t.Helper()
	var all sync.WaitGroup
	stop := make(chan struct{})
	for _, c := range clients {
		all.Go(func() { c.changes(stop) })
	}
	l.p.await(what, done)
	close(stop)
	all.Wait()
}

// more is true once each client made n rounds from now on.
func more(n int, clients ...*mountClient) func() bool {
	var from []int
	for _, c := range clients {
		from = append(from, c.count())
	}
	return func() bool {
		for i, c := range clients {
			if c.count() < from[i]+n {
				return false
			}
		}
		return true
	}
}

// says is what the status of daemon m has of the volume.
func (l *partnerLab) says(m int) (state, why string) {
	l.t.Helper()
	r, err := admin.Call(l.t.Context(), statusSocket(l.configs[m]), admin.Request{Version: 1, Operation: "status"})
	if err != nil || r.Status == nil || len(r.Status.Volumes) != 1 {
		l.t.Fatalf("the status of daemon %d: %+v, %v", m, r.Status, err)
	}
	return r.Status.Volumes[0].State, r.Status.Volumes[0].WaitReason
}

// Clients at all three nodes write beside each other. Node gone stops, and the clients at the other two go on, without an error and with every
// file. The calls of A's clients went to that node.
func TestClientsGoOnWithoutTheNodeOfTheirCalls(t *testing.T) {
	for _, gone := range []int{1, 2} {
		t.Run(nameOf(gone), func(t *testing.T) {
			l := newPartnerLab(t, false)
			all := []*mountClient{l.mountAt(0, "a"), l.mountAt(1, "b"), l.mountAt(2, "c")}
			l.writes("changes of all clients", more(2, all...), all...)
			l.bindsTo(gone)
			l.writes("more changes of all clients", more(1, all...), all...)
			if l.goesTo() != gone {
				t.Fatal("the calls went elsewhere")
			}
			l.stopOne(gone)
			left := []*mountClient{all[0], all[3-gone]}
			l.writes("changes of the clients that are left", more(3, left...), left...)
			if l.goesTo() != 3-gone {
				t.Errorf("the calls of A's clients go to daemon %d", l.goesTo())
			}
			for _, c := range all {
				for _, at := range left {
					at.has(c.files)
				}
			}
			if gone == 2 {
				l.p.sameAt(1, 0, 1)
			}
			if state, why := l.says(0); state != "SERVING" {
				t.Errorf("A says %s, %s", state, why)
			}
			l.stopOne(3 - gone)
			l.p.await("A says that nobody takes calls", func() bool {
				state, why := l.says(0)
				return state == "BLOCKED" && why == labWaits[labNobody]
			})
		})
	}
}

// goOn starts the changes of clients, which go on until the end of stop.
func goOn(all *sync.WaitGroup, stop <-chan struct{}, clients ...*mountClient) {
	for _, c := range clients {
		c.hard = c.rpc.conn.RemoteAddr().String() // a change in doubt gets IO, and the program tries again
		all.Go(func() { c.changes(stop) })
	}
}

// inDoubt checks that no client was told that a change failed but for one in doubt.
func (l *partnerLab) inDoubt(max int, clients ...*mountClient) {
	l.t.Helper()
	for _, c := range clients {
		l.t.Logf("%s: %d rounds, %d answers after a while, asked to wait %d times, %d calls sent again, %d got IO, %d told that they failed", c.name, c.count(), c.held, c.waits, c.repeated, c.unknown, c.untrue)
		if c.unknown > max || c.untrue > c.unknown+c.repeated {
			l.t.Errorf("%s: %d calls in doubt, %d told that they failed", c.name, c.unknown, c.untrue)
		}
	}
}

// C's daemon is stopped while all clients write and A's calls go there. It ends the write that it began, so the others go on.
func TestCStopsWithinWrites(t *testing.T) {
	l := newPartnerLab(t, true)
	atA, atB, atC := l.mountAt(0, "a"), l.mountAt(1, "b"), l.mountAt(2, "c")
	l.bindsTo(2)
	stop := make(chan struct{})
	var all, ofC sync.WaitGroup
	t.Cleanup(ofC.Wait) // its calls wait for C until the test is over
	goOn(&all, stop, atA, atB)
	goOn(&ofC, stop, atC)
	l.p.await("changes", more(3, atA, atB, atC))
	l.stopOne(2)
	l.p.await("changes without C", more(5, atA, atB))
	close(stop)
	all.Wait()
	l.inDoubt(1, atA, atB)
	atB.has(atA.files)
	atA.has(atB.files)
}

// C loses its network while all clients write. If it was within a write then all wait for it. Once it is back, all go on.
func TestCIsCutOffWithinWrites(t *testing.T) {
	l := newPartnerLab(t, true)
	all := []*mountClient{l.mountAt(0, "a"), l.mountAt(1, "b"), l.mountAt(2, "c")}
	l.bindsTo(2)
	stop := make(chan struct{})
	var runs sync.WaitGroup
	goOn(&runs, stop, all...)
	l.p.await("changes", more(3, all...))
	for range 3 {
		l.nets[2].off.Store(true)
		l.nets[2].now()
		time.Sleep(time.Second)
		a, b, c := all[0].count(), all[1].count(), all[2].count()
		time.Sleep(3 * time.Second)
		t.Logf("without C in 3 s: a %d, b %d, c %d rounds", all[0].count()-a, all[1].count()-b, all[2].count()-c)
		l.nets[2].off.Store(false)
		l.p.await("changes with C back", more(2, all...))
	}
	close(stop)
	runs.Wait()
	l.inDoubt(3, all...)
	for _, c := range all {
		all[0].has(c.files)
	}
}

// A is lost while clients at all nodes write, and B leads behind the takeover. The client at B goes on with its mount, whose calls go to C from now on.
func TestTheMountAtBGoesOnWhenBLeads(t *testing.T) {
	l := newPartnerLab(t, true)
	atA, atB, atC := l.mountAt(0, "a"), l.mountAt(1, "b"), l.mountAt(2, "c")
	stop, stopA := make(chan struct{}), make(chan struct{})
	var all, ofA sync.WaitGroup
	goOn(&all, stop, atB, atC)
	goOn(&ofA, stopA, atA)
	l.p.await("changes", more(3, atA, atB, atC))
	close(stopA)
	ofA.Wait()
	l.stopOne(0)
	attempt := l.begins(2)
	l.approves(l.waitsForAPerson(), attempt)
	if c := l.isOver(); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	l.p.await("changes behind the takeover", more(3, atB, atC))
	close(stop)
	all.Wait()
	l.inDoubt(1, atB, atC)
	for _, c := range []*mountClient{atA, atB, atC} {
		atB.has(c.files)
	}
	for _, m := range []int{1, 2} {
		if state, why := l.says(m); state != "SERVING" {
			t.Errorf("daemon %d says %s, %s", m, state, why)
		}
	}
	if log := l.logs[1].String(); !strings.Contains(log, "this node leads now") {
		t.Error("B does not say that it passes calls on")
	}
}

// The same beside transactions: the clients at A and B go on without C, and so do the transactions.
func TestClientsGoOnBesideTransactions(t *testing.T) {
	l := &partnerLab{}
	x := newTxnMountLab(t, &atomic.Bool{}, &atomic.Bool{}, l.steps())
	l.wholeLab = x.wholeLab
	all := []*mountClient{l.mountAt(0, "a"), l.mountAt(1, "b"), l.mountAt(2, "c")}
	all[0].makes("moved0", "of before")
	l.bindsTo(2)
	l.writes("changes of all clients", more(1, all...), all...)
	x.moves("moved0", "moved1")
	l.stopOne(2)
	left := all[:2]
	stop := make(chan struct{})
	var runs sync.WaitGroup
	done := more(3, left...)
	goOn(&runs, stop, left...)
	for n := 1; n < 6; n++ {
		x.moves("moved"+itoa(n), "moved"+itoa(n+1))
	}
	l.p.await("changes without C", done)
	close(stop)
	runs.Wait()
	l.inDoubt(0, left...)
	for _, c := range all {
		left[1].has(c.files)
	}
	left[0].has(map[string]string{"moved6": "of before"})
}

func TestLabPartnerKey(t *testing.T) {
	pki := newEtcdPKI(t)
	cert, key := pki.identity(t, "controller", false)
	ca, own, ownKey := pki.client(t)
	good := func(c *Config) {
		withLabMount(c, "127.0.0.1:20490")
		c.AllOriginTakeoverEtcdCert, c.AllOriginTakeoverEtcdKey, c.AllOriginEtcdGate = cert, key, true
		c.AllOriginEtcdCA, c.AllOriginEtcdCert, c.AllOriginEtcdKey = ca, own, ownKey
		c.AllOriginTakeoverFenceDir, c.AllOriginTakeoverGuestLaunch = "/c/fence", "/c/guest"
		c.AllOriginNFSLabTakeover, c.AllOriginNFSLabPartner = true, true
	}
	if c, err := loadTakeover(t, good); err != nil || !c.AllOriginNFSLabPartner {
		t.Fatalf("the whole set: %v", err)
	}
	for name, edit := range map[string]func(*Config){
		"no mount":          func(c *Config) { c.AllOriginNFSLabMount = false },
		"no takeover of it": func(c *Config) { c.AllOriginNFSLabTakeover = false },
		"with a restart":    func(c *Config) { c.AllOriginNFSLabTakeover, c.AllOriginNFSLabRestart = false, true },
		"no export at all":  func(c *Config) { c.AllOriginNFSLab = false },
	} {
		if _, err := loadTakeover(t, func(c *Config) { good(c); edit(c) }); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
