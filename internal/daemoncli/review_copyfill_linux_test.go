//go:build linux

package daemoncli

// Attacks of the review of copy_fill.go, with real daemons.

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestReviewUndeliveredSlowHelper is TestUndeliveredHelper with the second of a released daemon between two rounds of the catch-up.
func TestReviewUndeliveredSlowHelper(t *testing.T) {
	config := os.Getenv(liveDaemon)
	if config == "" {
		t.Skip("only a helper")
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()
	c, err := loadConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	opts := undeliveredOptions()
	opts.tick = time.Second
	cut := &bulkCut{to: os.Args[len(os.Args)-1]}
	opts.bulk = cut.dial
	go func() {
		for ; !present(filepath.Join(filepath.Dir(config), noDelivery)) && ctx.Err() == nil; time.Sleep(proofPause) {
		}
		cut.set(true)
		fmt.Println("cut off")
	}()
	serve, err := startReplicationServe(ctx, c, slog.New(slog.NewJSONHandler(os.Stderr, nil)), opts)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Println("launch", serve.node.Identity().Incarnation)
	go victimClient(ctx, serve, restsAt(config))
	if err := serve.run(ctx); err != nil {
		t.Fatal(err)
	}
}

// endsUndelivered lets the client at daemon m write, ends the delivery to A, and kills m. early: in the first seconds of the session.
// busy: in the middle of its writes. delivered: how long an early one writes before the end of the delivery.
func endsUndelivered(t *testing.T, m int, early, busy bool, delivered ...time.Duration) *proof {
	t.Helper()
	p := newProof(t, startEtcdMembers(t, 1), "", func(c *catchUpCluster) { c.retirement(true) })
	p.often = true
	helper := "TestUndeliveredHelper"
	if early {
		helper = "TestReviewUndeliveredSlowHelper"
	}
	p.serveBeside(m, exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+helper+"$", p.configs[0].NodeID))
	b := p.victim()
	if early {
		p.await("the session", func() bool { return p.acknowledged(m) > 0 })
		for _, d := range delivered {
			time.Sleep(d)
		}
	}
	puts := func(name string) {
		if err := os.WriteFile(filepath.Join(filepath.Dir(configName(p.configs[m])), name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if !early {
		time.Sleep(5 * time.Second) // more than progressSteady pushes
	}
	puts(noDelivery)
	p.await("the end of the delivery", func() bool { return len(b.said("cut")) == 1 })
	time.Sleep(1100 * time.Millisecond)
	if !busy {
		puts(noWrite)
		p.rests(b)
	}
	b.kill9(t, p.configs[m])
	return p
}

// lastPass is what A says of its last pass, once the others wrote on for a while.
func (p *proof) lastPass(other int) (wrote int, last string) {
	from := p.acknowledged(other)
	// A busy machine is slow, but it does not stand still: 20 s without a write is the end.
	start := time.Now()
	for moved := start; wrote < 150 && time.Since(moved) < 20*time.Second && time.Since(start) < proofPatience; time.Sleep(50 * time.Millisecond) {
		if now := p.acknowledged(other) - from; now != wrote {
			wrote, moved = now, time.Now()
		}
	}
	if lag, err := p.serves[0].catchUp.AdminReplicationLag(p.t.Context()); err == nil && lag.Retirement != nil {
		last = lag.Retirement.State + " " + lag.Retirement.LastPass
	}
	return p.acknowledged(other) - from, last
}

// C is the one that is killed, and B writes on.
func TestReviewCopyFillOfC(t *testing.T) {
	p := endsUndelivered(t, 2, false, false)
	p.goesOnFar(1, 150)
}

// B is killed before its first delivery to A: A has no copy of B's journal at all. The pass
// ends in checkpointEvidence.complete, before anything is filled.
func TestReviewCopyFillFindingBeforeTheFirstDelivery(t *testing.T) {
	p := endsUndelivered(t, 1, true, false)
	if wrote, last := p.lastPass(2); wrote < 150 {
		t.Errorf("C wrote %d; A says %q", wrote, last)
	}
}

// B is killed after a delivery, but in the first seconds of its session with A. Its
// checkpoints of that time do not come as PROGRESS (progressSteady).
func TestReviewCopyFillFindingEarlyInASession(t *testing.T) {
	for _, d := range []time.Duration{1700, 2000, 2300, 2600} {
		t.Run(fmt.Sprint(int(d)), func(t *testing.T) {
			p := endsUndelivered(t, 1, true, false, d*time.Millisecond)
			if wrote, last := p.lastPass(2); wrote < 150 {
				t.Errorf("C wrote %d; A says %q", wrote, last)
			}
		})
	}
}

// B is killed while its client writes without a pause. How often is a slot of its own open?
func TestReviewCopyFillKilledInTheMiddle(t *testing.T) {
	for i := range 4 {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			p := endsUndelivered(t, 1, false, true)
			wrote, last := p.lastPass(2)
			t.Logf("C wrote %d; A says %q", wrote, last)
			if wrote < 150 && strings.Contains(last, "not in A's memory") {
				t.Errorf("a frame is missing: %s", last)
			}
		})
	}
}
