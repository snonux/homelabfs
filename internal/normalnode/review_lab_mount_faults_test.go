package normalnode

import (
	"context"
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/transport"
)

// ends fails the test if f takes longer than limit.
func (x *reviewNFS) ends(what string, limit time.Duration, f func()) {
	x.t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(limit):
		x.t.Fatalf("never ends: %s", what)
	}
}

// Two clients at A and two at C on the same files. A READ that starts after a
// WRITE was acknowledged never shows an older version, and versions of one
// reader never go back.
func TestReviewLabMountReadsAreNeverStale(t *testing.T) {
	for seed := range uint64(3) {
		x := newReviewNFS(t, 92000+seed)
		files := [2][]byte{x.nfsFile("f0", 0o644), x.nfsFile("f1", 0o644)}
		var acked [2]atomic.Uint64
		var write [2]sync.Mutex
		stop := make(chan struct{})
		var readers, writers sync.WaitGroup
		for w := range 4 {
			rnd := rand.New(rand.NewPCG(seed, uint64(w)))
			writers.Go(func() {
				for range 12 {
					i := rnd.IntN(2)
					write[i].Lock()
					v := acked[i].Load() + 1
					st, _ := x.call(w%2 == 0, fsapi.Cred{}, revWrite, reviewWrite(files[i], 0, binary.BigEndian.AppendUint64(nil, v)))
					if st != 0 {
						t.Errorf("WRITE %d", st)
					}
					acked[i].Store(v)
					write[i].Unlock()
				}
			})
			readers.Go(func() {
				var last [2]uint64
				for n := 0; ; n++ {
					select {
					case <-stop:
						return
					default:
					}
					i := n % 2
					least := max(acked[i].Load(), last[i])
					st, b := x.call(w%2 == 1, fsapi.Cred{}, revRead, reviewRead(files[i], 0, 8))
					if st != 0 {
						t.Errorf("READ %d", st)
						return
					}
					var got uint64
					if _, data := readIn(b); len(data) == 8 {
						got = binary.BigEndian.Uint64(data)
					}
					if got < least {
						t.Errorf("read version %d after %d was acknowledged or read", got, least)
					}
					last[i] = got
				}
			})
		}
		writers.Wait()
		close(stop)
		readers.Wait()
		if x.mount.Failed() || x.relay.Failed() {
			t.Fatal("the run ended")
		}
	}
}

// The session breaks at every message of a CREATE and a WRITE through A in turn,
// while a client at C writes. Every call ends, none is told to wait, what was
// answered OK is published, and after the first error nothing succeeds.
func TestReviewLabMountCutAtEveryMessage(t *testing.T) {
	run := func(k int64) (seen int64) {
		x := newReviewNFS(t, 93000+uint64(k))
		f := x.nfsFile("file", 0o644)
		x.net.settle()
		before := x.published()
		count := x.cutAt(k)
		var good atomic.Uint64
		one := func(viaA bool, calls ...[]byte) {
			failed := false
			for i, rec := range calls {
				st, _, ok := x.at(viaA, rec)
				switch {
				case !ok || st != 0 && st != 5:
					t.Errorf("cut %d, call %d through A %v: status %d, answered %v", k, i, viaA, st, ok)
				case st == 0 && failed:
					t.Errorf("cut %d, call %d through A %v: success after an error", k, i, viaA)
				case st == 0:
					good.Add(1)
				default:
					failed = true
				}
			}
		}
		x.ends(fmt.Sprint("cut ", k), time.Minute, func() {
			var wg sync.WaitGroup
			wg.Go(func() {
				one(true, x.record(fsapi.Cred{}, revCreate, reviewCreate(x.rootH, "a", 1, 0o644)), x.record(fsapi.Cred{}, revWrite, reviewWrite(f, 0, []byte("a"))))
			})
			wg.Go(func() { one(false, x.record(fsapi.Cred{}, revWrite, reviewWrite(f, 10, []byte("c")))) })
			wg.Wait()
			_, _ = x.relay.Failed(), x.mount.Failed()
		})
		if done := x.published() - before; done < good.Load() {
			t.Errorf("cut %d: %d successes, %d published", k, good.Load(), done)
		}
		if k == 0 && good.Load() != 3 {
			t.Fatalf("without a cut: %d successes", good.Load())
		}
		return count()
	}
	total := run(0)
	for k := int64(1); k <= total && !t.Failed(); k += 1 + total/40 {
		run(k)
	}
	t.Logf("%d messages", total)
}

