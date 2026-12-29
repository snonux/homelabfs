package admin

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// claimConfig is a server with the claim hook; made counts its calls.
func claimConfig(t *testing.T, state string, err error) (Config, *atomic.Int32, *auditTrail) {
	c, made, a := testConfig(t), &atomic.Int32{}, &auditTrail{}
	c.Audit = a.record
	c.ProvisionClaim = func(context.Context) (CSIClaim, error) { made.Add(1); return CSIClaim{State: state}, err }
	return c, made, a
}

func claimRequest() CSIClaimRequest {
	return CSIClaimRequest{Confirm: CSIClaimConfirmation("volume"), ExpectedNode: "node", ExpectedVolume: "volume", ExpectedGeneration: "generation"}
}

// TestClaimHookAbsentKeepsAdmin10: without the hook the name is an unknown
// operation, denied and audited once, and its own field makes a request invalid.
func TestClaimHookAbsentKeepsAdmin10(t *testing.T) {
	c, _, a := claimConfig(t, CSIClaimCreated, nil)
	c.ProvisionClaim = nil
	testServer(t, c)
	if r, err := call(t, c, Request{Operation: OpCSIClaimProvision}); err == nil || !strings.Contains(err.Error(), "control denied or unsupported") || r.CSIClaim != nil {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := CallCSIClaim(t.Context(), c.SocketPath, claimRequest()); err == nil || err.Error() != "invalid request" {
		t.Fatal(err)
	}
	if got := a.trail(); got != "csi-claim-provision:denied" {
		t.Fatal(got)
	}
}

// TestClaimServed: every outcome of the hook is answered and audited as itself.
func TestClaimServed(t *testing.T) {
	for _, x := range []struct {
		state   string
		err     error
		outcome string
	}{
		{CSIClaimCreated, nil, "applied"},
		{CSIClaimExists, nil, "unchanged"},
		{"", errors.New("claim lost"), "rejected"},
		{"", fmt.Errorf("no answer: %w", ErrUncertain), "uncertain"},
	} {
		c, made, a := claimConfig(t, x.state, x.err)
		testServer(t, c)
		got, err := CallCSIClaim(t.Context(), c.SocketPath, claimRequest())
		if (err == nil) != (x.err == nil) || got.State != x.state || made.Load() != 1 {
			t.Fatalf("%s: %+v %v", x.outcome, got, err)
		}
		if err != nil && err.Error() != x.err.Error() {
			t.Fatal(err)
		}
		if got := a.trail(); got != "csi-claim-provision:requested csi-claim-provision:"+x.outcome {
			t.Fatal(got)
		}
		for _, e := range a.events {
			if e.Peer.UID != uint32(os.Geteuid()) || e.ExpectedVolume != "volume" || e.VolumeID != "volume" {
				t.Fatalf("event %+v", e)
			}
		}
		// Other operations are served as before.
		if r, err := call(t, c, Request{Operation: "status"}); err != nil || r.Status == nil {
			t.Fatal(r, err)
		}
	}
}

// TestClaimDenied: the hook is not reached without the confirmation, the exact
// target or the Control level, nor if the intent cannot be recorded.
func TestClaimDenied(t *testing.T) {
	for name, change := range map[string]func(*Config, *CSIClaimRequest, *auditTrail){
		"no confirmation":  func(_ *Config, r *CSIClaimRequest, _ *auditTrail) { r.Confirm = "" },
		"another volume's": func(_ *Config, r *CSIClaimRequest, _ *auditTrail) { r.Confirm = CSIClaimConfirmation("other") },
		"no target": func(_ *Config, r *CSIClaimRequest, _ *auditTrail) {
			r.ExpectedNode, r.ExpectedVolume, r.ExpectedGeneration = "", "", ""
		},
		"part of a target":   func(_ *Config, r *CSIClaimRequest, _ *auditTrail) { r.ExpectedGeneration = "" },
		"another generation": func(_ *Config, r *CSIClaimRequest, _ *auditTrail) { r.ExpectedGeneration = "older" },
		"read level only": func(c *Config, _ *CSIClaimRequest, _ *auditTrail) {
			c.Authorize = func(_ Peer, l Level) bool { return l == Read }
		},
		"all but control": func(c *Config, _ *CSIClaimRequest, _ *auditTrail) {
			c.Authorize = func(_ Peer, l Level) bool { return l != Control }
		},
		"audit failed": func(_ *Config, _ *CSIClaimRequest, a *auditTrail) { a.fail = 1 },
	} {
		c, made, a := claimConfig(t, CSIClaimCreated, nil)
		r := claimRequest()
		change(&c, &r, a)
		testServer(t, c)
		if got, err := CallCSIClaim(t.Context(), c.SocketPath, r); err == nil || got.State != "" || !strings.Contains(err.Error(), "denied") {
			t.Errorf("%s: %+v %v", name, got, err)
		}
		if made.Load() != 0 {
			t.Error(name, "reached the hook")
		}
		want := "csi-claim-provision:denied"
		if name == "audit failed" {
			want = "csi-claim-provision:requested"
		}
		if got := a.trail(); got != want {
			t.Errorf("%s: audit %s", name, got)
		}
	}
}

// TestClaimCompletionAuditFails: the effect is reported as uncertain.
func TestClaimCompletionAuditFails(t *testing.T) {
	c, made, a := claimConfig(t, CSIClaimCreated, nil)
	a.fail = 2
	testServer(t, c)
	if _, err := CallCSIClaim(t.Context(), c.SocketPath, claimRequest()); err == nil || !strings.Contains(err.Error(), "audit completion failed") || made.Load() != 1 {
		t.Fatal(err, made.Load())
	}
}

// TestClaimStrictRequest: unknown, duplicate, null and foreign fields never reach
// the hook or the audit.
func TestClaimStrictRequest(t *testing.T) {
	c, made, a := claimConfig(t, CSIClaimCreated, nil)
	testServer(t, c)
	target := `"confirm":"first claim of volume","expected_node":"node","expected_volume":"volume","expected_generation":"generation"`
	for _, raw := range []string{
		`{"version":2,"operation":"csi-claim-provision",` + target + `}`,
		`{"version":1,"operation":"csi-claim-provision","enabled":true,` + target + `}`,
		`{"version":1,"operation":"csi-claim-provision","force":true,` + target + `}`,
		`{"version":1,"operation":"csi-claim-provision","confirm":"x",` + target + `}`,
		`{"version":1,"operation":"csi-claim-provision","Confirm":"x",` + target + `}`,
		`{"version":1,"operation":"csi-claim-provision","confirm":null}`,
		`{"version":1,"operation":"csi-claim-provision",` + target + `} {}`,
	} {
		conn, err := net.Dial("unix", c.SocketPath)
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		if _, err := conn.Write([]byte(raw + "\n")); err != nil {
			t.Fatal(err)
		}
		answer, err := readFrame(conn)
		if err != nil || !strings.Contains(string(answer), "invalid request") {
			t.Errorf("%s: %s %v", raw, answer, err)
		}
		_ = conn.Close()
	}
	if made.Load() != 0 || a.trail() != "" {
		t.Fatal(made.Load(), a.trail())
	}
}

// TestClaimSlowStore: the hook gets less time than the connection has, so that its
// answer still arrives.
func TestClaimSlowStore(t *testing.T) {
	c, _, a := claimConfig(t, "", nil)
	c.ProvisionClaim = func(ctx context.Context) (CSIClaim, error) {
		<-ctx.Done()
		return CSIClaim{}, errors.Join(ErrUncertain, ctx.Err())
	}
	testServer(t, c)
	if _, err := CallCSIClaim(t.Context(), c.SocketPath, claimRequest()); err == nil || !strings.Contains(err.Error(), ErrUncertain.Error()) {
		t.Fatal(err)
	}
	if got := a.trail(); got != "csi-claim-provision:requested csi-claim-provision:uncertain" {
		t.Fatal(got)
	}
}

// TestClaimAnsweredLate: a store and an audit that together take longer than the connection's
// first deadline. The caller still hears that the claim may be there (8m5, run r4 of K2).
func TestClaimAnsweredLate(t *testing.T) {
	c, _, a := claimConfig(t, "", nil)
	c.Audit = func(ctx context.Context, e Event) error {
		if e.Outcome == "uncertain" {
			time.Sleep(ioTimeout - claimTimeout + 100*time.Millisecond)
		}
		return a.record(ctx, e)
	}
	c.ProvisionClaim = func(ctx context.Context) (CSIClaim, error) {
		<-ctx.Done()
		return CSIClaim{}, errors.Join(ErrUncertain, ctx.Err())
	}
	testServer(t, c)
	_, err := CallCSIClaim(t.Context(), c.SocketPath, claimRequest())
	if err == nil || errors.Is(err, ErrNoAnswer) || !strings.Contains(err.Error(), ErrUncertain.Error()) {
		t.Fatal(err)
	}
}

// TestClaimWithoutAnswer: a server that ends the connection may have made the
// claim. A read that got nothing is no malformed frame.
func TestClaimWithoutAnswer(t *testing.T) {
	path := testConfig(t).SocketPath
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	replies := make(chan string, 8)
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			_, _ = readFrame(conn)
			select {
			case reply := <-replies:
				_, _ = conn.Write([]byte(reply))
			default:
			}
			_ = conn.Close()
		}
	}()
	for _, reply := range []string{`{"version":1,"csi_cl`, "garbage\n", `{"version":2}` + "\n", `{"version":1}` + "\n", "\xff\n"} {
		replies <- reply
		if _, err := CallCSIClaim(t.Context(), path, claimRequest()); !errors.Is(err, ErrUncertain) {
			t.Errorf("%q: %v", reply, err)
		}
	}
	_, err = CallCSIClaim(t.Context(), path, claimRequest())
	if !errors.Is(err, ErrUncertain) || !errors.Is(err, ErrNoAnswer) || strings.Contains(err.Error(), "newline") {
		t.Fatal(err)
	}
	_, err = CallCSIRefusedEnd(t.Context(), path, CSIRefusedRequest{Stage: 1})
	if !errors.Is(err, ErrUncertain) || !errors.Is(err, ErrNoAnswer) {
		t.Fatal(err)
	}
	// Nothing was asked to change here, so nothing is uncertain.
	if _, err = Call(t.Context(), path, Request{Version: 1, Operation: "status"}); !errors.Is(err, ErrNoAnswer) || errors.Is(err, ErrUncertain) {
		t.Fatal(err)
	}
}
