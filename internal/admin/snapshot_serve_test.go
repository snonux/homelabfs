package admin

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type snapRefusal string

func (r snapRefusal) Error() string           { return "barrier: " + string(r) }
func (r snapRefusal) SnapshotRefusal() string { return string(r) }

// fakeSnapshot records the calls that reached the service.
type fakeSnapshot struct {
	mu     sync.Mutex
	calls  []string
	allow  []byte
	status SnapshotBarrierStatus
	err    error
}

func (f *fakeSnapshot) call(name string) (SnapshotBarrierStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, name)
	if f.err != nil {
		return SnapshotBarrierStatus{}, f.err
	}
	return f.status, nil
}

func (f *fakeSnapshot) BarrierRequest(_ context.Context, _, allow []byte) (SnapshotBarrierStatus, error) {
	f.mu.Lock()
	f.allow = allow
	f.mu.Unlock()
	return f.call("request")
}

func (f *fakeSnapshot) BarrierStatus(context.Context, string) (SnapshotBarrierStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "status")
	return f.status, nil
}

func (f *fakeSnapshot) BarrierHoldAck(context.Context, []byte) (SnapshotBarrierStatus, error) {
	return f.call("ack")
}

func (f *fakeSnapshot) BarrierRelease(_ context.Context, _ string, abort bool) (SnapshotBarrierStatus, error) {
	if abort {
		return f.call("abort")
	}
	return f.call("release")
}

func (f *fakeSnapshot) seen() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.calls, ",")
}

type auditTrail struct {
	mu     sync.Mutex
	events []Event
	fail   int // the event with this 1-based number fails
}

func (a *auditTrail) record(_ context.Context, e Event) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.events = append(a.events, e); len(a.events) == a.fail {
		return errors.New("audit file")
	}
	return nil
}

// trail renders "operation:outcome[:phase][:reason]" per event.
func (a *auditTrail) trail() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []string
	for _, e := range a.events {
		s := e.Operation + ":" + e.Outcome
		if e.Snapshot != nil {
			for _, v := range []string{e.Snapshot.Phase, e.Snapshot.Reason} {
				if v != "" {
					s += ":" + v
				}
			}
		}
		out = append(out, s)
	}
	return strings.Join(out, " ")
}

func snapConfig(t *testing.T) (Config, *fakeSnapshot, *auditTrail) {
	c := testConfig(t)
	f := &fakeSnapshot{status: SnapshotBarrierStatus{Set: snapSet, Phase: "REQUESTED", Step: "B0", Waiting: []SnapshotWaiting{}}}
	a := &auditTrail{}
	c.Snapshot, c.Audit = f, a.record
	return c, f, a
}

func snapDocs(t *testing.T) (request, allow, ack []byte) {
	t.Helper()
	request, e1 := EncodeSnapshotBarrierRequest(snapRequest())
	allow, e2 := EncodeSnapshotAllowlist(snapAllowlist())
	ack, e3 := EncodeSnapshotHoldAck(snapAck())
	if err := errors.Join(e1, e2, e3); err != nil {
		t.Fatal(err)
	}
	return request, allow, ack
}

// W10: without Config.Snapshot every reserved name keeps the admin1.0 path,
// one denied event each, and a request with document fields is invalid.
func TestSnapshotHookAbsentKeepsAdmin10(t *testing.T) {
	c := testConfig(t)
	a := &auditTrail{}
	c.Audit = a.record
	testServer(t, c)
	var want []string
	for _, op := range []string{OpSnapshotBarrierStatus, OpSnapshotBarrierRequest, OpSnapshotHoldAck, OpSnapshotBarrierRelease, OpRollbackPreview, OpBackupRelease} {
		if r, err := call(t, c, Request{Operation: op}); err == nil || !strings.Contains(err.Error(), "control denied or unsupported") || r.Snapshot != nil {
			t.Fatalf("%s without the hook: %+v %v", op, r, err)
		}
		want = append(want, op+":denied")
	}
	if _, err := CallSnapshot(t.Context(), c.SocketPath, SnapshotRequest{Operation: OpSnapshotBarrierStatus, Set: snapSet}); err == nil || err.Error() != "invalid request" {
		t.Fatalf("document fields without the hook: %v", err)
	}
	if got := a.trail(); got != strings.Join(want, " ") {
		t.Fatalf("audit %s", got)
	}
}

