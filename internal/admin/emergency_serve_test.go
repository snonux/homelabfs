package admin

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeEmergency struct {
	mu    sync.Mutex
	peers []Peer
	raws  []string
}

func (f *fakeEmergency) Level(op string) (Level, bool) {
	switch op {
	case "emergency-status":
		return Read, true
	case "emergency-apply":
		return Recovery, true
	}
	return 0, false
}

func (f *fakeEmergency) Serve(_ context.Context, p Peer, raw []byte) (json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.peers, f.raws = append(f.peers, p), append(f.raws, string(raw))
	if strings.Contains(string(raw), "emergency-apply") {
		return json.RawMessage(`{"refused":true}`), errors.New("emergency: refused")
	}
	return json.RawMessage(`{"registry_installed":false}`), nil
}

// EW1: with Config.Emergency the operations the service names reach it
// with the kernel-observed peer and the raw frame, frames larger than the
// admin1.0 bound included; its reply and error come back. Names it does
// not know and status keep the admin1.0 path.
func TestEmergencyHookServesItsOperations(t *testing.T) {
	c := testConfig(t)
	f := &fakeEmergency{}
	c.Emergency = f
	var events []Event
	var mu sync.Mutex
	c.Audit = func(_ context.Context, e Event) error {
		mu.Lock()
		defer mu.Unlock()
		events = append(events, e)
		return nil
	}
	testServer(t, c)
	reply, err := CallEmergency(t.Context(), c.SocketPath, []byte(`{"operation":"emergency-status","version":1}`))
	if err != nil || string(reply) != `{"registry_installed":false}` {
		t.Fatalf("status: %s %v", reply, err)
	}
	big := `{"operation":"emergency-apply","plan":"` + strings.Repeat("A", 64<<10) + `","version":1}`
	reply, err = CallEmergency(t.Context(), c.SocketPath, []byte(big))
	if err == nil || err.Error() != "emergency: refused" || string(reply) != `{"refused":true}` {
		t.Fatalf("apply: %s %v", reply, err)
	}
	f.mu.Lock()
	if len(f.raws) != 2 || f.raws[1] != big || f.peers[0].UID != uint32(os.Geteuid()) {
		t.Fatalf("hook saw %d frames, peers %+v", len(f.raws), f.peers)
	}
	f.mu.Unlock()
	if r, err := call(t, c, Request{Operation: "status"}); err != nil || r.Status == nil || r.Emergency != nil {
		t.Fatalf("status: %+v %v", r, err)
	}
	if _, err := call(t, c, Request{Operation: "emergency-resume"}); err == nil || !strings.Contains(err.Error(), "control denied or unsupported") {
		t.Fatalf("unknown name: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(events) != 1 || events[0].Operation != "emergency-resume" || events[0].Outcome != "denied" {
		t.Fatalf("events %+v", events)
	}
}

// Negative: without Config.Emergency an emergency frame is the admin1.0
// path: a bare name is denied and audited, a frame with document fields
// is an invalid request.
func TestEmergencyHookAbsentKeepsAdmin10(t *testing.T) {
	c := testConfig(t)
	var events []Event
	var mu sync.Mutex
	c.Audit = func(_ context.Context, e Event) error {
		mu.Lock()
		defer mu.Unlock()
		events = append(events, e)
		return nil
	}
	testServer(t, c)
	if _, err := CallEmergency(t.Context(), c.SocketPath, []byte(`{"operation":"emergency-status","version":1}`)); err == nil || !strings.Contains(err.Error(), "control denied or unsupported") {
		t.Fatalf("bare name: %v", err)
	}
	if _, err := CallEmergency(t.Context(), c.SocketPath, []byte(`{"operation":"emergency-apply","plan":"x","version":1}`)); err == nil || err.Error() != "invalid request" {
		t.Fatalf("document: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(events) != 1 || events[0].Outcome != "denied" {
		t.Fatalf("events %+v", events)
	}
}

// Reachability (EW1 review round 1): the client refuses a socket its own
// UID does not own, before connecting, so a policy-listed recovery UID
// (never the daemon UID) cannot use CallEmergency or CallLoss today: the
// service sees nothing and no audit line is written. Simulated as root by
// giving the socket, then also its directory, to another UID.
func TestEmergencyClientRefusesNonOwnerSocket(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root to give the socket to another uid")
	}
	c := testConfig(t)
	f := &fakeEmergency{}
	c.Emergency = f
	var events []Event
	var mu sync.Mutex
	c.Audit = func(_ context.Context, e Event) error {
		mu.Lock()
		defer mu.Unlock()
		events = append(events, e)
		return nil
	}
	testServer(t, c)
	if err := os.Lchown(c.SocketPath, 4242, 4242); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Lchown(c.SocketPath, 0, 0) })
	for _, frame := range []string{`{"operation":"emergency-status","version":1}`, `{"operation":"emergency-apply","version":1}`} {
		if _, err := CallEmergency(t.Context(), c.SocketPath, []byte(frame)); err == nil || err.Error() != "admin socket must be owned mode 0600" {
			t.Fatalf("non-owner client: %v", err)
		}
	}
	if _, err := CallLoss(t.Context(), c.SocketPath, LossRequest{Version: 1, Operation: OpAcceptLoss}); err == nil || err.Error() != "admin socket must be owned mode 0600" {
		t.Fatalf("non-owner loss client: %v", err)
	}
	// On a real layout the control directory belongs to the daemon too, and
	// the client refuses it first (privateParent), before the socket.
	dir := filepath.Dir(c.SocketPath)
	if err := os.Lchown(dir, 4242, 4242); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Lchown(dir, 0, 0) })
	if _, err := CallEmergency(t.Context(), c.SocketPath, []byte(`{"operation":"emergency-apply","version":1}`)); err == nil || err.Error() != "admin directory must be owned mode 0700" {
		t.Fatalf("non-owner directory: %v", err)
	}
	if _, err := CallLoss(t.Context(), c.SocketPath, LossRequest{Version: 1, Operation: OpAcceptLoss}); err == nil || err.Error() != "admin directory must be owned mode 0700" {
		t.Fatalf("non-owner directory, loss client: %v", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	mu.Lock()
	defer mu.Unlock()
	if len(f.raws) != 0 || len(events) != 0 {
		t.Fatalf("service saw %d frames, audit %+v", len(f.raws), events)
	}
}

// Recovery-level emergency operations are serialized with controls; reads
// are not (EW1 review round 1, NON-BLOCKING 3).
func TestEmergencyHookSerializesRecovery(t *testing.T) {
	c := testConfig(t)
	f := &fakeEmergency{}
	c.Emergency = f
	s := testServer(t, c)
	s.control.Lock()
	done := make(chan error, 1)
	go func() {
		_, err := CallEmergency(context.Background(), c.SocketPath, []byte(`{"operation":"emergency-apply","version":1}`))
		done <- err
	}()
	if _, err := CallEmergency(t.Context(), c.SocketPath, []byte(`{"operation":"emergency-status","version":1}`)); err != nil {
		s.control.Unlock()
		t.Fatalf("read blocked by the control lock: %v", err)
	}
	select {
	case err := <-done:
		s.control.Unlock()
		t.Fatalf("recovery operation not serialized: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	s.control.Unlock()
	if err := <-done; err == nil || err.Error() != "emergency: refused" {
		t.Fatalf("apply after unlock: %v", err)
	}
}
