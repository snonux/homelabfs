package normalnode

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/transport"
)

func labEndpoints(t *testing.T, seed uint64) (w *clientWorld, a, c *LabEndpoint) {
	t.Helper()
	w = newClientWorldWith(t, seed, ClientOptions{Numbered: true, Barriers: true, LabNFS: true, ReplyTimeout: gcWait})
	a, errA := w.clients[roleA].LabEndpoint()
	c, errC := w.clients[roleC].LabEndpoint()
	if err := errors.Join(errA, errC); err != nil {
		t.Fatal(err)
	}
	return w, a, c
}

func labSync(q fsapi.Command) fsapi.Command {
	s := fsapi.Command{Operation: fsapi.Sync, Mount: q.Mount, Object: q.Object, Durability: fsapi.FileDurability}
	if q.Operation == fsapi.Create {
		s.Object, s.Durability = q.Parent, fsapi.DirectoryDurability
	}
	return s
}

// labRPC is a whole mutation: the change, its barrier and the observation.
func labRPC(t *testing.T, e *LabEndpoint, xid uint32, q fsapi.Command) (fsapi.Result, error) {
	t.Helper()
	r := e.Call(t.Context(), xid, fsapi.Cred{}, q)
	if r.Code != fsapi.OK {
		return r, r.Code
	}
	if s := e.Call(t.Context(), xid, fsapi.Cred{}, labSync(q)); s.Code != fsapi.OK {
		return r, s.Code
	}
	return r, e.Observed(t.Context(), xid)
}

// Each endpoint reads what the other one wrote, and only C ever sends a REQUEST.
func TestLabEndpointsShareOneVolume(t *testing.T) {
	w, a, c := labEndpoints(t, 90101)
	if _, err := w.clients[roleB].LabEndpoint(); !errors.Is(err, fsapi.Unsupported) {
		t.Fatalf("B has an endpoint: %v", err)
	}
	if again, err := w.clients[roleA].LabEndpoint(); err != nil || again != a {
		t.Fatalf("A made a second endpoint: %v", err)
	}
	made, err := labRPC(t, a, 1, numberedCreate(w, "file"))
	if err != nil {
		t.Fatal(err)
	}
	file := made.Attr.Object
	for i, x := range []struct {
		data     string
		from, to *LabEndpoint
	}{{"from A", a, c}, {"from C", c, a}, {"A again", a, c}} {
		xid := uint32(2 + 2*i)
		if _, err := labRPC(t, x.from, xid, fsapi.Command{Operation: fsapi.Write, Mount: file.Home, Object: file, Data: []byte(x.data)}); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
		got := x.to.Call(t.Context(), xid+1, fsapi.Cred{}, fsapi.Command{Operation: fsapi.Read, Mount: file.Home, Object: file, Size: 64})
		if got.Code != fsapi.OK || string(got.Data) != x.data {
			t.Fatalf("read %d: %v %q", i, got.Code, got.Data)
		}
		if err := x.to.Observed(t.Context(), xid+1); err != nil {
			t.Fatal(err)
		}
	}
	if w.net.requestsSent() != 4 || w.published() != 4 || a.Failed() || c.Failed() {
		t.Fatalf("sent %d, published %d", w.net.requestsSent(), w.published())
	}
}

// A known errno from C is an answer like any other: it is observed, and the
// endpoints go on.
func TestLabEndpointKnownRefusal(t *testing.T) {
	w, a, c := labEndpoints(t, 90102)
	q := numberedCreate(w, "file")
	if _, err := labRPC(t, c, 1, q); err != nil {
		t.Fatal(err)
	}
	if got := a.Call(t.Context(), 2, fsapi.Cred{}, q); got.Code != fsapi.Exists || a.Observed(t.Context(), 2) != nil {
		t.Fatalf("second CREATE: %v", got.Code)
	}
	if _, err := labRPC(t, a, 3, numberedCreate(w, "other")); err != nil || w.published() != 2 {
		t.Fatalf("after a refusal: %v, published %d", err, w.published())
	}
}

