package normalnode

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/sim"
)

func reviewLabWorld(t *testing.T, seed uint64) (*clientWorld, *LabOrigin, record.ControlHeader) {
	t.Helper()
	w := newClientWorldWith(t, seed, ClientOptions{Numbered: true, Barriers: true, LabNFS: true, ReplyTimeout: gcWait})
	l, err := w.clients[roleC].LabOrigin()
	if err != nil {
		t.Fatal(err)
	}
	from, err := w.nodes[roleA].r.sessionHeader(w.ac)
	if err != nil {
		t.Fatal(err)
	}
	return w, l, from
}

func reviewLabStep(from record.ControlHeader, xid, step uint32) LabStep {
	id := sim.UUID(uint64(xid)<<32|uint64(step), "lab-step")
	return LabStep{From: from, XID: xid, Step: step, ID: id}
}

// Supply the same live context throughout, but allow a session replacement
// just as the client checks for cancellation before admission to its queue.
type reviewLabContext struct {
	context.Context
	once   sync.Once
	change func()
}

func (c *reviewLabContext) Err() error {
	c.once.Do(c.change)
	return c.Context.Err()
}

func TestReviewLabOriginDispatchBinding(t *testing.T) {
	w, l, from := reviewLabWorld(t, 84731)
	at := reviewLabStep(from, 1, 1)
	var next fsapi.UUID
	ctx := &reviewLabContext{Context: t.Context(), change: func() {
		w.away(roleC, w.ac)
		w.net.settle()
		// Rejecting the reconnect outright is also safe. Only tolerate
		// that refusal once the old session has actually ended.
		w.net.closed = func() bool { return !w.nodes[roleC].r.SessionReady(w.ac) }
		next = w.net.open(roleA, roleC)
	}}
	out := l.Call(ctx, at, fsapi.Cred{}, numberedCreate(w, "old-session"))
	if !next.Valid() || next == w.ac || w.nodes[roleC].r.SessionReady(w.ac) {
		t.Fatal("did not close the old session and attempt a new one")
	}
	if sent := w.net.requestsSent(); sent != 0 || w.published() != 0 {
		t.Fatalf("old session crossed to replacement: sent %d published %d reply %v", sent, w.published(), out.Code)
	}
	if out.Code != fsapi.IO || l.Observe(at) == nil {
		t.Fatalf("old session succeeded or released the reply: %v", out.Code)
	}
	if _, err := w.clients[roleC].LabOrigin(); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("replacement reopened the old binding: %v", err)
	}
}

func TestReviewLabOriginBarrierLost(t *testing.T) {
	w, l, from := reviewLabWorld(t, 84732)
	q := numberedCreate(w, "published")
	create := reviewLabStep(from, 1, 1)
	if got := l.Call(t.Context(), create, fsapi.Cred{}, q); got.Code != fsapi.OK || w.published() != 1 {
		t.Fatalf("CREATE: %v, published %d", got.Code, w.published())
	}
	// The RPC is lost after publication but before the matching Sync is
	// dispatched. The same A-C session stays alive throughout.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	end := reviewLabStep(from, 1, 2)
	barrier := fsapi.Command{Operation: fsapi.Sync, Mount: q.Mount, Object: q.Parent, Durability: fsapi.DirectoryDurability}
	if got := l.Call(ctx, end, fsapi.Cred{}, barrier); got.Code != fsapi.IO {
		t.Fatalf("lost Sync: %v", got.Code)
	}
	if l.Observe(end) == nil || l.Observe(create) == nil || !w.nodes[roleC].r.SessionReady(w.ac) {
		t.Fatal("unconfirmed barrier released, or test lost the session")
	}
	next := reviewLabStep(record.ControlHeader{}, 2, 1)
	if got := l.Call(t.Context(), next, fsapi.Cred{}, numberedCreate(w, "later")); got.Code != fsapi.IO ||
		w.net.requestsSent() != 1 || w.published() != 1 {
		t.Fatalf("local operation passed a failed forwarded RPC: %v", got.Code)
	}
}