// W10: each operation reaches the service once, controls are bracketed in
// the audit with the set, phase, node and dataset, status is not audited,
// and an allowlist above the 16 KiB admin1.0 frame passes.
func TestSnapshotHookServesBarrierOperations(t *testing.T) {
	c, f, a := snapConfig(t)
	testServer(t, c)
	request, _, ack := snapDocs(t)
	big := bytes.Repeat([]byte("a"), MaxSnapshotAllowlist)
	for _, r := range []SnapshotRequest{
		{Operation: OpSnapshotBarrierRequest, Request: request, Allowlist: big},
		{Operation: OpSnapshotBarrierStatus, Set: snapSet},
		{Operation: OpSnapshotHoldAck, Ack: ack, ExpectedNode: "node", ExpectedVolume: "volume", ExpectedGeneration: "generation"},
		{Operation: OpSnapshotBarrierRelease, Set: snapSet},
		{Operation: OpSnapshotBarrierRelease, Set: snapSet, Abort: true},
	} {
		reply, err := CallSnapshot(t.Context(), c.SocketPath, r)
		if err != nil || reply.Refusal != "" || reply.Status == nil || reply.Status.Set != snapSet || reply.Status.Phase != "REQUESTED" {
			t.Fatalf("%s: %+v %v", r.Operation, reply, err)
		}
	}
	if got := f.seen(); got != "request,status,ack,release,abort" || !bytes.Equal(f.allow, big) {
		t.Fatalf("service saw %s, %d allowlist bytes", got, len(f.allow))
	}
	want := "snapshot-barrier-request:requested snapshot-barrier-request:applied:REQUESTED snapshot-hold-ack:requested snapshot-hold-ack:applied:REQUESTED " +
		"snapshot-barrier-release:requested snapshot-barrier-release:applied:REQUESTED snapshot-barrier-release:requested snapshot-barrier-release:applied:REQUESTED"
	if got := a.trail(); got != want {
		t.Fatalf("audit\nwant %s\ngot  %s", want, got)
	}
	for i, e := range a.events {
		if e.Snapshot.Set != snapSet || e.NodeID != "node" || e.Peer.UID == 0 && e.Peer.PID == nil {
			t.Fatalf("event %d: %+v", i, e)
		}
	}
	if e := a.events[2].Snapshot; e.Node != snapNode || e.Dataset != snapAck().Dataset {
		t.Fatalf("hold-ack event %+v", e)
	}
}

// W10: a refusal is answered with its reason and audited as rejected with
// that reason; an unnamed failure carries no refusal.
func TestSnapshotRefusalNamesItsReason(t *testing.T) {
	c, f, a := snapConfig(t)
	testServer(t, c)
	f.err = snapRefusal("set-reused")
	r := SnapshotRequest{Operation: OpSnapshotBarrierRelease, Set: snapSet, Abort: true}
	if reply, err := CallSnapshot(t.Context(), c.SocketPath, r); err == nil || reply.Refusal != "set-reused" || reply.Status != nil {
		t.Fatalf("refusal: %+v %v", reply, err)
	}
	f.err = errors.New("log write")
	if reply, err := CallSnapshot(t.Context(), c.SocketPath, r); err == nil || reply.Refusal != "" {
		t.Fatalf("failure: %+v %v", reply, err)
	}
	want := "snapshot-barrier-release:requested snapshot-barrier-release:rejected:REQUESTED:set-reused " +
		"snapshot-barrier-release:requested snapshot-barrier-release:rejected:REQUESTED:error"
	if got := a.trail(); got != want {
		t.Fatalf("audit\nwant %s\ngot  %s", want, got)
	}
}

