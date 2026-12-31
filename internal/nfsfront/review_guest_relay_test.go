package nfsfront

// Independent review of 29d83b6fc: the serving node keeps no answers of relayed calls.

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// guestRelay is A's end. It counts for each transaction ID how often a call reached C and
// had an answer, and can lose a call before C or its answer behind C.
type guestRelay struct {
	mu       sync.Mutex // one call at a time, as normalnode.LabRelay
	server   *Server
	rnd      *rand.Rand
	before   int // of 100 calls, how many never reach C (nil: not there yet)
	fail     atomic.Bool
	after    func()
	answered map[uint32]int
	sent     atomic.Int64
	slow     time.Duration
}

func (r *guestRelay) Relay(_ context.Context, record []byte) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sent.Add(1)
	if r.rnd != nil && r.rnd.IntN(100) < r.before {
		return nil, nil
	}
	time.Sleep(r.slow)
	reply := r.server.Relayed(context.Background(), record)
	if r.after != nil {
		r.after()
	}
	if len(reply) != 0 {
		r.answered[binary.BigEndian.Uint32(record)]++
	}
	if r.fail.Load() {
		return nil, fsapi.IO // C ran it, and its answer is lost
	}
	return reply, nil
}

func (r *guestRelay) FinalRefusal() (fsapi.Errno, bool) { return fsapi.IO, false } // C may come back

func guestFront(t *testing.T, r *rig, to *guestRelay) (s *Server, address string, auth *Authority) {
	t.Helper()
	auth = NewAuthority()
	if err := auth.Grant(1); err != nil {
		t.Fatal(err)
	}
	s, err := New(Config{Enabled: true, Relay: to, FinalRefusal: to, Authority: auth, Volume: r.vol.Info.Volume, Root: r.vol.Info.Root,
		IOBytes: 16 << 10, Clients: []netip.Addr{netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("127.0.0.2")}, AllowUnreservedPorts: true, MaxConnections: 64})
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() { served <- s.Serve(l) }()
	t.Cleanup(func() {
		if err := errors.Join(s.Close(), <-served); err != nil && !errors.Is(err, net.ErrClosed) { // a test may have closed it
			t.Error(err)
		}
	})
	return s, l.Addr().String(), auth
}

func guestCall(xid, flavor, proc uint32, args []byte) []byte {
	e := &encoder{}
	for _, v := range []uint32{xid, msgCall, rpcVersion, progNFS, versNFS, proc, flavor} {
		e.uint32(v)
	}
	b := &encoder{}
	if flavor == authSys {
		b.uint32(0)
		b.opaque([]byte("guest"))
		b.uint32(0)
		b.uint32(0)
		b.uint32(0)
	}
	e.opaque(b.b)
	e.uint32(authNone)
	e.opaque(nil)
	return append(e.b, args...)
}

func guestDial(t *testing.T, from, to string) net.Conn {
	d := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(from)}, Timeout: 5 * time.Second}
	conn, err := d.Dial("tcp4", to)
	if err != nil {
		t.Error(err)
		return nil
	}
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	return conn
}

// guestSend sends rec once on a new connection. leave: it does not wait for the answer.
func guestSend(t *testing.T, from, to string, rec []byte, leave bool) (reply []byte, ok bool) {
	conn := guestDial(t, from, to)
	if conn == nil {
		return nil, false
	}
	defer func() { _ = conn.Close() }()
	if writeRecord(conn, rec) != nil || leave {
		return nil, false
	}
	reply, err := readRecord(conn)
	return reply, err == nil
}

func guestStatus(reply []byte) uint32 {
	_, st, ok := replyStatus(reply)
	if !ok || st == nil {
		return 1 << 31
	}
	return *st
}

func guestCreate(root []byte, name string) []byte {
	e := fhArgs(root)
	e.opaque([]byte(name))
	e.uint32(createGuarded)
	for range 6 {
		e.uint32(0)
	}
	return e.b
}

func guestName(dir []byte, name string) []byte {
	e := fhArgs(dir)
	e.opaque([]byte(name))
	return e.b
}

