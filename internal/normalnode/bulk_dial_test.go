package normalnode

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/transport"
)

// Who opens the bulk connection (bulk_dial.go): the Sender when it owes something, and a
// fetch when none runs.

// In a quiet cluster nobody owes anything, so the Sender never looks at the connection
// that ended after the idle limit. A fetch opens the next one.
func TestFetchOpensAConnectionAfterTheIdleLimit(t *testing.T) {
	const idle = 300 * time.Millisecond
	b := newBigHolderNetWith(t, patient(idle))
	p := dialRole(t, b.catchUpNet, roleB, roleA).(*bulkPeer)
	b.fetch(t, receiver.PartManifest, 0, 1)
	select {
	case <-p.ended:
	case <-time.After(20 * time.Second):
		t.Fatal("the connection outlasts its idle limit")
	}
	if c := b.fetch(t, receiver.PartManifest, 0, 1)[0]; c.Code != receiver.StageOK {
		t.Fatalf("code %d", c.Code)
	}
}

// countDials counts B's dials from here on.
func (n *catchUpNet) countDials() *atomic.Int32 {
	var count atomic.Int32
	dial := n.tr[roleB].dialer
	n.tr[roleB].dialer = func(ctx context.Context, peer fsapi.UUID) (*transport.Conn, error) {
		count.Add(1)
		return dial(ctx, peer)
	}
	return &count
}

func (n *catchUpNet) peerToA() *bulkPeer { return n.tr[roleB].peerTo(n.w.nodes[roleA].launch.Node) }

func manifestRequest() receiver.StageRequest {
	return receiver.StageRequest{Checkpoint: record.Hash{1}, Part: receiver.PartManifest, Count: 1}
}

