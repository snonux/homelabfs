package normalnode

// Attacks of the independent review of T13 on the gate of a node (docs/reviews/REVIEW-ad5-t13.md). The cures turned round those that
// showed a finding.

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

func gatedWorldWith(t *testing.T, seed uint64, options ClientOptions) (*clientWorld, [roles]*EtcdGate) {
	t.Helper()
	c := newClientWorldWith(t, seed, options)
	var gates [roles]*EtcdGate
	for i, n := range c.nodes {
		gates[i] = &EtcdGate{node: c.hosts[i], changed: make(chan struct{})}
		n.r.etcdGate = gates[i]
		gates[i].Open(n.r.hashNow())
	}
	return c, gates
}

// Sync is a request too, and does not pass refuseGated. The read ahead of it is refused at a closed A, and here the gate closes behind that
// read: A takes no cut either, and the caller hears at once that nothing was done.
func TestReviewT13AClosedATakesNoSync(t *testing.T) {
	c, gates := gatedWorldWith(t, 7500, ClientOptions{Barriers: true})
	if code := c.creates(roleC, "x"); code != fsapi.OK {
		t.Fatal(code)
	}
	c.net.lose.set(func(f transport.Frame) bool {
		if m, err := record.DecodeControl(f.Body); err == nil {
			if _, sync := m.Payload.(record.BarrierRequest); sync {
				gates[roleA].Close() // before A has it
			}
		}
		return false
	})
	r, err := c.dispatch(roleC, fsapi.Command{Operation: fsapi.Sync, Object: c.rootOf(roleC), Durability: fsapi.DirectoryDurability})
	if err != nil {
		t.Fatal(err)
	}
	if code := c.code(r); code != fsapi.Unavailable {
		t.Fatal(code)
	}
	if gates[roleA].opened(c.nodes[roleA].r.hashNow()) {
		t.Fatal("the gate of A is open")
	}
	c.net.lose.set(nil)
	gates[roleA].Open(c.nodes[roleA].r.hashNow())
	r, err = c.dispatch(roleC, fsapi.Command{Operation: fsapi.Sync, Object: c.rootOf(roleC), Durability: fsapi.DirectoryDurability})
	if err != nil {
		t.Fatal(err)
	}
	if code := c.code(r); code != fsapi.OK {
		t.Fatalf("after the gate opened: %v", code)
	}
}

// A repeat of a numbered mutation waits in the queue behind the gate, and the node stops: both calls end in doubt, as the closed gate
// held the success.
func TestReviewT13AStopTellsNoHeldSuccess(t *testing.T) {
	c, gates := gatedWorldWith(t, 7510, ClientOptions{Numbered: true})
	k := c.clients[roleC]
	session, err := k.MutationSession()
	if err != nil {
		t.Fatal(err)
	}
	c.closesAtRequest(gates[roleC])
	id, q := record.RequestID{Session: session, Number: 1}, numberedCreate(c, "once")
	first := numberedRequest(t, k, id, fsapi.Cred{}, q)
	again := fsapi.NewRequest(fsapi.Cred{})
	c.until("the write to be published", func() bool { return c.published() == 1 })
	// It was taken before the gate closed: gated comes ahead of the queue.
	k.queue <- clientJob{clientCall: clientCall{request: again, command: q.Clone()}, id: id}
	c.waits(first)
	c.waits(again)
	_ = k.Close()
	if code := c.code(first); code != fsapi.IO {
		t.Fatal(code)
	}
	if code := c.code(again); code != fsapi.IO {
		t.Fatal(code)
	}
}

// heldReads answers once it is let go.
type heldReads struct{ in, out chan struct{} }

func (s heldReads) Serve(context.Context, record.NormalControl) (record.NormalControl, error) {
	close(s.in)
	<-s.out
	return record.NormalControl{}, nil
}

// A read that A began before its gate closed is not answered after it, however long it takes: the gate is asked again behind the read.
func TestReviewT13NoAnswerOfAReadBehindTheClosedGateOfA(t *testing.T) {
	c, gates := gatedWorldWith(t, 7520, ClientOptions{})
	a := c.nodes[roleA].r
	a.mu.Lock()
	var header record.ControlHeader
	for id, s := range a.sessions {
		if s.ready {
			header = record.ControlHeader{Session: id, Sender: s.peer, Receiver: a.local, Authority: a.hash, Closure: a.authority.Closure}
		}
	}
	a.mu.Unlock()
	slow := heldReads{make(chan struct{}), make(chan struct{})}
	reads, err := NewGatedReads(a, slow)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := reads.Serve(t.Context(), record.NormalControl{Header: header}); done <- err }()
	select {
	case <-slow.in:
	case err := <-done:
		t.Fatal(err)
	}
	gates[roleA].Close()
	close(slow.out)
	if err := <-done; !errors.Is(err, ErrEtcdGate) {
		t.Fatal(err)
	}
}

// Many clients and a gate that opens and closes all the time: no call begins and ends well inside one closed time, none is lost, and
// all of them end once it is open.
func TestReviewT13FlappingUnderLoad(t *testing.T) {
	c, gates := gatedWorldWith(t, 7530, ClientOptions{ReadTimeout: time.Second})
	object, g, hash := c.file(roleC, "f"), gates[roleC], c.nodes[roleC].r.hashNow()
	var mu sync.RWMutex // held for writing over a change of the gate
	epoch, open := 0, true
	at := func() (int, bool) { mu.RLock(); defer mu.RUnlock(); return epoch, open }
	stop := make(chan struct{})
	var wg sync.WaitGroup
	var count [2]int
	var counts sync.Mutex
	for n := range 4 {
		wg.Go(func() {
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				q := fsapi.Command{Operation: fsapi.Getattr, Object: object}
				if n == 0 {
					q = fsapi.Command{Operation: fsapi.Write, Object: object, Data: []byte{byte(i)}}
				}
				q.Mount = c.authority.Volumes[0].Volume
				r := fsapi.NewRequest(fsapi.Cred{})
				before, was := at()
				if err := c.clients[roleC].Dispatch(t.Context(), r, q); err != nil {
					if !errors.Is(err, fsapi.Unavailable) && !errors.Is(err, fsapi.Busy) {
						t.Errorf("%v", err)
					}
					time.Sleep(100 * time.Microsecond)
					continue
				}
				ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
				out, err := r.Completion().Wait(ctx)
				cancel()
				if err != nil {
					t.Errorf("a call hangs: %v", err)
					return
				}
				if after, is := at(); out.Code == fsapi.OK && !was && !is && before == after {
					t.Errorf("a call began and ended well while the gate was closed")
				}
				counts.Lock()
				if out.Code == fsapi.OK {
					count[min(n, 1)]++
				}
				counts.Unlock()
			}
		})
	}
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(700 * time.Microsecond) {
		mu.Lock()
		if open = !open; open {
			g.Open(hash)
		} else {
			g.Close()
		}
		epoch++
		mu.Unlock()
	}
	mu.Lock()
	g.Open(hash)
	epoch, open = epoch+1, true
	mu.Unlock()
	close(stop)
	wg.Wait()
	if count[0] == 0 || count[1] == 0 {
		t.Fatalf("%v", count)
	}
	t.Logf("%d writes and %d reads ended well", count[0], count[1])
}