// A node's client closes while calls run at both nodes. All of them end.
func TestReviewLabMountCloseDuringCalls(t *testing.T) {
	for i := range uint64(12) {
		x := newReviewNFS(t, 94000+i)
		f := x.nfsFile("file", 0o644)
		node := []int{roleA, roleC, roleB}[i%3]
		var wg sync.WaitGroup
		for w := range 4 {
			wg.Go(func() {
				failed := false
				for n := range 6 {
					st, _, ok := x.at(w%2 == 0, x.record(fsapi.Cred{}, revWrite, reviewWrite(f, uint64(w), []byte{byte(n)})))
					if ok && st == 0 && failed && node != roleB {
						t.Errorf("success after an error at %d", node)
					}
					failed = failed || !ok || st != 0
					if failed && node == roleB {
						t.Errorf("without B: %d, %v", st, ok)
					}
				}
			})
		}
		time.Sleep(time.Duration(i) * 3 * time.Millisecond)
		x.ends("Close", time.Minute, func() { _ = x.clients[node].Close() })
		if node != roleB { // as the daemon does after it: the session goes
			x.nodes[roleC].r.CloseSession(x.ac)
			x.nodes[roleA].r.CloseSession(x.ac)
		}
		x.ends(fmt.Sprint("calls after a stop of ", node), time.Minute, wg.Wait)
	}
}

// The same record again, from A after a lost answer or on another connection,
// changes nothing a second time, also while the first still runs.
func TestReviewLabMountRetransmissionRunsOnce(t *testing.T) {
	x := newReviewNFS(t, 95001)
	for i, rec := range [][]byte{
		x.record(fsapi.Cred{}, revCreate, reviewCreate(x.rootH, "a", 1, 0o644)),
		x.record(fsapi.Cred{}, revRename, (&reviewArgs{}).op(x.rootH).op([]byte("a")).op(x.rootH).op([]byte("b"))),
		x.record(fsapi.Cred{}, revRemove, (&reviewArgs{}).op(x.rootH).op([]byte("b"))),
	} {
		before := x.published()
		var wg sync.WaitGroup
		for n := range 4 {
			wg.Go(func() {
				if st, _, ok := x.at(n%2 == 0, rec); !ok || st != 0 {
					t.Errorf("call %d, time %d: %d", i, n, st)
				}
			})
		}
		wg.Wait()
		if x.published() != before+1 {
			t.Errorf("call %d: %d changes", i, x.published()-before)
		}
	}
}

// A message of the other profile, or in the wrong direction, is refused where it
// arrives or ends the session. It never runs, and the relay takes no answer that
// it did not ask for.
func TestReviewLabMountForeignMessages(t *testing.T) {
	id, err := newCorrelation()
	if err != nil {
		t.Fatal(err)
	}
	toA := func(x *reviewNFS) (*labRoute, *carrierLink) {
		c := x.clients[roleC].carrier
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.lab, c.links[x.authority.Sequencer.Node]
	}
	for name, send := range map[string]func(x *reviewNFS) error{
		"a step of the gate, to C": func(x *reviewNFS) error {
			q := fsapi.Command{Operation: fsapi.Create, Mount: x.root.Home, Parent: x.root, Name: "gate", Mode: 0o644, Flags: clientFlags}
			l := x.relay.link
			return x.clients[roleA].carrier.lab.send(context.Background(), l, id, transport.FrontendCall{Header: l.header, ID: id, XID: 1, Step: 1, Command: q})
		},
		"a record from C to A": func(x *reviewNFS) error {
			r, l := toA(x)
			return r.send(context.Background(), l, id, transport.FrontendRecord{Header: l.header, ID: id, Body: []byte("x")})
		},
		"an answer nobody asked for": func(x *reviewNFS) error {
			r, l := toA(x)
			return r.send(context.Background(), l, id, transport.FrontendAnswer{Header: l.header, ID: id, Call: [32]byte{1}, Body: []byte("x")})
		},
	} {
		t.Run(name, func(t *testing.T) {
			x := newReviewNFS(t, 96001)
			before := x.published()
			// In this world the receiver's refusal is the error of the Send. A real
			// connection ends by it.
			if err := send(x); err == nil {
				x.until("the end", func() bool { return x.relay.Failed() || x.mount.Failed() })
			} else {
				t.Log("refused:", err)
			}
			if x.published() != before {
				t.Error("something changed")
			}
		})
	}
}