// The Sender dials while a fetch runs on a connection that the fetch opened. It gets that
// one: the fetch goes on, and B's frames go over it from the first one on.
func TestTheSenderTakesOverAFetchsConnection(t *testing.T) {
	b := newBigHolderNet(t)
	d, dials := b.slow(50*time.Millisecond), b.countDials()
	done := make(chan error, 1)
	go func() {
		got, err := b.h.Fetch(t.Context(), receiver.StageRequest{Checkpoint: b.d, Part: receiver.PartTable, Artifact: b.ref.Name, Count: 1})
		if err == nil && got[0].Code != receiver.StageOK {
			err = errors.New("no table")
		}
		done <- err
	}()
	b.await("the holder's first read", func() bool { n, _ := d.read(); return n > 0 })
	fetches := b.peerToA()
	p := dialRole(t, b.catchUpNet, roleB, roleA)
	if p.(*bulkPeer) != fetches {
		t.Fatal("the Sender has another connection than the fetch")
	}
	for seq := uint64(1); seq <= 3; seq++ {
		b.deliver(p, b.frame(b.stream(roleB, "b"), roleB, seq))
	}
	b.await("B's frames at A", func() bool { return b.ingested() == 3 })
	select {
	case err := <-done:
		t.Fatalf("the fetch ended before the Sender had the connection: %v", err)
	default:
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if n := dials.Load(); n != 1 || fetches.over() {
		t.Fatalf("%d dials, ended %v", n, fetches.over())
	}
	// It is the Sender's now: it closes it, twice does no harm, and its next one is new.
	for range 2 {
		if err := p.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if next := dialRole(t, b.catchUpNet, roleB, roleA); next == p || dials.Load() != 2 {
		t.Fatal("the Sender has a closed connection again")
	}
}

// A fetch does not dial beside the Sender's connection, and of many callers at once one
// dials.
func TestOneBulkConnectionForAllCallers(t *testing.T) {
	n := newCatchUpNet(t, 4580)
	n.open(roleB, roleA)
	attachCatchUp(n, roleA, false)
	attachCatchUp(n, roleB, false)
	dials := n.countDials()
	h := &bulkHolder{c: n.tr[roleB].catchUp, peer: n.w.nodes[roleA].launch}
	for round := int32(1); round <= 5; round++ {
		failed := make(chan error, 8)
		for i := range cap(failed) {
			go func() {
				if i == 3 {
					_, err := n.tr[roleB].dial(t.Context(), h.peer)
					failed <- err
					return
				}
				_, err := h.Fetch(t.Context(), manifestRequest())
				failed <- err
			}()
		}
		for range cap(failed) {
			if err := <-failed; err != nil {
				t.Fatal(err)
			}
		}
		if got := dials.Load(); got != round {
			t.Fatalf("round %d: %d dials", round, got)
		}
		_ = n.peerToA().Close()
	}
}

// A connection of a session that was replaced is not used any more, and nothing is dialled
// to a launch without a READY session.
func TestAFetchDialsOnlyOnThePresentSession(t *testing.T) {
	n := newCatchUpNet(t, 4581)
	attachCatchUp(n, roleB, false)
	dials := n.countDials()
	h := &bulkHolder{c: n.tr[roleB].catchUp, peer: n.w.nodes[roleA].launch}
	refused := func(why string) {
		t.Helper()
		before := dials.Load()
		if _, err := h.Fetch(t.Context(), manifestRequest()); !errors.Is(err, ErrNotReady) || dials.Load() != before {
			t.Fatalf("%s: %v after %d dials", why, err, dials.Load()-before)
		}
	}
	refused("no session")
	session, link := n.open(roleB, roleA)
	if _, err := h.Fetch(t.Context(), manifestRequest()); err != nil {
		t.Fatal(err)
	}
	old := n.peerToA()
	_ = link.Close()
	n.await("the session's end", func() bool {
		return !n.w.nodes[roleB].r.SessionReady(session) && !n.w.nodes[roleA].r.SessionReady(session)
	})
	refused("the session has ended")
	n.open(roleB, roleA)
	if _, err := h.Fetch(t.Context(), manifestRequest()); err != nil {
		t.Fatal(err)
	}
	if now := n.peerToA(); now == old || !old.over() || now.session == old.session {
		t.Fatal("the fetch used the connection of the session before")
	}
	h.peer.Incarnation = id(99)
	refused("another launch of A")
}

// A holder that ends every connection costs one dial for each fetch.
func TestAFetchDialsOnce(t *testing.T) {
	n := newCatchUpNet(t, 4582)
	n.open(roleB, roleA)
	attachCatchUp(n, roleB, false)
	n.tr[roleA].mu.Lock()
	n.tr[roleA].closed = true // serve closes what it gets
	n.tr[roleA].mu.Unlock()
	dials := n.countDials()
	h := &bulkHolder{c: n.tr[roleB].catchUp, peer: n.w.nodes[roleA].launch}
	for i := int32(1); i <= 5; i++ {
		if _, err := h.Fetch(t.Context(), manifestRequest()); err == nil {
			t.Fatal("an answer on a closed connection")
		}
		if got := dials.Load(); got > i {
			t.Fatalf("%d dials for %d fetches", got, i)
		}
	}
}

// bulkWatchers counts the goroutines that read a connection opened by a transport.
func bulkWatchers() int {
	buf := make([]byte, 4<<20)
	return strings.Count(string(buf[:runtime.Stack(buf, true)]), "(*bulkPeer).watch(")
}

// A connection that a fetch opened and the Sender never took ends with the lifetime it
// goes to and with the service. Then nothing opens another, not even a dial under way.
func TestNoFetchedConnectionStays(t *testing.T) {
	before := bulkWatchers()
	n := newCatchUpNet(t, 4583)
	n.open(roleB, roleA)
	attachCatchUp(n, roleA, false)
	attachCatchUp(n, roleB, false)
	tr := n.tr[roleB]
	h := &bulkHolder{c: tr.catchUp, peer: n.w.nodes[roleA].launch}
	fetched := func() *bulkPeer {
		t.Helper()
		if _, err := h.Fetch(t.Context(), manifestRequest()); err != nil {
			t.Fatal(err)
		}
		return n.peerToA()
	}
	p := fetched()
	if tr.keepPeers([]record.Launch{h.peer}); p.over() {
		t.Fatal("the connection to a present lifetime was closed")
	}
	if tr.keepPeers([]record.Launch{n.w.nodes[roleC].launch}); !p.over() || n.peerToA() != nil {
		t.Fatal("the connection outlives the lifetime")
	}
	p = fetched()
	_ = p.Close()

	// The transport closes while a dial has its connection already.
	dial, has, late := tr.dialer, make(chan *transport.Conn, 1), make(chan error, 1)
	tr.dialer = func(ctx context.Context, peer fsapi.UUID) (*transport.Conn, error) {
		conn, err := dial(ctx, peer)
		has <- conn
		<-ctx.Done()
		return conn, err
	}
	go func() { _, err := h.Fetch(context.Background(), manifestRequest()); late <- err }()
	conn := <-has
	tr.close()
	if err := <-late; !errors.Is(err, ErrNotReady) || n.peerToA() != nil {
		t.Fatalf("a dial after the end: %v", err)
	}
	if _, err := conn.Receive(t.Context()); err == nil {
		t.Fatal("the late connection is open")
	}
	n.await("the end of every reader", func() bool { return bulkWatchers() <= before })
}
