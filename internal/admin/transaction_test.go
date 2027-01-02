package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

const renameLine = `{"version":1,"operation":"transaction","volume":"` + inspectVolume + `","number":4,"do":"rename","from":"/a/b","to":"/c"}`

func renameRequest() TransactionRequest {
	return TransactionRequest{Volume: inspectVolume, Number: 4, Do: TransactRename, From: "/a/b", To: "/c"}
}

// transactConfig is a server with the hook, which counts its calls.
func transactConfig(t *testing.T, hook func(context.Context, TransactionRequest) (Transaction, error)) (Config, *atomic.Int32, *auditTrail) {
	c, calls, a := testConfig(t), &atomic.Int32{}, &auditTrail{}
	c.VolumeID, c.Audit = inspectVolume, a.record
	c.Transact = func(ctx context.Context, peer Peer, r TransactionRequest) (Transaction, error) {
		if peer.UID != uint32(os.Geteuid()) {
			t.Errorf("the hook got the peer %+v", peer)
		}
		calls.Add(1)
		return hook(ctx, r)
	}
	return c, calls, a
}

func says(state, reason string) func(context.Context, TransactionRequest) (Transaction, error) {
	return func(_ context.Context, r TransactionRequest) (Transaction, error) {
		return Transaction{Number: r.Number, State: state, Reason: reason, Claimed: true}, nil
	}
}

// The exact request, answer and audit, also on a server that reads its requests another way.
func TestTransactionOnTheWire(t *testing.T) {
	for name, more := range map[string]func(*Config){"plain": func(*Config) {}, "beside backup release": func(c *Config) { c.BackupRelease = &BackupReleaseHook{} }} {
		t.Run(name, func(t *testing.T) {
			c, _, a := transactConfig(t, says(TransactionCommitted, ""))
			more(&c)
			testServer(t, c)
			if got, want := raws(t, c, renameLine), `{"version":1,"transaction":{"number":4,"state":"committed","claimed":true}}`; got != want {
				t.Fatalf("\n%s\n%s", got, want)
			}
			if got, err := CallTransaction(t.Context(), c.SocketPath, renameRequest()); err != nil || got != (Transaction{Number: 4, State: TransactionCommitted, Claimed: true}) {
				t.Fatalf("%+v, %v", got, err)
			}
			if got := a.trail(); got != "transaction:requested transaction:applied transaction:requested transaction:applied" {
				t.Fatalf("%q", got)
			}
			before := TransactionAudit{Number: 4, Do: TransactRename, From: "/a/b", To: "/c"}
			after := before
			after.State = TransactionCommitted
			if x, y := a.events[0], a.events[1]; *x.Transaction != before || *y.Transaction != after || x.ExpectedVolume != inspectVolume || x.Peer.UID != uint32(os.Geteuid()) {
				t.Fatalf("%+v, %+v", x, y)
			}
		})
	}
}

func TestTransactionOffByDefaultAndDenied(t *testing.T) {
	c, _, a := transactConfig(t, nil)
	c.Transact = nil
	testServer(t, c)
	if got, err := CallTransaction(t.Context(), c.SocketPath, renameRequest()); err == nil || err.Error() != "invalid request" {
		t.Fatalf("%+v, %v", got, err)
	}
	if a.trail() != "" {
		t.Fatal(a.trail())
	}
	for name, x := range map[string]struct {
		change func(*Config, *auditTrail)
		trail  string
	}{
		"another volume": {func(c *Config, _ *auditTrail) { c.VolumeID = resyncReplica }, "transaction:denied"},
		"all but control": {func(c *Config, _ *auditTrail) {
			c.Authorize = func(_ Peer, l Level) bool { return l != Control }
		}, "transaction:denied"},
		"audit failed": {func(_ *Config, a *auditTrail) { a.fail = 1 }, "transaction:requested"},
	} {
		c, calls, a := transactConfig(t, says(TransactionCommitted, ""))
		x.change(&c, a)
		testServer(t, c)
		got, err := CallTransaction(t.Context(), c.SocketPath, renameRequest())
		if err == nil || !strings.Contains(err.Error(), "control denied") || got != (Transaction{}) || calls.Load() != 0 || a.trail() != x.trail {
			t.Errorf("%s: %+v, %v, %d calls, %s", name, got, err, calls.Load(), a.trail())
		}
	}
}

