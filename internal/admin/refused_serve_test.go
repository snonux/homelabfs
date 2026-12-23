package admin

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// refusedConfig is a server with the hook for the end of a refused stage. calls counts its
// calls, and those that may give up the claim count 100.
func refusedConfig(t *testing.T, err error) (Config, *atomic.Int32, *auditTrail) {
	c, calls, a := testConfig(t), &atomic.Int32{}, &auditTrail{}
	c.Audit = a.record
	c.EndRefused = func(_ context.Context, stage uint64, alone bool) error {
		if stage != 7 {
			t.Error("stage", stage)
		}
		calls.Add(1)
		if alone {
			calls.Add(99)
		}
		return err
	}
	return c, calls, a
}

func refusedRequest(alone bool) CSIRefusedRequest {
	return CSIRefusedRequest{Stage: 7, Confirm: CSIRefusedConfirmation("volume", 7, alone), ExpectedNode: "node", ExpectedVolume: "volume", ExpectedGeneration: "generation"}
}

// TestRefusedEndOffByDefault: without the hook the name is an unknown operation as before.
func TestRefusedEndOffByDefault(t *testing.T) {
	c, _, a := refusedConfig(t, nil)
	c.EndRefused = nil
	testServer(t, c)
	if r, err := call(t, c, Request{Operation: OpCSIRefusedEnd}); err == nil || !strings.Contains(err.Error(), "control denied or unsupported") || r.CSIRefused != nil {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := CallCSIRefusedEnd(t.Context(), c.SocketPath, refusedRequest(true)); err == nil || err.Error() != "invalid request" {
		t.Fatal(err)
	}
	if got := a.trail(); got != "csi-refused-end:denied" {
		t.Fatal(got)
	}
}

// TestRefusedEndServed: every outcome is answered and audited as itself, with the stage and
// what the operator stated.
func TestRefusedEndServed(t *testing.T) {
	for _, alone := range []bool{false, true} {
		for outcome, hook := range map[string]error{"applied": nil, "rejected": errors.New("not refused"), "uncertain": fmt.Errorf("no answer: %w", ErrUncertain)} {
			c, calls, a := refusedConfig(t, hook)
			testServer(t, c)
			got, err := CallCSIRefusedEnd(t.Context(), c.SocketPath, refusedRequest(alone))
			if (err == nil) != (hook == nil) || err == nil && got.Stage != 7 || err != nil && err.Error() != hook.Error() {
				t.Fatalf("%s: %+v %v", outcome, got, err)
			}
			if n := calls.Load(); n != 1 && !alone || n != 100 && alone {
				t.Fatal(outcome, alone, n)
			}
			if got := a.trail(); got != "csi-refused-end:requested csi-refused-end:"+outcome {
				t.Fatal(got)
			}
			for _, e := range a.events {
				if e.CSIRefused == nil || *e.CSIRefused != (CSIRefusedAudit{Stage: 7, NoOtherHost: alone}) || e.ExpectedVolume != "volume" {
					t.Fatalf("event %+v", e)
				}
			}
		}
	}
}

// TestRefusedEndDenied: the hook is not reached without a confirmation of exactly this
// stage, the exact target or the Control level, nor if the intent cannot be recorded.
func TestRefusedEndDenied(t *testing.T) {
	for name, change := range map[string]func(*Config, *CSIRefusedRequest, *auditTrail){
		"no confirmation": func(_ *Config, r *CSIRefusedRequest, _ *auditTrail) { r.Confirm = "" },
		"another stage's": func(_ *Config, r *CSIRefusedRequest, _ *auditTrail) { r.Stage = 8 },
		"another volume's": func(_ *Config, r *CSIRefusedRequest, _ *auditTrail) {
			r.Confirm = CSIRefusedConfirmation("other", 7, true)
		},
		"more than that":     func(_ *Config, r *CSIRefusedRequest, _ *auditTrail) { r.Confirm += "." },
		"part of a target":   func(_ *Config, r *CSIRefusedRequest, _ *auditTrail) { r.ExpectedGeneration = "" },
		"another generation": func(_ *Config, r *CSIRefusedRequest, _ *auditTrail) { r.ExpectedGeneration = "older" },
		"all but control": func(c *Config, _ *CSIRefusedRequest, _ *auditTrail) {
			c.Authorize = func(_ Peer, l Level) bool { return l != Control }
		},
		"audit failed": func(_ *Config, _ *CSIRefusedRequest, a *auditTrail) { a.fail = 1 },
	} {
		c, calls, a := refusedConfig(t, nil)
		r := refusedRequest(true)
		change(&c, &r, a)
		testServer(t, c)
		if _, err := CallCSIRefusedEnd(t.Context(), c.SocketPath, r); err == nil || !strings.Contains(err.Error(), "denied") {
			t.Errorf("%s: %v", name, err)
		}
		if calls.Load() != 0 {
			t.Error(name, "reached the hook")
		}
	}
	c, calls, a := refusedConfig(t, nil)
	a.fail = 2
	testServer(t, c)
	if _, err := CallCSIRefusedEnd(t.Context(), c.SocketPath, refusedRequest(false)); err == nil || !strings.Contains(err.Error(), "audit completion failed") || calls.Load() != 1 {
		t.Fatal(err, calls.Load())
	}
}

// TestRefusedEndStrictRequest: a malformed request reaches neither the hook nor the audit.
func TestRefusedEndStrictRequest(t *testing.T) {
	c, calls, a := refusedConfig(t, nil)
	testServer(t, c)
	head := `{"version":1,"operation":"csi-refused-end",`
	rest := `"confirm":"` + CSIRefusedConfirmation("volume", 7, false) + `","expected_node":"node","expected_volume":"volume","expected_generation":"generation"`
	for _, raw := range []string{
		head + rest + `}`,
		head + `"stage":0,` + rest + `}`,
		head + `"stage":-7,` + rest + `}`,
		head + `"stage":"7",` + rest + `}`,
		head + `"stage":7,"stage":7,` + rest + `}`,
		head + `"Stage":7,` + rest + `}`,
		head + `"stage":7,"force":true,` + rest + `}`,
		`{"version":2,"operation":"csi-refused-end","stage":7,` + rest + `}`,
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
	if calls.Load() != 0 || a.trail() != "" {
		t.Fatal(calls.Load(), a.trail())
	}
}
