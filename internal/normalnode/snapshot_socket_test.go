package normalnode

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

// socketPartner is A and B with the snapshot gate over real sockets, with the
// daemon's 30 s transport timeout.
type socketPartner struct {
	*socketNet
	id   fsapi.UUID
	link SnapshotLink
	b    *stallNet
}

func newSocketPartner(t *testing.T, seed uint64) *socketPartner {
	p := &socketPartner{b: newStallNet()}
	p.socketNet = newSocketNetWith(t, seed, true, func(m int, c *transport.Config) {
		c.Timeout, c.Network = 30*time.Second, newStallNet()
		if m == roleB {
			c.Network = p.b
		}
	})
	for i, n := range p.w.nodes {
		n.r.attachSnapshotGate(p.carriers[i], nil)
	}
	p.w.install() // with the gate
	p.w.nodes[roleB].r.AnswerSnapshots(func(_ context.Context, ask record.SnapshotAsk, _ func() (record.NormalAuthority, error)) (record.SnapshotAnswer, error) {
		return record.SnapshotAnswer{Nonce: ask.Nonce, State: record.SnapshotOK, Count: ask.Index}, nil
	})
	p.id, _ = p.open(roleA, roleB)
	in, ok := p.w.nodes[roleA].r.SnapshotInstalled()
	if !ok {
		t.Fatal("no install")
	}
	p.link = p.w.nodes[roleA].r.SnapshotLink(in)
	return p
}

// stall has B read nothing until release, or the end of the test.
func (p *socketPartner) stall() (release func()) {
	p.b.stall()
	release = sync.OnceFunc(p.b.release)
	p.w.t.Cleanup(release)
	return release
}

// store asks B to store a record that is larger than the socket buffers.
func (p *socketPartner) store(ctx context.Context, index uint64) error {
	a, err := p.link.Ask(ctx, record.SnapshotAsk{Op: record.SnapshotStore, Index: index, Item: record.SnapshotItemRecord, Body: bytes.Repeat([]byte{1}, 64<<10)})
	if err == nil && (a.State != record.SnapshotOK || a.Count != index) {
		p.w.t.Errorf("ask %d got %+v", index, a)
	}
	return err
}

func (p *socketPartner) wantSession(when string) {
	p.w.t.Helper()
	if !p.w.nodes[roleA].r.SessionReady(p.id) || !p.w.nodes[roleB].r.SessionReady(p.id) {
		p.w.t.Fatalf("%s: the ask ended the session: %v", when, p.carriers[roleA].LastError())
	}
}

// B stops reading for 8 s, longer than A waits for an answer. The session
// survives that without an ask, so it survives it with one, and the ask is
// answered (review of q15, B1).
func TestSnapshotAskKeepsAStalledSession(t *testing.T) {
	p := newSocketPartner(t, 51)
	release := p.stall()
	done := make(chan error, 1)
	go func() { done <- p.store(t.Context(), 1) }()
	time.Sleep(8 * time.Second)
	release()
	if err := <-done; err != nil {
		t.Errorf("the ask: %v", err)
	}
	p.wantSession("after the stall")
}

// The caller's own limit ends only its wait: an abort or an admin call returns
// in time and the ask goes on. Once B reads again the next ask is answered.
func TestSnapshotCallerLeavesAStalledAsk(t *testing.T) {
	p := newSocketPartner(t, 52)
	release := p.stall()
	// One that waits for the answer all the same waits for snapshotAskTimeout.
	for n := range uint64(5) {
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		start := time.Now()
		err := p.store(ctx, n)
		cancel()
		if took := time.Since(start); !errors.Is(err, context.DeadlineExceeded) || took >= snapshotAskTimeout-time.Second {
			t.Fatalf("ask %d returned after %v: %v", n, took, err)
		}
	}
	p.wantSession("during the stall")
	if n := len(p.w.nodes[roleA].r.snapshot.partner.waiting); n != 0 {
		t.Fatalf("%d asks still wait", n)
	}
	release()
	if err := p.store(t.Context(), 9); err != nil {
		t.Fatal(err)
	}
	p.wantSession("after the stall")
}

// A stop ends an ask that B does not read.
func TestCarrierCloseEndsAStalledAsk(t *testing.T) {
	p := newSocketPartner(t, 53)
	p.stall()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if err := p.store(ctx, 1); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	closed := make(chan error, 1)
	go func() { closed <- p.carriers[roleA].Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the carrier did not close")
	}
	if err := p.store(t.Context(), 2); !errors.Is(err, ErrCarrierClosed) && !errors.Is(err, ErrNotReady) {
		t.Fatalf("an ask after the close: %v", err)
	}
}
