package admin

import (
	"bytes"
	"context"
	"strings"
	"sync/atomic"
	"testing"
)

// metricsReply is a one-object reply of exactly n bytes.
func metricsReply(n int) []byte {
	const head, tail = `{"version":1,"exposition":"`, `"}`
	return []byte(head + strings.Repeat("x", n-len(head)-len(tail)) + tail)
}

// Without a hook, the default, "metrics" is denied and audited like every
// unknown name.
func TestMetricsOffByDefault(t *testing.T) {
	c := testConfig(t)
	var denied atomic.Int32
	c.Audit = func(_ context.Context, e Event) error {
		if e.Operation == "metrics" && e.Outcome == "denied" {
			denied.Add(1)
		}
		return nil
	}
	testServer(t, c)
	if raw, err := CallMetrics(t.Context(), c.SocketPath); err == nil || raw != nil || !strings.Contains(err.Error(), "control denied or unsupported") {
		t.Fatalf("answered without a hook: %s %v", raw, err)
	}
	if denied.Load() != 1 {
		t.Fatalf("%d denials audited", denied.Load())
	}
}

// With a hook, metrics is an unaudited Read-level observation whose reply
// passes unchanged up to exactly 1 MiB, also on a server with the
// accept-loss frame path. The bound of every other reply is unchanged.
func TestMetricsReply(t *testing.T) {
	for name, set := range map[string]func(*Config){"admin1.0": func(*Config) {}, "loss server": func(c *Config) {
		c.Loss = func(context.Context, Peer, LossRequest) (LossReply, error) { return LossReply{}, context.Canceled }
	}} {
		t.Run(name, func(t *testing.T) {
			c := testConfig(t)
			set(&c)
			reply := metricsReply(MaxMetricsReply)
			c.Metrics = func(context.Context) ([]byte, error) { return reply, nil }
			c.Audit = func(context.Context, Event) error { t.Error("a read was audited"); return nil }
			c.Status = func(context.Context) (Status, error) { return Status{NodeID: strings.Repeat("x", maxFrame)}, nil }
			testServer(t, c)
			got, err := CallMetrics(t.Context(), c.SocketPath)
			if err != nil || !bytes.Equal(got, reply) {
				t.Fatalf("%d bytes, %v", len(got), err)
			}
			if _, err := call(t, c, Request{Operation: "status"}); err == nil {
				t.Fatal("an oversized status reply was sent")
			}
		})
	}
}

// Control fields, a read restriction, a failing hook and a reply that is
// oversized or not one line answer an error, never part of a reply.
func TestMetricsRefusals(t *testing.T) {
	good := func(context.Context) ([]byte, error) { return metricsReply(64), nil }
	for name, set := range map[string]func(*Config){
		"restricted": func(c *Config) { c.Authorize = func(_ Peer, l Level) bool { return l != Read } },
		"failing": func(c *Config) {
			c.Metrics = func(context.Context) ([]byte, error) { return nil, context.DeadlineExceeded }
		},
		"oversized": func(c *Config) {
			c.Metrics = func(context.Context) ([]byte, error) { return metricsReply(MaxMetricsReply + 1), nil }
		},
		"two lines": func(c *Config) { c.Metrics = func(context.Context) ([]byte, error) { return []byte("{}\n{}"), nil } },
		"empty":     func(c *Config) { c.Metrics = func(context.Context) ([]byte, error) { return nil, nil } },
	} {
		t.Run(name, func(t *testing.T) {
			c := testConfig(t)
			c.Metrics = good
			set(&c)
			testServer(t, c)
			if raw, err := CallMetrics(t.Context(), c.SocketPath); err == nil || raw != nil {
				t.Fatalf("answered %s", raw)
			}
		})
	}
	c := testConfig(t)
	c.Metrics = good
	testServer(t, c)
	if _, err := call(t, c, Request{Operation: "metrics", ExpectedNode: "a", ExpectedVolume: "b", ExpectedGeneration: "c"}); err == nil || !strings.Contains(err.Error(), "no control fields") {
		t.Fatalf("control fields: %v", err)
	}
}
