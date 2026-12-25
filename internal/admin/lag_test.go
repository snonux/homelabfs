package admin

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// Without a ReplicationLag hook, the default, "replication-lag" is an
// unrecognized operation exactly as before R21: denied and audited, never
// answered with lag; status replies carry no lag key.
func TestReplicationLagOffByDefault(t *testing.T) {
	c := testConfig(t)
	var mu sync.Mutex
	var events []Event
	c.Audit = func(_ context.Context, e Event) error { mu.Lock(); events = append(events, e); mu.Unlock(); return nil }
	testServer(t, c)
	response, err := call(t, c, Request{Operation: "replication-lag"})
	if err == nil || response.ReplicationLag != nil || !strings.Contains(err.Error(), "control denied or unsupported") {
		t.Fatalf("lag answered without a hook: %+v %v", response, err)
	}
	mu.Lock()
	if len(events) != 1 || events[0].Operation != "replication-lag" || events[0].Outcome != "denied" {
		t.Fatalf("audit: %+v", events)
	}
	mu.Unlock()
	raw, err := encodeResponse(t, Response{Version: 1, Status: &Status{NodeID: "node"}})
	if err != nil || strings.Contains(raw, "replication_lag") {
		t.Fatalf("status reply changed: %s %v", raw, err)
	}
}

// With a hook, lag is a Read-level observation: authorized like status, not
// audited as a control, and refused by a read restriction.
func TestReplicationLagIsReadObservation(t *testing.T) {
	c := testConfig(t)
	c.ReplicationLag = func(context.Context) (ReplicationLag, error) {
		return ReplicationLag{Enabled: true, Passes: 3, Converged: true, Disconnected: []string{}, Entries: []LagEntry{{ReplicaNode: "r", State: "CURRENT", Causes: []string{}}}}, nil
	}
	var audited atomic.Bool
	c.Audit = func(context.Context, Event) error { audited.Store(true); return nil }
	testServer(t, c)
	response, err := call(t, c, Request{Operation: "replication-lag"})
	if err != nil || response.ReplicationLag == nil || !response.ReplicationLag.Converged || response.ReplicationLag.Entries[0].State != "CURRENT" || response.Status != nil {
		t.Fatalf("lag: %+v %v", response, err)
	}
	if audited.Load() {
		t.Fatal("a read observation was audited as a control")
	}
	denied := testConfig(t)
	denied.ReplicationLag = c.ReplicationLag
	denied.Authorize = func(_ Peer, l Level) bool { return l != Read }
	testServer(t, denied)
	if response, err := call(t, denied, Request{Operation: "replication-lag"}); err == nil || response.ReplicationLag != nil {
		t.Fatalf("restricted read answered: %+v", response)
	}
}

// A lag request takes no control fields, a failing hook reports no lag, and
// an observation beyond the admin frame bound is refused, not truncated.
func TestReplicationLagRefusals(t *testing.T) {
	c := testConfig(t)
	big := ReplicationLag{Enabled: true}
	for range 200 {
		big.Entries = append(big.Entries, LagEntry{ReplicaNode: strings.Repeat("r", 64), State: "BEHIND"})
	}
	var fail atomic.Bool
	fail.Store(true)
	c.ReplicationLag = func(context.Context) (ReplicationLag, error) {
		if fail.Load() {
			return ReplicationLag{}, context.DeadlineExceeded
		}
		return big, nil
	}
	testServer(t, c)
	for _, r := range []Request{{Operation: "replication-lag", Fault: "x"}, {Operation: "replication-lag", ExpectedNode: "node", ExpectedVolume: "volume", ExpectedGeneration: "generation"}} {
		if response, err := call(t, c, r); err == nil || !strings.Contains(err.Error(), "no control fields") || response.ReplicationLag != nil {
			t.Fatalf("lag request with control fields answered: %+v %v", response, err)
		}
	}
	if response, err := call(t, c, Request{Operation: "replication-lag"}); err == nil || response.ReplicationLag != nil {
		t.Fatalf("failed hook answered: %+v", response)
	}
	fail.Store(false)
	if response, err := call(t, c, Request{Operation: "replication-lag"}); err == nil || !strings.Contains(err.Error(), "exceeds") || response.ReplicationLag != nil {
		t.Fatalf("oversized lag: %+v %v", response, err)
	}
}

// Without the key the reply has no word about a retirement. With it an empty list of
// refused copies is there: an observer must be able to tell "none" from "not asked".
func TestReplicationLagRetirement(t *testing.T) {
	lag := ReplicationLag{Enabled: true}
	raw, err := encodeResponse(t, Response{Version: 1, ReplicationLag: &lag})
	if err != nil || strings.Contains(raw, "retirement") {
		t.Fatalf("%s %v", raw, err)
	}
	lag.Retirement = &Retirement{State: "OK", Through: 7, Refused: []string{}}
	raw, err = encodeResponse(t, Response{Version: 1, ReplicationLag: &lag})
	if want := `"retirement":{"state":"OK","through":7,"refused":[]}`; err != nil || !strings.Contains(raw, want) {
		t.Fatalf("%s %v, want %s", raw, err, want)
	}
}

func encodeResponse(t *testing.T, r Response) (string, error) {
	t.Helper()
	var b strings.Builder
	err := writeFrame(&b, r)
	return b.String(), err
}

// The marked journals (task cl5) come through the socket as they are, and a reply without one
// has none of their names.
func TestReplicationLagMarkedJournals(t *testing.T) {
	marked := []MarkedJournal{{StreamOrigin: "o", StreamJournal: "j", Mark: "short", When: "2026-12-25T00:00:00Z", Why: "w", EndsAt: 4}, {StreamOrigin: "o", StreamJournal: "k", Mark: "loss", When: "t", Why: "v"}}
	for _, with := range []bool{false, true} {
		c := testConfig(t)
		c.ReplicationLag = func(context.Context) (ReplicationLag, error) {
			l := ReplicationLag{Enabled: true, Disconnected: []string{}, Entries: []LagEntry{}}
			if with {
				l.Marked, l.MarkedOmitted, l.MarkedUnread = marked, 2, "u"
			}
			return l, nil
		}
		testServer(t, c)
		response, err := call(t, c, Request{Operation: "replication-lag"})
		if err != nil || response.ReplicationLag == nil {
			t.Fatalf("%+v %v", response, err)
		}
		raw, err := json.Marshal(response)
		if err != nil || strings.Contains(string(raw), "marked_journals") != with {
			t.Fatalf("%s %v", raw, err)
		}
		if l := response.ReplicationLag; with && (!slices.Equal(l.Marked, marked) || l.MarkedOmitted != 2 || l.MarkedUnread != "u") {
			t.Fatalf("%+v", l)
		}
	}
}