// labEnded requires that neither endpoint takes a further change.
func labEnded(t *testing.T, w *clientWorld, a, c *LabEndpoint, why string) {
	t.Helper()
	w.until("A has ended the session", func() bool { return !w.nodes[roleA].r.SessionReady(w.ac) })
	w.nodes[roleC].r.CloseSession(w.ac) // these links have no sockets, whose end would tell C
	w.net.settle()
	sent, shown := w.net.requestsSent(), w.published()
	for name, e := range map[string]*LabEndpoint{"A": a, "C": c} {
		if got := e.Call(t.Context(), 900, fsapi.Cred{}, numberedCreate(w, "later-"+name)); got.Code != fsapi.IO || !e.Failed() {
			t.Fatalf("%s: %s answers %v, failed %v", why, name, got.Code, e.Failed())
		}
		if e.Observed(t.Context(), 900) == nil {
			t.Fatalf("%s: %s confirmed a refused RPC", why, name)
		}
	}
	if _, err := w.clients[roleA].LabEndpoint(); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("%s: A gave out an ended endpoint: %v", why, err)
	}
	if w.net.requestsSent() != sent || w.published() != shown {
		t.Fatalf("%s: a change got through", why)
	}
}

// The connection breaks at every single message of a CREATE at A in turn. A
// reports success only for what is published and released, C gets the REQUEST
// at most once, and afterwards both endpoints are closed.
func TestLabEndpointLostAtEveryMessage(t *testing.T) {
	whole, a, _ := labEndpoints(t, 90200)
	seen := whole.cutAt(0)
	if _, err := labRPC(t, a, 1, numberedCreate(whole, "file")); err != nil {
		t.Fatal(err)
	}
	whole.net.settle()
	total := seen()
	if total < 9 { // three calls and answers of the frontend, and C's own messages
		t.Fatalf("only %d messages", total)
	}
	var lost, late int
	for k := int64(1); k <= total; k++ {
		w, a, c := labEndpoints(t, 90200+uint64(k))
		w.cutAt(k)
		_, err := labRPC(t, a, 1, numberedCreate(w, "file"))
		if n := w.net.requestsSent(); n > 1 {
			t.Fatalf("cut %d: %d REQUESTs", k, n)
		}
		if err == nil { // the cut hit a message after the release
			late++
			if w.published() != 1 {
				t.Fatalf("cut %d: success without a publication", k)
			}
			continue
		}
		lost++
		labEnded(t, w, a, c, "cut")
	}
	if lost < 9 {
		t.Fatalf("%d cuts were noticed, %d came too late", lost, late)
	}
}

func isFrontend(f transport.Frame) bool { return f.Kind == transport.Frontend }

// The RPC's owner gives up while C works. The step stays in doubt: nothing is
// sent again, and the run is over at both ends.
func TestLabEndpointAbandoned(t *testing.T) {
	for i, name := range []string{"call", "observation"} {
		t.Run(name, func(t *testing.T) {
			w, a, c := labEndpoints(t, 90300+uint64(i))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			lose := func() {
				w.net.lose.set(func(f transport.Frame) bool {
					if isFrontend(f) && f.Source == w.nodes[roleC].launch.Node {
						cancel() // C's answer is on its way and never arrives
						return true
					}
					return false
				})
			}
			q := numberedCreate(w, "file")
			if name == "call" {
				lose()
				if got := a.Call(ctx, 1, fsapi.Cred{}, q); got.Code != fsapi.IO {
					t.Fatalf("abandoned: %v", got.Code)
				}
			} else {
				made, synced := a.Call(ctx, 1, fsapi.Cred{}, q), a.Call(ctx, 1, fsapi.Cred{}, labSync(q))
				if made.Code != fsapi.OK || synced.Code != fsapi.OK {
					t.Fatal(made.Code, synced.Code)
				}
				lose()
				if a.Observed(ctx, 1) == nil {
					t.Fatal("released without C's word")
				}
			}
			if w.net.requestsSent() != 1 {
				t.Fatalf("%d REQUESTs", w.net.requestsSent())
			}
			labEnded(t, w, a, c, name)
		})
	}
}