// W10 negatives: an unauthorized peer, a foreign target and a failed intent
// record never reach the service; a failed completion record is reported.
func TestSnapshotControlsFailClosed(t *testing.T) {
	control := SnapshotRequest{Operation: OpSnapshotBarrierRelease, Set: snapSet, Abort: true}
	t.Run("read-only policy", func(t *testing.T) {
		c, f, a := snapConfig(t)
		c.Authorize = func(_ Peer, l Level) bool { return l == Read }
		testServer(t, c)
		if _, err := CallSnapshot(t.Context(), c.SocketPath, control); err == nil || err.Error() != "control denied or unsupported" {
			t.Fatal(err)
		}
		if _, err := CallSnapshot(t.Context(), c.SocketPath, SnapshotRequest{Operation: OpSnapshotBarrierStatus, Set: snapSet}); err != nil {
			t.Fatal(err)
		}
		if f.seen() != "status" || a.trail() != "snapshot-barrier-release:denied" {
			t.Fatalf("service %q audit %q", f.seen(), a.trail())
		}
	})
	t.Run("no read", func(t *testing.T) {
		c, f, a := snapConfig(t)
		c.Authorize = func(Peer, Level) bool { return false }
		testServer(t, c)
		if _, err := CallSnapshot(t.Context(), c.SocketPath, SnapshotRequest{Operation: OpSnapshotBarrierStatus, Set: snapSet}); err == nil || err.Error() != "permission denied" {
			t.Fatal(err)
		}
		if f.seen() != "" || a.trail() != "" {
			t.Fatalf("service %q audit %q", f.seen(), a.trail())
		}
	})
	t.Run("foreign target", func(t *testing.T) {
		c, f, a := snapConfig(t)
		testServer(t, c)
		r := control
		r.ExpectedNode, r.ExpectedVolume, r.ExpectedGeneration = "node", "volume", "other"
		if _, err := CallSnapshot(t.Context(), c.SocketPath, r); err == nil {
			t.Fatal("a foreign target was served")
		}
		if f.seen() != "" || a.trail() != "snapshot-barrier-release:denied" || a.events[0].ExpectedGeneration != "other" {
			t.Fatalf("service %q audit %+v", f.seen(), a.events)
		}
	})
	t.Run("intent not recorded", func(t *testing.T) {
		c, f, a := snapConfig(t)
		a.fail = 1
		testServer(t, c)
		if _, err := CallSnapshot(t.Context(), c.SocketPath, control); err == nil || !strings.Contains(err.Error(), "audit unavailable") || f.seen() != "" {
			t.Fatalf("%v, service %q", err, f.seen())
		}
	})
	t.Run("completion not recorded", func(t *testing.T) {
		c, f, a := snapConfig(t)
		a.fail = 2
		testServer(t, c)
		if _, err := CallSnapshot(t.Context(), c.SocketPath, control); err == nil || !strings.Contains(err.Error(), "audit completion failed") || f.seen() != "abort" {
			t.Fatalf("%v, service %q", err, f.seen())
		}
	})
}

// W10: an effect that used up the request's time is still audited as done.
func TestSnapshotCompletionOutlivesTheRequest(t *testing.T) {
	c, _, a := snapConfig(t)
	c.Audit = func(ctx context.Context, e Event) error { return errors.Join(ctx.Err(), a.record(ctx, e)) }
	s := &Server{config: c}
	ctx, cancel := context.WithCancel(t.Context())
	s.config.Snapshot = cancelingSnapshot{c.Snapshot.(*fakeSnapshot), cancel}
	r := s.snapshotControl(ctx, Peer{}, SnapshotRequest{Operation: OpSnapshotBarrierRelease, Set: snapSet, Abort: true}, true)
	if r.Error != "" || r.Snapshot == nil || r.Snapshot.Status == nil || ctx.Err() == nil {
		t.Fatalf("%+v", r)
	}
}

// cancelingSnapshot ends the request's context while the effect runs.
type cancelingSnapshot struct {
	*fakeSnapshot
	cancel func()
}

func (c cancelingSnapshot) BarrierRelease(ctx context.Context, set string, abort bool) (SnapshotBarrierStatus, error) {
	c.cancel()
	return c.fakeSnapshot.BarrierRelease(ctx, set, abort)
}

