package admin

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// Without an NFS hook, the default, "nfs" is an unrecognized operation
// exactly as before task 855: denied and audited, never answered; status
// replies carry no nfs key.
func TestNFSOffByDefault(t *testing.T) {
	c := testConfig(t)
	var mu sync.Mutex
	var events []Event
	c.Audit = func(_ context.Context, e Event) error { mu.Lock(); events = append(events, e); mu.Unlock(); return nil }
	testServer(t, c)
	response, err := call(t, c, Request{Operation: "nfs"})
	if err == nil || response.NFS != nil || !strings.Contains(err.Error(), "control denied or unsupported") {
		t.Fatalf("nfs answered without a hook: %+v %v", response, err)
	}
	mu.Lock()
	if len(events) != 1 || events[0].Operation != "nfs" || events[0].Outcome != "denied" {
		t.Fatalf("audit: %+v", events)
	}
	mu.Unlock()
	raw, err := encodeResponse(t, Response{Version: 1, Status: &Status{NodeID: "node"}})
	if err != nil || strings.Contains(raw, "nfs") {
		t.Fatalf("status reply changed: %s %v", raw, err)
	}
}

// With a hook, nfs is a Read-level observation: authorized like status,
// never audited as a control, refused by a read restriction, and it takes
// no control fields.
func TestNFSIsReadObservation(t *testing.T) {
	c := testConfig(t)
	c.NFS = func(context.Context) (NFS, error) {
		return NFS{Enabled: true, Listen: "192.0.2.1:20490", Client: "192.0.2.2", Epoch: 1, Serving: true, MaxConnections: 4, LogicalBytes: 64 << 20}, nil
	}
	var audited atomic.Bool
	c.Audit = func(context.Context, Event) error { audited.Store(true); return nil }
	testServer(t, c)
	response, err := call(t, c, Request{Operation: "nfs"})
	if err != nil || response.NFS == nil || !response.NFS.Serving || response.NFS.Client != "192.0.2.2" || response.Status != nil {
		t.Fatalf("nfs: %+v %v", response, err)
	}
	if audited.Load() {
		t.Fatal("a read observation was audited as a control")
	}
	if response, err := call(t, c, Request{Operation: "nfs", ExpectedNode: "x"}); err == nil || response.NFS != nil {
		t.Fatalf("nfs with control fields answered: %+v", response)
	}
	denied := testConfig(t)
	denied.NFS = c.NFS
	denied.Authorize = func(_ Peer, l Level) bool { return l != Read }
	testServer(t, denied)
	if response, err := call(t, denied, Request{Operation: "nfs"}); err == nil || response.NFS != nil {
		t.Fatalf("restricted read answered: %+v", response)
	}
	failing := testConfig(t)
	failing.NFS = func(context.Context) (NFS, error) { return NFS{}, context.DeadlineExceeded }
	testServer(t, failing)
	if response, err := call(t, failing, Request{Operation: "nfs"}); err == nil || response.NFS != nil {
		t.Fatalf("failing hook answered: %+v", response)
	}
}
