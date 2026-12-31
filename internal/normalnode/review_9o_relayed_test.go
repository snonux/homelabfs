package normalnode

import (
	"context"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// relayed9o runs WRITE "old" to f and then to g as one call that A passed on, on the session that is up now.
func (w *labMountWorld) relayed9o(f, g fsapi.ObjectID) <-chan [2]fsapi.Errno {
	w.t.Helper()
	var codes [2]fsapi.Errno
	w.mount.Serve(func(ctx context.Context, record []byte) []byte {
		for i, o := range []fsapi.ObjectID{f, g} {
			codes[i] = w.mount.call(ctx, fsapi.Cred{}, fsapi.Command{Operation: fsapi.Write, Mount: w.root.Home, Object: o, Data: []byte("old")}).Code
		}
		return record
	})
	h, err := w.clients[roleC].labHeader()
	if err != nil {
		w.t.Fatal(err)
	}
	out := make(chan [2]fsapi.Errno, 1)
	go func() { w.mount.answer(h.Session, nil); out <- codes }()
	return out
}

// news9o writes "new" as a client of C that asks again.
func (w *labMountWorld) news9o(o fsapi.ObjectID) {
	w.t.Helper()
	q := fsapi.Command{Operation: fsapi.Write, Object: o, Data: []byte("new")}
	r := w.do(q)
	for end := time.Now().Add(gcWait); r.Code == fsapi.Unavailable && time.Now().Before(end); r = w.do(q) {
		time.Sleep(time.Millisecond)
	}
	if r.Code != fsapi.OK {
		w.t.Fatal(r.Code)
	}
}

// The session is lost at each message of a call that A passed on, and comes back at once. What a client of C writes then stays, whatever step the
// call was at, for both of its changes.
func TestReview9oEachMessageOfAPassedOnCall(t *testing.T) {
	lost := int64(0)
	for k := int64(1); k <= 16; k++ {
		w := newTakeoverMount(t, 90400+uint64(k))
		f, g := w.file("f"), w.file("g")
		w.net.settle()
		seen := w.cutAt(k)
		out := w.relayed9o(f, g)
		for end := time.Now().Add(gcWait); seen() < k && len(out) == 0 && time.Now().Before(end); {
			time.Sleep(time.Millisecond)
		}
		if seen() < k {
			break
		}
		lost = k
		w.net.lose.set(nil)
		w.net.settle()
		w.ac = w.net.open(roleA, roleC)
		w.news9o(f)
		w.news9o(g)
		var codes [2]fsapi.Errno
		select {
		case codes = <-out:
		case <-time.After(gcWait):
			t.Fatalf("message %d: the call does not end", k)
		}
		time.Sleep(3 * mountRoomPoll)
		for i, o := range []fsapi.ObjectID{f, g} {
			if r := w.ok(fsapi.Command{Operation: fsapi.Read, Object: o, Size: 64}); string(r.Data) != "new" {
				t.Errorf("message %d: file %d has %q over an answered write; the call: %v", k, i, r.Data, codes)
			}
		}
		if n := w.clients[roleC].open.Load(); n != 0 {
			t.Errorf("message %d: %d in doubt", k, n)
		}
		t.Logf("message %d: %v", k, codes)
	}
	if lost < 6 {
		t.Errorf("only %d messages", lost)
	}
}

// The call waits in C's queue behind a change of C's own client, which is in doubt when the session ends. On the next session it is not begun.
func TestReview9oAPassedOnCallInTheQueue(t *testing.T) {
	w := newTakeoverMount(t, 90430)
	f, g := w.file("f"), w.file("g")
	w.net.settle()
	c := w.clients[roleC]
	held, _ := w.keepGrant(roleC)
	first := w.begins(fsapi.Command{Operation: fsapi.Mkdir, Parent: w.root, Name: "first", Mode: 0o755})
	<-held // and it is lost
	out := w.relayed9o(f, g)
	w.until("the call in the queue", func() bool { return len(c.queue) == 1 })
	w.away(roleC, w.ac)
	w.net.lose.set(nil)
	w.net.settle()
	w.ac = w.net.open(roleA, roleC)
	w.news9o(f)
	w.news9o(g)
	select {
	case codes := <-out:
		if codes != [2]fsapi.Errno{fsapi.Unavailable, fsapi.Unavailable} {
			t.Errorf("the call in the queue: %v", codes)
		}
	case <-time.After(gcWait):
		t.Fatal("the call does not end")
	}
	if r := w.told("the first change", first); r.Code != fsapi.OK { // C's own: it is asked for again
		t.Error(r.Code)
	}
	for _, o := range []fsapi.ObjectID{f, g} {
		if r := w.ok(fsapi.Command{Operation: fsapi.Read, Object: o, Size: 64}); string(r.Data) != "new" {
			t.Errorf("%q", r.Data)
		}
	}
}