// Another answer than the one to this very message ends the run, also if it
// comes from C on the right session under the right ID.
func TestLabEndpointWrongAnswer(t *testing.T) {
	forge := map[string]func(m any) any{
		"another call": func(m any) any {
			if r, ok := m.(transport.FrontendReply); ok {
				r.Call[0] ^= 1
				return r
			}
			return nil
		},
		"another result": func(m any) any {
			if r, ok := m.(transport.FrontendReply); ok && r.Operation == fsapi.Create {
				r.Operation, r.Result = fsapi.Sync, fsapi.Result{}
				return r
			}
			return nil
		},
		"another digest": func(m any) any {
			if o, ok := m.(transport.FrontendObserved); ok {
				o.Reply[0] ^= 1
				return o
			}
			return nil
		},
		"a reply for the confirmation": func(m any) any {
			if o, ok := m.(transport.FrontendObserved); ok {
				return transport.FrontendReply{Header: o.Header, ID: o.ID, Call: o.Reply, Operation: fsapi.Sync}
			}
			return nil
		},
	}
	seed := uint64(90400)
	for name, change := range forge {
		seed++
		t.Run(name, func(t *testing.T) {
			w, a, c := labEndpoints(t, seed)
			var forged atomic.Bool
			w.net.lose.set(func(f transport.Frame) bool {
				if !isFrontend(f) || f.Source != w.nodes[roleC].launch.Node {
					return false
				}
				m, err := transport.DecodeFrontendFrame(f)
				if m = change(m); err != nil || m == nil {
					return false
				}
				if f.Body, err = transport.EncodeFrontend(m); err != nil {
					t.Errorf("forge: %v", err)
					return true
				}
				wire, err := transport.EncodeNormalFrame(f, transport.MaxMessage, w.net.carriers[roleC].capability())
				if err == nil {
					forged.Store(true) // before A can answer it
					err = w.net.carriers[roleA].Deliver(f.Class, wire)
				}
				if err != nil {
					t.Errorf("deliver: %v", err)
				}
				return true
			})
			if r, err := labRPC(t, a, 1, numberedCreate(w, "file")); err == nil || !forged.Load() {
				t.Fatalf("create %v, then %v; forged: %v", r.Code, err, forged.Load())
			}
			labEnded(t, w, a, c, name)
		})
	}
}

// The XIDs of one endpoint increase, and one RPC is observed before the next.
func TestLabEndpointOrder(t *testing.T) {
	var ask fsapi.Command
	for i, x := range []struct {
		name string
		do   func(e *LabEndpoint) bool // true: it was let through
	}{
		{"next RPC before the observation", func(e *LabEndpoint) bool { return e.Call(t.Context(), 6, fsapi.Cred{}, ask).Code != fsapi.IO }},
		{"another RPC observed", func(e *LabEndpoint) bool { return e.Observed(t.Context(), 4) == nil }},
		{"observed twice", func(e *LabEndpoint) bool {
			return e.Observed(t.Context(), 5) != nil || e.Observed(t.Context(), 5) == nil
		}},
		{"an old XID", func(e *LabEndpoint) bool {
			return e.Observed(t.Context(), 5) != nil || e.Call(t.Context(), 5, fsapi.Cred{}, ask).Code != fsapi.IO
		}},
	} {
		for j, role := range []int{roleA, roleC} {
			w, a, c := labEndpoints(t, 90500+uint64(10*i+j))
			e := map[int]*LabEndpoint{roleA: a, roleC: c}[role]
			q := numberedCreate(w, "file")
			made, synced := e.Call(t.Context(), 5, fsapi.Cred{}, q), e.Call(t.Context(), 5, fsapi.Cred{}, labSync(q))
			if made.Code != fsapi.OK || synced.Code != fsapi.OK {
				t.Fatal(made.Code, synced.Code)
			}
			ask = fsapi.Command{Operation: fsapi.Getattr, Mount: q.Mount, Object: made.Attr.Object}
			if x.do(e) || !e.Failed() || w.net.requestsSent() != 1 {
				t.Fatalf("%s at node %d was let through", x.name, role)
			}
		}
	}
}

// C hangs while its session lives: A's step ends after its own limit, in doubt,
// and the endpoint with it.
func TestLabEndpointLimitsItsWaitForC(t *testing.T) {
	const reply = 200 * time.Millisecond
	w := newClientWorldWith(t, 95900, ClientOptions{Numbered: true, Barriers: true, LabNFS: true, ReplyTimeout: reply})
	a, err := w.clients[roleA].LabEndpoint()
	if err != nil {
		t.Fatal(err)
	}
	w.net.lose.set(func(f transport.Frame) bool { return isFrontend(f) && f.Source == w.nodes[roleC].launch.Node })
	done := make(chan fsapi.Result, 1)
	began := time.Now()
	go func() { done <- a.Call(t.Context(), 1, fsapi.Cred{}, numberedCreate(w, "file")) }()
	select {
	case got := <-done:
		if waited := time.Since(began); got.Code != fsapi.IO || waited < 3*reply || !a.Failed() {
			t.Fatalf("%v after %v, ended %v", got.Code, waited, a.Failed())
		}
	case <-time.After(20 * time.Second):
		t.Fatal("A waits for ever")
	}
}