// Two guests send the same calls under the same numbers, each on several connections at once,
// some of which it leaves. Calls get lost before C. Each guest's call runs once at C, and all
// the answers that a guest gets to a number are the same.
func TestReviewGuestEachCallRunsOnce(t *testing.T) {
	r := newRig(t, nil)
	to := &guestRelay{server: r.srv, rnd: rand.New(rand.NewPCG(1, 2)), before: 30, answered: map[uint32]int{}}
	_, address, _ := guestFront(t, r, to)
	root := r.dial().mnt("/")
	guests := []string{"127.0.0.1", "127.0.0.2"}
	xid := uint32(5000)
	round := func(what string, proc uint32, args []byte, lost uint32) {
		xid++
		rec := guestCall(xid, authSys, proc, args)
		var mu sync.Mutex
		got := [2][][]byte{}
		var wg sync.WaitGroup
		for g, from := range guests {
			for n := range 5 {
				wg.Go(func() {
					if n < 2 {
						guestSend(t, from, address, rec, true)
						return
					}
					for range 200 {
						if reply, ok := guestSend(t, from, address, rec, false); ok {
							mu.Lock()
							got[g] = append(got[g], reply)
							mu.Unlock()
							return
						}
					}
					t.Errorf("%s: no answer for %s", what, from)
				})
			}
		}
		wg.Wait()
		for g, from := range guests { // long after
			reply, ok := guestSend(t, from, address, rec, false)
			if !ok {
				t.Fatalf("%s: no answer later", what)
			}
			for _, other := range got[g] {
				if !bytes.Equal(other, reply) {
					t.Fatalf("%s: guest %s got two answers", what, from)
				}
			}
			got[g] = append(got[g], reply)
		}
		to.mu.Lock()
		ran := to.answered[xid]
		to.mu.Unlock()
		if ran != 2 {
			t.Fatalf("%s: ran %d times for two guests", what, ran)
		}
		a, b := guestStatus(got[0][0]), guestStatus(got[1][0])
		if a == b || a != nfs3OK && b != nfs3OK || a != lost && b != lost {
			t.Fatalf("%s: %d and %d", what, a, b)
		}
	}
	for n := range 25 {
		name := fmt.Sprint("f", n)
		round("CREATE", procCreate, guestCreate(root, name), nfs3ErrExist)
		round("RENAME", procRename, append(guestName(root, name), guestName(root, name+"x")...), nfs3ErrNoEnt)
		round("REMOVE", procRemove, guestName(root, name+"x"), nfs3ErrNoEnt)
	}
}

// C ran a call and its answer was lost on the way to A. The guest is told IO, also when it asks
// again after C is back, and the call does not run a second time.
func TestReviewGuestLostAnswerStaysAnError(t *testing.T) {
	r := newRig(t, nil)
	to := &guestRelay{server: r.srv, answered: map[uint32]int{}}
	_, address, _ := guestFront(t, r, to)
	root := r.dial().mnt("/")
	rec := guestCall(7, authSys, procCreate, guestCreate(root, "file"))
	to.fail.Store(true)
	reply, ok := guestSend(t, "127.0.0.1", address, rec, false)
	if !ok || guestStatus(reply) != nfs3ErrIO {
		t.Fatal(ok, guestStatus(reply))
	}
	to.fail.Store(false)
	again, ok := guestSend(t, "127.0.0.1", address, rec, false)
	if !ok || !bytes.Equal(again, reply) || to.answered[7] != 1 {
		t.Fatal("again:", ok, guestStatus(again), to.answered[7])
	}
	other, ok := guestSend(t, "127.0.0.2", address, rec, false)
	if !ok || guestStatus(other) != nfs3ErrExist {
		t.Fatal("the other guest:", ok, guestStatus(other))
	}
}

// C is closed or revoked while a relayed call runs. No answer gets out, and that C never runs
// it again.
func TestReviewGuestServingNodeStopsDuringACall(t *testing.T) {
	for _, revoke := range []bool{true, false} {
		r, g := newRecorderRig(t)
		auth := r.srv.auth
		root := r.dial().mnt("/")
		g.mu.Lock()
		g.holdOn, g.hold, g.held = fsapi.DirectoryDurability, make(chan struct{}), make(chan struct{}, 1)
		g.mu.Unlock()
		g.reset()
		to := &guestRelay{server: r.srv, answered: map[uint32]int{}}
		_, address, _ := guestFront(t, r, to)
		rec := guestCall(9, authSys, procCreate, guestCreate(root, "file"))
		first, repeat := make(chan bool, 1), make(chan bool, 1)
		go func() { _, ok := guestSend(t, "127.0.0.1", address, rec, false); first <- ok }()
		<-g.held
		go func() { _, ok := guestSend(t, "127.0.0.1", address, rec, false); repeat <- ok }()
		time.Sleep(50 * time.Millisecond)
		ended := make(chan error, 1)
		go func() {
			if !revoke {
				ended <- r.srv.Close()
				return
			}
			ended <- auth.Revoke(t.Context())
		}()
		time.Sleep(50 * time.Millisecond)
		g.release()
		a, b := <-first, <-repeat
		if err := <-ended; err != nil {
			t.Fatal(err)
		}
		_, later := guestSend(t, "127.0.0.1", address, rec, false)
		t.Logf("revoke %v: first answered %v, repeat %v, later %v", revoke, a, b, later)
		creates := 0
		for _, op := range g.ops() {
			if op == fsapi.Create {
				creates++
			}
		}
		if creates != 1 {
			t.Fatalf("revoke %v: ran %d times", revoke, creates)
		}
		if revoke && (a || b) {
			t.Fatal("an answer of a revoked server")
		}
		if !revoke { // it is closed already, so not by the rig
			if err := errors.Join(<-r.done, r.vol.Close()); err != nil {
				t.Fatal(err)
			}
			r.srv, r.vol = nil, nil
		}
	}
}

