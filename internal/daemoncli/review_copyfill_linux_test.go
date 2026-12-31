//go:build linux

package daemoncli

// Attacks of the review of copy_fill.go, with real daemons.

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// endsUndelivered lets the client at daemon m write, ends the delivery to A, and kills m. early: in the first seconds of the session.
// busy: in the middle of its writes.
func endsUndelivered(t *testing.T, m int, early, busy bool) *proof {
	t.Helper()
	p := newProof(t, startEtcdMembers(t, 1), "", func(c *catchUpCluster) { c.retirement(true) })
	p.often = true
	p.serveBeside(m, exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestUndeliveredHelper$", p.configs[0].NodeID))
	b := p.victim()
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
		for before := -1; before != len(b.said("done")); time.Sleep(300 * time.Millisecond) {
			before = len(b.said("done"))
		}
	}
	b.kill9(t, p.configs[m])
	return p
}

// lastPass is what A says of its last pass, once the others wrote on for a while.
func (p *proof) lastPass(other int) (wrote int, last string) {
	from := p.acknowledged(other)
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end) && p.acknowledged(other)-from < 150; {
		time.Sleep(50 * time.Millisecond)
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

// B is killed in the first seconds of its session with A. Its checkpoints of that time never came as PROGRESS (progressSteady).
func TestReviewCopyFillFindingEarlyInASession(t *testing.T) {
	p := endsUndelivered(t, 1, true, false)
	if wrote, last := p.lastPass(2); wrote < 150 {
		t.Errorf("C wrote %d; A says %q", wrote, last)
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
