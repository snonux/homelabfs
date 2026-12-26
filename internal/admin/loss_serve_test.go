package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// W2: without Config.Loss every loss operation keeps the admin1.0 path:
// one denied event each (Read-level names included, since nothing admits
// them), and a request carrying loss document fields is an invalid frame,
// unaudited, as before.
func TestLossHookAbsentKeepsAdmin10(t *testing.T) {
	c := testConfig(t)
	var mu sync.Mutex
	var events []Event
	c.Audit = func(_ context.Context, e Event) error {
		mu.Lock()
		defer mu.Unlock()
		events = append(events, e)
		return nil
	}
	testServer(t, c)
	ops := []string{OpRecoveryEvidence, OpLossPreview, OpLossApprove, OpAcceptLoss, OpLossStatus, OpLossResume}
	for _, op := range ops {
		if _, err := call(t, c, Request{Operation: op}); err == nil || !strings.Contains(err.Error(), "control denied or unsupported") {
			t.Fatalf("%s without the hook: %v", op, err)
		}
	}
	if _, err := CallLoss(t.Context(), c.SocketPath, LossRequest{Version: 1, Operation: OpAcceptLoss, Plan: []byte("{}"), ConfirmVolume: "volume"}); err == nil || err.Error() != "invalid request" {
		t.Fatalf("loss document without the hook: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(events) != len(ops) {
		t.Fatalf("events %+v", events)
	}
	for i, e := range events {
		if e.Operation != ops[i] || e.Outcome != "denied" {
			t.Fatalf("event %d: %+v", i, e)
		}
	}
}

// W2: with Config.Loss the loss operations reach the hook with the
// kernel-observed peer and the strictly decoded request; documents larger
// than the admin1.0 frame pass; the hook's error is the response error and
// its reply comes back. Status and test-fault keep their own path.
func TestLossHookServesLossOperations(t *testing.T) {
	c := testConfig(t)
	var got []LossRequest
	var peers []Peer
	c.Loss = func(_ context.Context, p Peer, r LossRequest) (LossReply, error) {
		got, peers = append(got, r), append(peers, p)
		switch r.Operation {
		case OpRecoveryEvidence:
			return LossReply{Evidence: bytes.Repeat([]byte("e"), 64<<10)}, nil
		case OpLossStatus:
			s := "L3"
			return LossReply{Reached: &s}, nil
		}
		return LossReply{Uncertain: true}, errors.New("refused by hook")
	}
	testServer(t, c)
	reply, err := CallLoss(t.Context(), c.SocketPath, LossRequest{Version: 1, Operation: OpRecoveryEvidence, Closure: tUUID2})
	if err != nil || len(reply.Evidence) != 64<<10 {
		t.Fatalf("evidence: %d %v", len(reply.Evidence), err)
	}
	big := bytes.Repeat([]byte("p"), 32<<10)
	if _, err := CallLoss(t.Context(), c.SocketPath, LossRequest{Version: 1, Operation: OpAcceptLoss, Plan: big, Approval: []byte("a"),
		ConfirmVolume: "volume", ConfirmEvidence: strings.Repeat("ab", 32)}); err == nil || err.Error() != "refused by hook" {
		t.Fatalf("accept-loss: %v", err)
	}
	reply, err = CallLoss(t.Context(), c.SocketPath, LossRequest{Version: 1, Operation: OpLossStatus, Transition: tUUID3})
	if err != nil || reply.Reached == nil || *reply.Reached != "L3" {
		t.Fatalf("status: %+v %v", reply, err)
	}
	if len(got) != 3 || !bytes.Equal(got[1].Plan, big) || got[1].ConfirmVolume != "volume" || peers[0].UID != uint32(os.Geteuid()) {
		t.Fatalf("hook saw %d requests", len(got))
	}
	if r, err := call(t, c, Request{Operation: "status"}); err != nil || r.Status == nil || r.Loss != nil {
		t.Fatalf("status with the hook: %+v %v", r, err)
	}
	if _, err := CallLoss(t.Context(), c.SocketPath, LossRequest{Version: 1, Operation: "test-fault"}); err == nil {
		t.Fatal("CallLoss sent a non-loss operation")
	}
	// A loss frame with an unknown field is invalid and never reaches the hook.
	if _, err := rawCall(t, c.SocketPath, `{"version":1,"operation":"accept-loss","yes":true}`); err == nil || err.Error() != "invalid request" {
		t.Fatalf("unknown field: %v", err)
	}
	if len(got) != 3 {
		t.Fatal("hook reached by an invalid frame")
	}
}

// rawCall sends one raw frame and returns the decoded response error.
func rawCall(t *testing.T, path, frame string) (Response, error) {
	t.Helper()
	conn, err := dialPrivate(t.Context(), path, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(ioTimeout))
	if _, err := conn.Write([]byte(frame + "\n")); err != nil {
		t.Fatal(err)
	}
	raw, err := readFrameLimit(conn, maxLossFrame)
	if err != nil {
		t.Fatal(err)
	}
	var r Response
	if err := json.Unmarshal(raw, &r); err != nil {
		t.Fatal(err)
	}
	if r.Error != "" {
		return r, errors.New(r.Error)
	}
	return r, nil
}

// W2: the audit file takes canonical loss event lines next to admin1.0
// events, validates both on reopen, and refuses any other line.
func TestAuditRecordsLossLines(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(dir, "audit.jsonl")
	a, err := OpenAudit(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	step := "L2"
	line, err := EncodeLossEvent(LossEvent{Time: time.Unix(1, 0).UTC(), NodeID: "n", Operation: OpAcceptLoss, Outcome: LossApplied, Closure: tUUID2, Step: &step})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Record(t.Context(), Event{Operation: "test-fault", Outcome: "denied"}); err != nil {
		t.Fatal(err)
	}
	if err := a.RecordLine(t.Context(), line); err != nil {
		t.Fatal(err)
	}
	ev, _ := json.Marshal(Event{Operation: "unknown", Outcome: "denied"})
	if err := a.RecordLine(t.Context(), ev); err != nil {
		t.Fatalf("admin1.0 event line: %v", err)
	}
	for _, bad := range []string{`{"operation":"accept-loss","outcome":"uncertain","closure":"x","plan_sha256":null,"approval_sha256":null,"transition":null,"step":null}`,
		`{"x":1}`, `not json`, string(line) + "\n" + string(line)} {
		if err := a.RecordLine(t.Context(), []byte(bad)); err == nil {
			t.Fatalf("recorded %q", bad)
		}
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(name)
	if strings.Count(string(raw), "\n") != 3 {
		t.Fatalf("audit %s", raw)
	}
	a, err = OpenAudit(t.Context(), name)
	if err != nil {
		t.Fatalf("reopen with loss lines: %v", err)
	}
	_ = a.Close()
}

// W2 review round 1: Recovery-level loss operations are serialized like
// controls; Read-level ones are not held behind them.
func TestLossHookSerializesRecovery(t *testing.T) {
	c := testConfig(t)
	var inflight, peak atomic.Int32
	together := make(chan struct{}) // closed once two reads are in the hook
	var once sync.Once
	c.Loss = func(_ context.Context, _ Peer, r LossRequest) (LossReply, error) {
		n := inflight.Add(1)
		defer inflight.Add(-1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		if r.Operation != OpLossStatus {
			time.Sleep(50 * time.Millisecond)
			return LossReply{}, nil
		}
		// A read waits for a second one, for the callers need not come within
		// 50 ms of each other. If reads were serialized, none would come.
		if n >= 2 {
			once.Do(func() { close(together) })
		}
		select {
		case <-together:
		case <-time.After(30 * time.Second):
		}
		return LossReply{}, nil
	}
	testServer(t, c)
	run := func(op string) int32 {
		peak.Store(0)
		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() {
				if _, err := CallLoss(t.Context(), c.SocketPath, LossRequest{Version: 1, Operation: op}); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		return peak.Load()
	}
	if p := run(OpAcceptLoss); p != 1 {
		t.Fatalf("accept-loss ran %d at once", p)
	}
	if p := run(OpLossStatus); p < 2 {
		t.Fatalf("loss-status ran %d at once; reads are not serialized", p)
	}
}

// W2 review round 1: with the hook, an admin1.0 operation keeps its 16 KiB
// frame bound; only loss operations may use the larger one.
func TestLossHookKeepsAdmin10FrameBound(t *testing.T) {
	c := testConfig(t)
	c.Loss = func(context.Context, Peer, LossRequest) (LossReply, error) { return LossReply{}, nil }
	testServer(t, c)
	frame := `{"version":1,"operation":"status"` + strings.Repeat(" ", maxFrame) + `}`
	if _, err := rawCall(t, c.SocketPath, frame); err == nil || err.Error() != "invalid request frame" {
		t.Fatalf("oversized status: %v", err)
	}
	if _, err := rawCall(t, c.SocketPath, `{"version":1,"operation":"status"}`); err != nil {
		t.Fatal(err)
	}
}

// EW1b C1: without the emergencyadmin validator registered (this test
// binary does not link it), an EmergencyEvent line stays refused.
func TestAuditRefusesEmergencyLineWithoutValidator(t *testing.T) {
	if emergencyLine.Load() != nil {
		t.Skip("an emergency validator is linked into this test binary")
	}
	line := []byte(`{"time":"2026-12-13T10:00:00Z","peer":{"uid":7,"gid":0,"pid":0},"node_id":"n","operation":"emergency-apply","outcome":"denied","transition":null,"action":null,"plan_sha256":null,"approval_sha256":null,"approver":null,"not_before":null,"not_after":null}`)
	if err := validateAuditLine(line); err == nil {
		t.Fatal("emergency line accepted without a validator")
	}
}
