package daemoncli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// faultRig is a daemon's report with a clock that the test moves.
type faultRig struct {
	s   *replicationServe
	out syncBuffer
	now time.Time
}

func newFaultRig() *faultRig {
	r := &faultRig{now: time.Unix(1000, 0)}
	r.s = &replicationServe{log: slog.New(slog.NewTextHandler(&r.out, nil))}
	r.s.faults = newFaultLog(func() time.Time { return r.now }, r.s.warn)
	return r
}

func (r *faultRig) want(t *testing.T, text string, n int) {
	t.Helper()
	if got := strings.Count(r.out.String(), text); got != n {
		t.Fatalf("%q %d times, want %d:\n%s", text, got, n, r.out.String())
	}
}

// Two peers that are down with different errors, and another operation that
// fails too: each is logged once, however their tries mix.
func TestReportOneMemoryPerOperationAndPeer(t *testing.T) {
	r := newFaultRig()
	a, b := uuidN(1), uuidN(2)
	for range 5 {
		r.s.report("dial", a, errors.New("refused"))
		r.s.report("dial", b, errors.New("no route"))
		r.s.report("accepted session", a, errors.New("refused"))
	}
	r.want(t, "dial: refused\" peer="+a.String(), 1)
	r.want(t, "dial: no route\" peer="+b.String(), 1)
	r.want(t, "accepted session: refused", 1)
	r.want(t, "\n", 3)
}

// A fault that comes back after a success is logged again. A success with one
// peer, or of another operation, ends no fault.
func TestReportSuccessEndsTheFault(t *testing.T) {
	r := newFaultRig()
	down := errors.New("refused")
	r.s.report("dial", uuidN(1), down)
	r.s.report("dial", uuidN(2), nil)
	r.s.report("accepted session", uuidN(1), nil)
	r.s.report("dial", uuidN(1), down)
	r.want(t, "\n", 1)
	r.s.report("dial", uuidN(1), nil)
	r.s.report("dial", uuidN(1), down)
	r.want(t, "\n", 2)
	r.want(t, "suppressed_before", 0)
}

// A lasting fault is logged again each faultRepeat, with the count.
func TestReportALastingFaultRarely(t *testing.T) {
	r := newFaultRig()
	for range 2*3600/30 + 1 { // two hours of a try each 30 s
		r.s.report("dial", uuidN(1), errors.New("refused"))
		r.now = r.now.Add(30 * time.Second)
	}
	r.want(t, "\n", 3)
	r.want(t, "suppressed_before=119", 2)
}

// Alternating causes, and errors that differ in every try, stay bounded.
func TestReportBoundsTheTexts(t *testing.T) {
	r := newFaultRig()
	for i := range 100 {
		r.s.report("dial", uuidN(1), errors.New([]string{"refused", "timeout"}[i%2]))
		r.s.report("dial", uuidN(2), fmt.Errorf("127.0.0.1:%d: reset", 40000+i))
	}
	r.want(t, "refused", 1)
	r.want(t, "timeout", 1)
	r.want(t, "reset", maxFaultTexts)
}

// Peers beyond the bound share a memory for each operation.
func TestReportBoundsTheMemories(t *testing.T) {
	r := newFaultRig()
	const peers = 200
	for range 3 {
		for i := range peers {
			r.s.report("dial", fsapi.UUID{1, byte(i)}, errors.New("refused"))
		}
	}
	if n := len(r.s.faults.faults); n != maxFaults+1 {
		t.Fatalf("%d memories", n)
	}
	r.want(t, "\n", maxFaults+1)
}

// hostAPIRun is one run of a host API: how long it lasts and how it fails.
type hostAPIRun struct {
	lasts time.Duration
	err   string
}

// The host API's failure is logged once while it lasts, also when it changes
// between two causes or the API opens its port for a moment, and again when it
// returns after the API ran.
func TestServeHostAPIReportsAFaultOnce(t *testing.T) {
	taken, dies := hostAPIRun{0, "port in use"}, hostAPIRun{time.Second, "accept failed"}
	works := hostAPIRun{csiSteady, "accept failed"}
	for name, c := range map[string]struct {
		runs          []hostAPIRun
		taken, failed int
	}{
		"lasting":     {slices.Repeat([]hostAPIRun{taken}, 20), 1, 0},
		"alternating": {slices.Repeat([]hostAPIRun{taken, dies}, 20), 1, 1},
		"returning":   {[]hostAPIRun{dies, dies, works, dies}, 0, 2},
		"two hours":   {slices.Repeat([]hostAPIRun{taken}, 2*3600+1), 3, 0},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var out syncBuffer
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				runs := c.runs
				serveHostAPI(ctx, func(context.Context) error {
					if len(runs) == 0 {
						cancel()
						return nil
					}
					run := runs[0]
					runs = runs[1:]
					time.Sleep(run.lasts)
					return errors.New(run.err)
				}, slog.New(slog.NewTextHandler(&out, nil)))
				taken, failed := strings.Count(out.String(), "port in use"), strings.Count(out.String(), "accept failed")
				if taken != c.taken || failed != c.failed {
					t.Fatalf("%d and %d lines, want %d and %d:\n%s", taken, failed, c.taken, c.failed, out.String())
				}
			})
		})
	}
}
