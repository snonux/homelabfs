package normalnode

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

func numberedCreate(w *clientWorld, name string) fsapi.Command {
	root := w.rootOf(roleC)
	return fsapi.Command{Operation: fsapi.Create, Mount: root.Home, Parent: root, Name: name, Mode: 0644, Flags: clientFlags}
}

func numberedRequest(t *testing.T, c *Client, id record.RequestID, cred fsapi.Cred, q fsapi.Command) *fsapi.Request {
	t.Helper()
	r := fsapi.NewRequest(cred)
	if err := c.DispatchNumbered(t.Context(), r, id, q); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestClientNumberedCreate(t *testing.T) {
	w := newClientWorldWith(t, 3920, ClientOptions{Numbered: true})
	c := w.clients[roleC]
	session, err := c.MutationSession()
	if err != nil {
		t.Fatal(err)
	}
	id := record.RequestID{Session: session, Number: 1}
	q := numberedCreate(w, "once")
	a := numberedRequest(t, c, id, fsapi.Cred{}, q)
	b := numberedRequest(t, c, id, fsapi.Cred{}, q)
	if w.code(a) != fsapi.OK || w.code(b) != fsapi.OK {
		t.Fatal("failed create or replay")
	}
	first, _ := a.Completion().Wait(t.Context())
	second, _ := b.Completion().Wait(t.Context())
	if first.Attr == nil || !reflect.DeepEqual(first, second) || w.net.requestsSent() != 1 || w.published() != 1 {
		t.Fatalf("first %v second %v sent %d published %d", first, second, w.net.requestsSent(), w.published())
	}
	w.net.mu.Lock()
	defer w.net.mu.Unlock()
	for _, frame := range w.net.sent {
		ctrl, err := record.DecodeControl(frame.Body)
		if err != nil {
			continue
		}
		if req, ok := ctrl.Payload.(record.Request); ok {
			if got := req.Document.Internal.ID; got != id {
				t.Fatalf("wire ID %v want %v", got, id)
			}
			return
		}
	}
	t.Fatal("no REQUEST")
}

func TestClientNumberedDenial(t *testing.T) {
	w := newClientWorldWith(t, 3921, ClientOptions{Numbered: true})
	c := w.clients[roleC]
	s, err := c.MutationSession()
	if err != nil {
		t.Fatal(err)
	}
	q := numberedCreate(w, "reserved")
	run := func(n uint64, cred fsapi.Cred, q fsapi.Command) fsapi.Errno {
		return w.code(numberedRequest(t, c, record.RequestID{Session: s, Number: n}, cred, q))
	}
	if run(1, fsapi.Cred{}, q) != fsapi.OK || run(2, fsapi.Cred{}, q) != fsapi.Exists {
		t.Fatal("expected second create to be denied")
	}
	if run(1, fsapi.Cred{}, numberedCreate(w, "another")) != fsapi.Invalid || run(2, fsapi.Cred{UID: 12}, q) != fsapi.Invalid {
		t.Fatal("changed claim")
	}
	if run(2, fsapi.Cred{}, q) != fsapi.Exists || run(1, fsapi.Cred{}, q) != fsapi.OK || w.net.requestsSent() != 2 {
		t.Fatal("lost prior response")
	}
}

func TestClientNumberedForeignAndOff(t *testing.T) {
	w := newClientWorldWith(t, 3922, ClientOptions{Numbered: true})
	s, err := w.clients[roleC].MutationSession()
	if err != nil {
		t.Fatal(err)
	}
	off := newClientWorldWith(t, 3923, ClientOptions{})
	if _, err := off.clients[roleC].MutationSession(); !errors.Is(err, fsapi.Unsupported) {
		t.Fatal(err)
	}
	for _, c := range []*Client{w.clients[roleB], off.clients[roleC]} {
		err := c.DispatchNumbered(t.Context(), fsapi.NewRequest(fsapi.Cred{}), record.RequestID{Session: s, Number: 1}, numberedCreate(w, "other"))
		if !errors.Is(err, fsapi.Stale) && !errors.Is(err, fsapi.Unsupported) {
			t.Fatalf("foreign session %v", err)
		}
	}
	if w.net.requestsSent()+off.net.requestsSent() != 0 {
		t.Fatal("sent outside its session")
	}
}

func TestClientNumberedSameAuthorityReinstalled(t *testing.T) {
	w := newClientWorldWith(t, 3924, ClientOptions{Numbered: true})
	c := w.clients[roleC]
	s, err := c.MutationSession()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.repl.Install(w.authority); err != nil {
		t.Fatal(err)
	}
	if _, err := c.MutationSession(); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("session survived install: %v", err)
	}
	err = c.DispatchNumbered(t.Context(), fsapi.NewRequest(fsapi.Cred{}), record.RequestID{Session: s, Number: 1}, numberedCreate(w, "late"))
	if !errors.Is(err, fsapi.Stale) || w.net.requestsSent() != 0 {
		t.Fatalf("submitted into new generation: %v", err)
	}
}

func TestClientNumberedReplyTimeout(t *testing.T) {
	w := newClientWorldWith(t, 3925, ClientOptions{Numbered: true, ReplyTimeout: 500 * time.Millisecond})
	c := w.clients[roleC]
	session, err := c.MutationSession()
	if err != nil {
		t.Fatal(err)
	}
	id := record.RequestID{Session: session, Number: 1}
	q := numberedCreate(w, "hang")
	held, deliver := w.keepGrant(roleC)
	a := numberedRequest(t, c, id, fsapi.Cred{}, q)
	b := numberedRequest(t, c, id, fsapi.Cred{}, q)
	grant := <-held
	if got := w.code(a); got != fsapi.IO {
		t.Fatalf("no reply: %v", got)
	}
	if got := w.code(b); got != fsapi.IO {
		t.Errorf("same claim in doubt, retry answered %v", got)
	}
	deliver(grant)
	w.until("numbered request finishes", w.quiescent)
	if w.net.requestsSent() != 1 || w.published() != 1 {
		t.Fatal("late grant lost or repeated")
	}
}

func TestClientNumberedNoEviction(t *testing.T) {
	w := newClientWorldWith(t, 3926, ClientOptions{Numbered: true})
	c := w.clients[roleC]
	s, err := c.MutationSession()
	if err != nil {
		t.Fatal(err)
	}
	q := numberedCreate(w, "same")
	run := func(n uint64) fsapi.Errno {
		return w.code(numberedRequest(t, c, record.RequestID{Session: s, Number: n}, fsapi.Cred{}, q))
	}
	if run(2) != fsapi.Invalid || run(1) != fsapi.OK {
		t.Fatal("gap took first number")
	}
	for n := uint64(2); n <= maxNumberedRequests; n++ {
		if code := run(n); code != fsapi.Exists {
			t.Fatalf("denied %d: %v", n, code)
		}
	}
	if run(maxNumberedRequests+1) != fsapi.NoSpace || run(1) != fsapi.OK || run(2) != fsapi.Exists || w.net.requestsSent() != maxNumberedRequests {
		t.Fatal("forgot an old ID or allowed another request")
	}
}

func TestClientNumberedSingleInstallOnly(t *testing.T) {
	for _, opts := range []ClientOptions{{Numbered: true, Retirement: true}, {Numbered: true, Checkpoints: &ClientCheckpoints{}}} {
		cfg := ReplicationConfig{Client: &opts, Roles: &RoleConfig{}, Carrier: &CarrierOptions{}}
		if _, err := new(Node).prepareClient(cfg); err == nil {
			t.Fatal("numbered history with retirement or checkpoints")
		}
	}
}
