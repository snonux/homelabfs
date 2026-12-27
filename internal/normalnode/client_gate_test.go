package normalnode

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// What ends the wait at a closed gate, and that nothing waits without the gate.
func TestThroughGate(t *testing.T) {
	busy := fsapi.Result{Code: fsapi.Busy}
	run := func(edit func(*Client, context.CancelFunc), refusals int) (tries int, took time.Duration, code fsapi.Errno) {
		synctest.Test(t, func(t *testing.T) {
			ctx, halt := context.WithCancel(t.Context())
			defer halt()
			c := &Client{repl: &Replication{authority: &record.NormalAuthority{}, generation: 1}, halted: ctx, gateWait: clientGateWait}
			start := time.Now()
			c.until = start.Add(clientGateWait)
			edit(c, halt)
			code = c.throughGate(fsapi.Busy, func() fsapi.Result {
				if tries++; tries <= refusals {
					return busy
				}
				return fsapi.Result{}
			}).Code
			took = time.Since(start)
		})
		return tries, took, code
	}
	none := func(*Client, context.CancelFunc) {}
	if n, took, code := run(none, 0); n != 1 || took != 0 || code != fsapi.OK {
		t.Errorf("open: %d tries, %v, %v", n, took, code)
	}
	if n, took, code := run(none, 5); n != 6 || took > 200*time.Millisecond || code != fsapi.OK {
		t.Errorf("opened soon: %d tries, %v, %v", n, took, code)
	}
	if n, took, code := run(none, 1000); n > 30 || took != clientGateWait || code != fsapi.Unavailable {
		t.Errorf("closed: %d tries, %v, %v", n, took, code)
	}
	if n, took, code := run(func(c *Client, _ context.CancelFunc) { c.until = time.Now().Add(-time.Second) }, 1000); n != 1 || took != 0 || code != fsapi.Unavailable {
		t.Errorf("waited in the queue before: %d tries, %v, %v", n, took, code)
	}
	if _, took, code := run(func(_ *Client, halt context.CancelFunc) { time.AfterFunc(time.Second, halt) }, 1000); took != time.Second || code != fsapi.Unavailable {
		t.Errorf("a stop: %v, %v", took, code)
	}
	if _, took, code := run(func(c *Client, _ context.CancelFunc) {
		time.AfterFunc(time.Second, func() { c.repl.mu.Lock(); c.repl.generation++; c.repl.mu.Unlock() })
	}, 1000); took > time.Second+gatePauseMax || code != fsapi.Unavailable {
		t.Errorf("another install: %v, %v", took, code)
	}
	if n, _, code := run(func(c *Client, _ context.CancelFunc) { c.gateWait = 0 }, 1000); n != 1 || code != fsapi.Busy {
		t.Errorf("without the gate: %d tries, %v", n, code)
	}
}