// Both ends take nothing but an exact request.
func TestTransactionStrictRequest(t *testing.T) {
	c, calls, _ := transactConfig(t, says(TransactionCommitted, ""))
	testServer(t, c)
	line := func(change func(map[string]any)) string {
		m := map[string]any{}
		if err := json.Unmarshal([]byte(renameLine), &m); err != nil {
			t.Fatal(err)
		}
		change(m)
		raw, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	set := func(k string, v any) func(map[string]any) { return func(m map[string]any) { m[k] = v } }
	for name, change := range map[string]func(map[string]any){
		"another version": set("version", 2), "no number": func(m map[string]any) { delete(m, "number") }, "number 0": set("number", 0), "no volume": set("volume", ""),
		"another word": set("do", "remove"), "one path": func(m map[string]any) { delete(m, "to") }, "more": set("session", inspectVolume), "a false replace": set("replace", false),
		"no generation": set("generation", ""), "a generation that is none": set("generation", "second"),
		"a link that replaces": func(m map[string]any) { m["do"], m["replace"] = "link", true }, "a status with paths": set("do", "status"),
		"a relative path": set("from", "a"), "the root": set("to", "/"), "up": set("to", "/a/../b"), "here": set("to", "/./b"), "two slashes": set("to", "/a//b"), "a slash at the end": set("to", "/a/"),
		"a zero byte": set("to", "/a\x00"), "a long name": set("to", "/"+strings.Repeat("n", 256)), "a long path": set("to", strings.Repeat("/nnnnnnn", 129)),
	} {
		if got := raws(t, c, line(change)); got != `{"version":1,"error":"invalid request"}` {
			t.Errorf("%s: %s", name, got)
		}
	}
	for name, r := range map[string]TransactionRequest{
		"nothing": {}, "no number": {Volume: inspectVolume, Do: TransactStatus}, "not UTF-8": {Volume: inspectVolume, Number: 1, Do: TransactLink, From: "/a", To: "/\xff"},
	} {
		if _, err := CallTransaction(t.Context(), "/nowhere", r); err == nil || !strings.Contains(err.Error(), "admin: ") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("%d calls", calls.Load())
	}
	if got := raws(t, c, line(set("replace", true))); !strings.Contains(got, `"committed"`) {
		t.Error(got)
	}
	if got := raws(t, c, line(set("generation", inspectVolume))); !strings.Contains(got, `"committed"`) {
		t.Error(got)
	}
	longest := strings.Repeat("/"+strings.Repeat("\x01", 127), 8) // each byte takes six in JSON
	if _, err := CallTransaction(t.Context(), c.SocketPath, TransactionRequest{Volume: inspectVolume, Number: 1, Do: TransactRename, From: longest, To: longest, Replace: true}); err != nil {
		t.Error(err)
	}
}

// Each end is answered and audited as itself, and an answer that is none is an outcome that nobody knows.
func TestTransactionOutcomes(t *testing.T) {
	fails := func(err error) func(context.Context, TransactionRequest) (Transaction, error) {
		return func(context.Context, TransactionRequest) (Transaction, error) { return Transaction{Number: 4}, err }
	}
	another := func(_ context.Context, r TransactionRequest) (Transaction, error) {
		return Transaction{Number: r.Number + 1, State: TransactionCommitted}, nil
	}
	floor := func(n uint64) func(context.Context, TransactionRequest) (Transaction, error) {
		return func(_ context.Context, r TransactionRequest) (Transaction, error) {
			return Transaction{Number: r.Number, State: TransactionRetired, RetiredThrough: n}, nil
		}
	}
	for _, x := range []struct {
		do            string
		hook          func(context.Context, TransactionRequest) (Transaction, error)
		outcome, says string
	}{
		{TransactLink, says(TransactionCommitted, ""), "applied", ""},
		{TransactLink, says(TransactionRefused, "exists"), "rejected", ""},
		{TransactCancel, says(TransactionAborted, "cancelled"), "applied", ""},
		{TransactCancel, says(TransactionCommitted, ""), "unchanged", ""},
		{TransactLink, says(TransactionAborted, "changed"), "rejected", ""},
		{TransactStatus, says(TransactionCommitted, ""), "unchanged", ""},
		{TransactStatus, says(TransactionPending, ""), "uncertain", ""},
		{TransactLink, says(TransactionUnknown, "undecided"), "uncertain", ""},
		{TransactLink, floor(9), "unchanged", ""},
		{TransactRetire, floor(4), "applied", ""},
		{TransactRetire, floor(3), "uncertain", "not given up"},
		{TransactRetire, says(TransactionCommitted, ""), "uncertain", "does not answer retire"},
		{TransactLink, says("done", ""), "uncertain", "not known here"},
		{TransactLink, another, "uncertain", "another transaction"},
		{TransactLink, fails(errors.New("this node is not A")), "rejected", "this node is not A"},
		{TransactLink, fails(fmt.Errorf("the wait: %w", ErrUncertain)), "uncertain", "outcome unknown"},
	} {
		c, _, a := transactConfig(t, x.hook)
		testServer(t, c)
		r := TransactionRequest{Version: 1, Operation: OpTransaction, Volume: inspectVolume, Number: 4, Do: x.do}
		if x.do == TransactLink {
			r.From, r.To = "/a", "/b"
		}
		raw, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		var got Response
		if err := json.Unmarshal([]byte(raws(t, c, string(raw))), &got); err != nil {
			t.Fatal(err)
		}
		if (got.Error == "") != (x.says == "") || !strings.Contains(got.Error, x.says) || (got.Error == "") != (got.Transaction != nil) {
			t.Errorf("%s %s: %+v", x.do, x.outcome, got)
		}
		if got := a.trail(); got != "transaction:requested transaction:"+x.outcome {
			t.Errorf("%s %s: %s", x.do, x.says, got)
		}
	}
	c, calls, a := transactConfig(t, says(TransactionCommitted, ""))
	a.fail = 2
	testServer(t, c)
	if got, err := CallTransaction(t.Context(), c.SocketPath, renameRequest()); err == nil || !strings.Contains(err.Error(), "outcome unknown; ask again (audit completion failed") || calls.Load() != 1 || got != (Transaction{}) {
		t.Fatalf("%+v, %v", got, err)
	}
}

// One rename runs at a time, a second one is refused at once, a status goes beside it, and the end of the server cancels the first.
func TestTransactionOneAtATime(t *testing.T) {
	in := make(chan struct{})
	c, calls, _ := transactConfig(t, func(ctx context.Context, r TransactionRequest) (Transaction, error) {
		if r.Do == TransactStatus {
			return Transaction{Number: r.Number, State: TransactionPending}, nil
		}
		close(in)
		<-ctx.Done()
		return Transaction{Number: r.Number, State: TransactionUnknown}, nil
	})
	s, err := Listen(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	first := make(chan error, 1)
	go func() {
		_, err := CallTransaction(t.Context(), c.SocketPath, renameRequest())
		first <- err
	}()
	<-in
	if _, err := CallTransaction(t.Context(), c.SocketPath, renameRequest()); err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatal(err)
	}
	if got, err := CallTransaction(t.Context(), c.SocketPath, TransactionRequest{Volume: inspectVolume, Number: 1, Do: TransactStatus}); err != nil || got.State != TransactionPending {
		t.Fatal(got, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-first; err != nil || calls.Load() != 2 {
		t.Fatal(err, calls.Load())
	}
}
