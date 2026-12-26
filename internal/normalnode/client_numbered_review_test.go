package normalnode

import (
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

func reviewNumbered(t *testing.T, w *clientWorld) func(uint64, fsapi.Command) *fsapi.Request {
	t.Helper()
	c := w.clients[roleC]
	s, err := c.MutationSession()
	if err != nil {
		t.Fatal(err)
	}
	return func(n uint64, q fsapi.Command) *fsapi.Request {
		t.Helper()
		return numberedRequest(t, c, fsapi.TransactionID{Session: s, Number: n}, fsapi.Cred{}, q)
	}
}

// A fresh attempt would now succeed. A denial must survive a different
// operation freeing the name and a new connection to A.
func TestReviewNumberedDenialAfterUnlink(t *testing.T) {
	w := newClientWorldWith(t, 3980, ClientOptions{Numbered: true})
	try := reviewNumbered(t, w)
	q := numberedCreate(w, "taken")
	w.file(roleC, q.Name)
	if code := w.code(try(1, q)); code != fsapi.Exists {
		t.Fatal(code)
	}
	if r := w.done(roleC, fsapi.Command{Operation: fsapi.Unlink, Parent: q.Parent, Name: q.Name}); r.Code != fsapi.OK {
		t.Fatal(r.Code)
	}
	w.net.settle()
	w.away(roleC, w.ac)
	w.net.settle()
	w.net.open(roleA, roleC)
	sent := w.net.requestsSent()
	if code := w.code(try(1, q)); code != fsapi.Exists || w.net.requestsSent() != sent {
		t.Fatalf("replayed denial %v, sent %d extra requests", code, w.net.requestsSent()-sent)
	}
	if code := w.code(try(2, q)); code != fsapi.OK || w.net.requestsSent() != sent+1 {
		t.Fatalf("fresh attempt %v, sent %d extra requests", code, w.net.requestsSent()-sent)
	}
}

func reviewNumberedReply(t *testing.T, w *clientWorld, r *fsapi.Request) fsapi.Result {
	t.Helper()
	if code := w.code(r); code != fsapi.OK {
		t.Fatal(code)
	}
	out, err := r.Completion().Wait(t.Context())
	if err != nil || out.Attr == nil {
		t.Fatalf("missing attributes %v, %v", out, err)
	}
	return out
}

func TestReviewNumberedWriteSnapshots(t *testing.T) {
	w := newClientWorldWith(t, 3981, ClientOptions{Numbered: true})
	try := reviewNumbered(t, w)
	obj := w.file(roleC, "bytes")
	q := fsapi.Command{Operation: fsapi.Write, Mount: obj.Home, Object: obj, Data: []byte("old")}
	first := try(1, q)
	q.Data[0] = 'x'
	out := reviewNumberedReply(t, w, first)
	original := *out.Attr
	*out.Attr = fsapi.Attr{}
	if code := w.code(try(1, q)); code != fsapi.Invalid {
		t.Fatalf("reused write buffer changed history: %v", code)
	}
	q.Data = []byte("replacement")
	later := reviewNumberedReply(t, w, try(2, q))
	if later.Attr.Size == original.Size {
		t.Fatal("size did not change")
	}
	q.Data = []byte("old")
	retry := reviewNumberedReply(t, w, try(1, q))
	if *retry.Attr != original || retry.Count != 3 || w.net.requestsSent() != 3 || w.published() != 3 {
		t.Fatalf("reply %v count %d, wanted %v, sent %d, published %d", *retry.Attr, retry.Count, original, w.net.requestsSent(), w.published())
	}
}

func TestReviewNumberedCloseMixedQueue(t *testing.T) {
	w := newClientWorldWith(t, 3982, ClientOptions{Numbered: true})
	try := reviewNumbered(t, w)
	old, next := numberedCreate(w, "old"), numberedCreate(w, "next")
	if w.code(try(1, old)) != fsapi.OK || w.code(try(2, old)) != fsapi.Exists {
		t.Fatal("missing success or denial")
	}
	held, _ := w.keepGrant(roleC)
	inflight := try(3, next)
	select {
	case <-held:
	case <-time.After(gcWait):
		t.Fatal("no grant")
	}
	queue := []*fsapi.Request{inflight, try(1, old), try(2, old), try(3, next), try(3, old), try(4, next)}
	if err := w.clients[roleC].Close(); err != nil {
		t.Fatal(err)
	}
	for i, want := range []fsapi.Errno{fsapi.IO, fsapi.OK, fsapi.Exists, fsapi.IO, fsapi.Invalid, fsapi.Unavailable} {
		if got := w.code(queue[i]); got != want {
			t.Errorf("call %d got %v want %v", i, got, want)
		}
	}
	if w.net.requestsSent() != 3 {
		t.Fatal("shutdown sent an extra request")
	}
}

func TestReviewNumberedSessionLoss(t *testing.T) {
	w := newClientWorldWith(t, 3983, ClientOptions{Numbered: true})
	try := reviewNumbered(t, w)
	q := numberedCreate(w, "missing")
	w.cutAt(1)
	if code := w.code(try(1, q)); code != fsapi.IO {
		t.Fatalf("lost request %v", code)
	}
	w.away(roleC, w.ac)
	w.net.settle()
	w.net.lose.set(nil)
	w.net.open(roleA, roleC)
	if code := w.code(try(1, q)); code != fsapi.IO {
		t.Fatalf("replayed uncertain request %v", code)
	}
	if code := w.code(try(2, q)); code != fsapi.Unavailable || w.net.requestsSent() != 1 {
		t.Fatalf("after uncertainty %v, sent %d", code, w.net.requestsSent())
	}
}

func TestReviewNumberedRejectBeforeDispatch(t *testing.T) {
	w := newClientWorldWith(t, 3984, ClientOptions{Numbered: true, Barriers: true})
	c := w.clients[roleC]
	s, err := c.MutationSession()
	if err != nil {
		t.Fatal(err)
	}
	root := w.rootOf(roleC)
	id := fsapi.TransactionID{Session: s, Number: 1}
	for _, q := range []fsapi.Command{
		{Operation: fsapi.Getattr, Mount: root.Home, Object: root},
		{Operation: fsapi.Unlink, Mount: root.Home, Parent: root, Name: "never"},
		{Operation: fsapi.Sync, Mount: root.Home, Object: root, Durability: fsapi.DirectoryDurability},
	} {
		r := fsapi.NewRequest(fsapi.Cred{})
		if err := c.DispatchNumbered(t.Context(), r, id, q); !errors.Is(err, fsapi.Unsupported) || completed(r) {
			t.Fatalf("operation %d: %v completed %v", q.Operation, err, completed(r))
		}
	}
	if w.code(reviewNumbered(t, w)(1, numberedCreate(w, "first"))) != fsapi.OK || w.net.requestsSent() != 1 {
		t.Fatal("refusal took a number or sent a request")
	}
}

// Reinstallation drops the old origin with an outstanding grant. Neither
// an already queued replay nor the next number may use the new origin.
func TestReviewNumberedQueuedAcrossInstall(t *testing.T) {
	w := newClientWorldWith(t, 3985, ClientOptions{Numbered: true})
	try := reviewNumbered(t, w)
	q := numberedCreate(w, "pending")
	held, _ := w.keepGrant(roleC)
	pending := try(1, q)
	select {
	case <-held:
	case <-time.After(gcWait):
		t.Fatal("no grant")
	}
	replay, next := try(1, q), try(2, q)
	if err := w.clients[roleC].repl.Install(w.authority); err != nil {
		t.Fatal(err)
	}
	if code := w.code(pending); code != fsapi.IO {
		t.Fatalf("pending grant: %v", code)
	}
	if w.code(replay) != fsapi.Stale || w.code(next) != fsapi.Stale || w.net.requestsSent() != 1 {
		t.Fatalf("replay %v next %v requests %d", w.code(replay), w.code(next), w.net.requestsSent())
	}
}