// W10 negatives on the wire: foreign, missing, duplicate, null and unknown
// fields never reach the service; the two names not served stay denied; and
// every other operation keeps its 16 KiB frame bound.
func TestSnapshotWireIsStrict(t *testing.T) {
	c, f, a := snapConfig(t)
	testServer(t, c)
	status := `{"version":1,"operation":"snapshot-barrier-status","set":"` + snapSet + `"`
	release := `{"version":1,"operation":"snapshot-barrier-release","set":"` + snapSet + `"`
	for name, frame := range map[string]string{
		"no set":           `{"version":1,"operation":"snapshot-barrier-status"}`,
		"bad set":          `{"version":1,"operation":"snapshot-barrier-status","set":"x"}`,
		"foreign field":    status + `,"abort":true}`,
		"target on a read": status + `,"expected_node":"node","expected_volume":"volume","expected_generation":"generation"}`,
		"partial target":   release + `,"expected_node":"node"}`,
		"duplicate":        release + `,"abort":false,"abort":true}`,
		"null":             release + `,"abort":null}`,
		"unknown":          release + `,"yes":true}`,
		"case variant":     release + `,"Abort":true}`,
		"version":          strings.Replace(release, `"version":1`, `"version":2`, 1) + `}`,
		"no allowlist":     `{"version":1,"operation":"snapshot-barrier-request","request":"e30="}`,
		"trailing data":    release + `} {}`,
	} {
		if _, err := rawCall(t, c.SocketPath, frame); err == nil || err.Error() != "invalid request" {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if f.seen() != "" || a.trail() != "" {
		t.Fatalf("service %q audit %q", f.seen(), a.trail())
	}
	if _, err := call(t, c, Request{Operation: OpBackupRelease}); err == nil {
		t.Fatal("backup-release was served without its hook")
	}
	if got := a.trail(); got != "backup-release:denied" {
		t.Fatalf("audit %s", got)
	}
	for _, op := range []string{"status", OpAcceptLoss} {
		frame := `{"version":1,"operation":"` + op + `"` + strings.Repeat(" ", maxFrame) + `}`
		if _, err := rawCall(t, c.SocketPath, frame); err == nil || err.Error() != "invalid request frame" {
			t.Fatalf("oversized %s: %v", op, err)
		}
	}
	if r, err := call(t, c, Request{Operation: "status"}); err != nil || r.Status == nil || r.Snapshot != nil {
		t.Fatalf("status with the hook: %+v %v", r, err)
	}
}

// ab5: rollback-preview is a read that shows nothing and says which parts it
// lacks. It reaches no service; without the hook it stays denied and audited
// (TestSnapshotHookAbsent).
func TestRollbackPreviewNamesTheMissingParts(t *testing.T) {
	c, f, a := snapConfig(t)
	testServer(t, c)
	r, err := CallSnapshot(t.Context(), c.SocketPath, SnapshotRequest{Operation: OpRollbackPreview})
	if err == nil || r.Refusal != "preview-unavailable" || r.Status != nil {
		t.Fatalf("%+v %v", r, err)
	}
	for _, part := range []string{"evidence report", "restore validation", "survey", "nothing"} {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("the refusal does not name %q: %v", part, err)
		}
	}
	if _, err := rawCall(t, c.SocketPath, `{"version":1,"operation":"rollback-preview","set":"`+snapSet+`"}`); err == nil || err.Error() != "invalid request" {
		t.Fatalf("with a field: %v", err)
	}
	narrow, _, _ := snapConfig(t)
	narrow.Authorize = func(Peer, Level) bool { return false }
	testServer(t, narrow)
	if r, err := CallSnapshot(t.Context(), narrow.SocketPath, SnapshotRequest{Operation: OpRollbackPreview}); err == nil || err.Error() != "permission denied" || r.Refusal != "" {
		t.Fatalf("without the level: %+v %v", r, err)
	}
	if f.seen() != "" || a.trail() != "" {
		t.Fatalf("service %q audit %q", f.seen(), a.trail())
	}
}

// W10: the real audit file takes snapshot events and validates them on
// reopening.
func TestAuditFileKeepsSnapshotEvents(t *testing.T) {
	c, _, _ := snapConfig(t)
	name := filepath.Join(filepath.Dir(c.SocketPath), "audit.jsonl")
	log, err := OpenAudit(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	c.Audit = log.Record
	testServer(t, c)
	if _, err := CallSnapshot(t.Context(), c.SocketPath, SnapshotRequest{Operation: OpSnapshotBarrierRelease, Set: snapSet}); err != nil {
		t.Fatal(err)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := OpenAudit(t.Context(), name)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if err := again.Close(); err != nil {
		t.Fatal(err)
	}
}