// A stops while a call of a guest runs. The call ends once, and its repeat does not reach C.
func TestReviewGuestRelayStopsDuringACall(t *testing.T) {
	r := newRig(t, nil)
	to := &guestRelay{server: r.srv, answered: map[uint32]int{}, slow: 200 * time.Millisecond}
	s, address, auth := guestFront(t, r, to)
	root := r.dial().mnt("/")
	rec := guestCall(11, authSys, procCreate, guestCreate(root, "file"))
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() { guestSend(t, "127.0.0.1", address, rec, false) })
	}
	time.Sleep(80 * time.Millisecond)
	if err := errors.Join(s.Close(), auth.Revoke(t.Context())); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	if to.sent.Load() != 1 || to.answered[11] != 1 {
		t.Fatal("sent", to.sent.Load(), "answered", to.answered[11])
	}
}

// What A does not keep answers for: calls without AUTH_SYS never leave A; odd ones that do
// are kept by A under what C would have used.
func TestReviewGuestOddCalls(t *testing.T) {
	r := newRig(t, nil)
	to := &guestRelay{server: r.srv, answered: map[uint32]int{}}
	_, address, _ := guestFront(t, r, to)
	root := r.dial().mnt("/")
	guestSend(t, "127.0.0.1", address, guestCall(1, authNone, procCreate, guestCreate(root, "none")), false)
	guestSend(t, "127.0.0.1", address, guestCall(2, 6, procCreate, guestCreate(root, "none")), false)
	if to.sent.Load() != 0 {
		t.Fatal("a call without AUTH_SYS went to C")
	}
	rec := append(guestCall(3, authSys, procCreate, guestCreate(root, "tail")), 0, 0, 0, 7) // bytes behind the arguments
	binary.BigEndian.PutUint32(rec[len(rec)-4:], 7)
	x, _ := guestSend(t, "127.0.0.1", address, rec, false)
	y, _ := guestSend(t, "127.0.0.1", address, rec, false)
	if !bytes.Equal(x, y) || to.sent.Load() != 1 {
		t.Fatal("ran again", to.sent.Load())
	}
	garbage := guestCall(4, authSys, procCreate, []byte{0, 0, 0, 1})
	x, _ = guestSend(t, "127.0.0.1", address, garbage, false)
	y, _ = guestSend(t, "127.0.0.1", address, garbage, false)
	if !bytes.Equal(x, y) || to.sent.Load() != 2 {
		t.Fatal("garbage", to.sent.Load())
	}
}

// Without a limit of its own a front end takes four connections in all, so one guest can hold the other out. The
// daemon therefore gives the lab export four for each (labConnections).
func TestReviewGuestTakesAllConnections(t *testing.T) {
	r := newRig(t, nil)
	to := &guestRelay{server: r.srv, answered: map[uint32]int{}}
	auth := NewAuthority()
	if err := auth.Grant(1); err != nil {
		t.Fatal(err)
	}
	s, err := New(Config{Enabled: true, Relay: to, FinalRefusal: to, Authority: auth, Volume: r.vol.Info.Volume, Root: r.vol.Info.Root,
		IOBytes: 16 << 10, Clients: []netip.Addr{netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("127.0.0.2")}, AllowUnreservedPorts: true})
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() { served <- s.Serve(l) }()
	defer func() {
		if err := errors.Join(s.Close(), <-served); err != nil {
			t.Error(err)
		}
	}()
	for range 4 {
		conn := guestDial(t, "127.0.0.1", l.Addr().String())
		defer func() { _ = conn.Close() }()
	}
	for s.Stats().Open < 4 {
		time.Sleep(time.Millisecond)
	}
	_, ok := guestSend(t, "127.0.0.2", l.Addr().String(), guestCall(1, authSys, procNull, nil), false)
	t.Logf("the second guest gets an answer: %v; limited %d", ok, s.Stats().Limited)
	if ok {
		t.Fatal("expected the limit to hold the second guest out")
	}
}