func TestReviewLabOriginAcrossDenial(t *testing.T) {
	w, l, from := reviewLabWorld(t, 84733)
	q := numberedCreate(w, "one")
	var local record.ControlHeader
	start := reviewLabStep(from, 1, 1)
	first := l.Call(t.Context(), start, fsapi.Cred{}, q)
	if first.Code != fsapi.OK || first.Attr == nil {
		t.Fatalf("CREATE: %v", first.Code)
	}
	syncDir := fsapi.Command{Operation: fsapi.Sync, Mount: q.Mount, Object: q.Parent, Durability: fsapi.DirectoryDurability}
	reviewLabBarrier(t, l, start, syncDir, first.Attr.Object)
	denied := reviewLabStep(local, 2, 1)
	if got := l.Call(t.Context(), denied, fsapi.Cred{}, q); got.Code != fsapi.Exists || l.Observe(denied) != nil {
		t.Fatalf("known denial: %v", got.Code)
	}
	write := reviewLabStep(local, 3, 1)
	file := first.Attr.Object
	change := fsapi.Command{Operation: fsapi.Write, Mount: q.Mount, Object: file, Data: []byte("second slot")}
	if got := l.Call(t.Context(), write, fsapi.Cred{}, change); got.Code != fsapi.OK {
		t.Fatalf("write: %v", got.Code)
	}
	syncFile := fsapi.Command{Operation: fsapi.Sync, Mount: q.Mount, Object: file, Durability: fsapi.FileDurability}
	reviewLabBarrier(t, l, write, syncFile, q.Parent)
	reviewLabWire(t, w)
}

func reviewLabBarrier(t *testing.T, l *LabOrigin, start LabStep, syncCmd fsapi.Command, other fsapi.ObjectID) {
	t.Helper()
	next := reviewLabStep(start.From, start.XID, 2)
	bad := syncCmd
	bad.Object = other
	if got := l.Call(t.Context(), next, fsapi.Cred{}, bad); got.Code != fsapi.Invalid {
		t.Fatalf("wrong object: %v", got.Code)
	}
	bad = syncCmd
	bad.Durability = fsapi.DataDurability
	if got := l.Call(t.Context(), next, fsapi.Cred{}, bad); got.Code != fsapi.Invalid {
		t.Fatalf("weaker sync: %v", got.Code)
	}
	if got := l.Call(t.Context(), next, fsapi.Cred{UID: 9}, syncCmd); got.Code != fsapi.Invalid {
		t.Fatalf("changed credential: %v", got.Code)
	}
	if got := l.Call(t.Context(), next, fsapi.Cred{}, syncCmd); got.Code != fsapi.OK {
		t.Fatalf("required barrier: %v", got.Code)
	}
	post := reviewLabStep(start.From, start.XID, 3)
	attr := fsapi.Command{Operation: fsapi.Getattr, Mount: syncCmd.Mount, Object: syncCmd.Object}
	if got := l.Call(t.Context(), post, fsapi.Cred{}, attr); got.Code != fsapi.OK {
		t.Fatalf("post-op observation: %v", got.Code)
	}
	wrong := post
	wrong.ID = next.ID
	if l.Observe(next) == nil || l.Observe(wrong) == nil {
		t.Fatal("unconfirmed post-op attributes released the RPC")
	}
	if err := l.Observe(post); err != nil {
		t.Fatal(err)
	}
}

func reviewLabWire(t *testing.T, w *clientWorld) {
	t.Helper()
	s, err := w.clients[roleC].MutationSession()
	if err != nil {
		t.Fatal(err)
	}
	var numbers []uint64
	var scopes []origin.BarrierScope
	for _, wire := range w.r9Sent(roleC, roleA) {
		m, err := record.DecodeControl(wire.Body)
		if err != nil {
			continue
		}
		switch p := m.Payload.(type) {
		case record.Request:
			if p.Document.Internal == nil || p.Document.Internal.ID.Session != s {
				t.Fatal("request did not use C's exact numbered session")
			}
			numbers = append(numbers, p.Document.Internal.ID.Number)
		case record.BarrierRequest:
			scopes = append(scopes, origin.BarrierScope(p.Scope))
		}
	}
	if !slices.Equal(numbers, []uint64{1, 2, 3}) || !slices.Equal(scopes, []origin.BarrierScope{origin.DirectorySync, origin.FileSync}) ||
		w.published() != 2 {
		t.Fatalf("numbers %v scopes %v published %d", numbers, scopes, w.published())
	}
}
