package barrier

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Tests of the t15 durability review, round 1 (B1-B3, N1-N3).

// slowGate opens after delay, or once held is closed if that is set, and fails
// when the call's context ends first. It records how long each Open was allowed
// to take.
type slowGate struct {
	*liveGate
	delay  time.Duration
	held   chan struct{}
	mu     sync.Mutex
	bounds []time.Duration
}

func (g *slowGate) Open(ctx context.Context, closure record.UUID) error {
	left := time.Duration(-1) // unbounded
	if end, ok := ctx.Deadline(); ok {
		left = time.Until(end)
	}
	g.mu.Lock()
	g.bounds = append(g.bounds, left)
	g.mu.Unlock()
	held := g.held
	if held == nil {
		ready := make(chan struct{})
		defer time.AfterFunc(g.delay, func() { close(ready) }).Stop()
		held = ready
	}
	select {
	case <-held:
		return g.liveGate.Open(ctx, closure)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (g *slowGate) seen() []time.Duration {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]time.Duration(nil), g.bounds...)
}

// eventually polls ok for up to ten seconds.
func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("never happened: %s", what)
		}
	}
}

// restartService stops the service and opens the next one in the same
// process: the gate and the pin table outlive it.
func (w *serviceWorld) restartService() {
	w.t.Helper()
	w.s.Close()
	if err := w.log.Close(); err != nil {
		w.t.Fatal(err)
	}
	w.open(nil)
}

// B1: the next service of the same process reopens a gate the last one left
// closed: under a held barrier, after a release whose reopen was pending, and
// when its own first Open fails.
func TestServiceRestartReopensASurvivingGate(t *testing.T) {
	set := id(0x51)
	setFails := func(w *serviceWorld, n int) {
		w.gate.mu.Lock()
		w.gate.failOpens = n
		w.gate.mu.Unlock()
	}
	for name, fails := range map[string]int{"open works": 0, "open fails at first": 3} {
		t.Run("held, "+name, func(t *testing.T) {
			w := newServiceWorld(t)
			w.open(nil)
			w.start(set, long)
			w.await(set, "HELD")
			setFails(w, fails)
			w.restartService()
			w.wantAbort(w.await(set, "ABORTED"), "restart", true)
			eventually(t, "admission reopens after the restart abort", func() bool { return !w.gate.isClosed() })
		})
		t.Run("released, "+name, func(t *testing.T) {
			w := newServiceWorld(t)
			w.open(nil)
			w.start(set, long)
			w.await(set, "HELD")
			setFails(w, 1<<30)
			if st := w.ackAll(set); st.Phase != "RELEASED" || !w.gate.isClosed() {
				t.Fatalf("release with a failing reopen: %+v", st)
			}
			w.s.Close()
			if !w.gate.isClosed() {
				t.Fatal("the gate opened before the restart")
			}
			setFails(w, fails)
			w.restartService()
			w.await(set, "RELEASED")
			eventually(t, "admission reopens after the restart", func() bool { return !w.gate.isClosed() })
		})
	}
}

// B1: the machine opens no gate before the restart abort is durable, and
// none at all over a log without a set.
func TestRecoverOpensOnlyAfterTheAbort(t *testing.T) {
	w := newWorld(t, 1)
	if w.gate.opens != 0 {
		t.Fatalf("a log without a set opened the gate %d times", w.gate.opens)
	}
	w.start(id(0x51))
	if _, err := w.m.Advance(w.ctx); err != nil || !w.gate.closed {
		t.Fatalf("advance: %v", err)
	}
	file := &faultFile{File: w.log().f, failSync: 1}
	w.log().f = file
	if _, err := Open(w.ctx, w.m.log, w.config()); err == nil || !w.gate.closed {
		t.Fatalf("open without a durable abort: %v, gate closed %v", err, w.gate.closed)
	}
	if _, err := Open(w.ctx, w.m.log, w.config()); err != nil || w.gate.closed {
		t.Fatalf("open after the abort: %v, gate closed %v", err, w.gate.closed)
	}
}

// B2, driver side: a gate that needs longer than an admin call may wait is
// reopened by the driver, whose bound is long but finite. The gate is held until
// the test has seen it closed, however late that is.
func TestServiceDriverGivesASlowOpenItsTime(t *testing.T) {
	w := newServiceWorld(t)
	slow := &slowGate{liveGate: w.gate, held: make(chan struct{})}
	w.wrapGate = slow
	w.open(nil)
	set := id(0x51)
	w.start(set, admin.SnapshotDeadlines{GateMS: 15000, CutMS: 15000, HoldMS: 100})
	w.wantAbort(w.await(set, "ABORTED"), "hold-timeout", true)
	if !w.gate.isClosed() {
		t.Fatal("status waited for the reopen")
	}
	eventually(t, "the driver reopens", func() bool { return len(slow.seen()) > 0 })
	time.Sleep(reopenTimeout + 200*time.Millisecond) // longer than an admin call would wait
	if n := len(slow.seen()); n != 1 || !w.gate.isClosed() {
		t.Fatalf("the driver tried %d times to open a slow gate, closed %v", n, w.gate.isClosed())
	}
	close(slow.held)
	eventually(t, "a slow gate reopens", func() bool { return !w.gate.isClosed() })
	for _, b := range slow.seen() {
		if b < 30*time.Second || b > 5*time.Minute {
			t.Fatalf("the driver bounds an Open by %v", b)
		}
	}
}

// B2, admin side: the last hold-ack does not wait for a slow gate; the
// driver then finishes the reopen. The gate opens only after the ack has
// returned, so an ack that waits for it never does; nine synced records may take
// their time.
func TestServiceAdminCallDoesNotWaitForASlowOpen(t *testing.T) {
	w := newServiceWorld(t)
	slow := &slowGate{liveGate: w.gate, held: make(chan struct{})}
	w.wrapGate = slow
	w.open(nil)
	set := id(0x51)
	w.start(set, long)
	w.await(set, "HELD")
	if st := w.ackAll(set); st.Phase != "RELEASED" || !w.gate.isClosed() {
		t.Fatalf("last ack: %+v, gate closed %v", st, w.gate.isClosed())
	}
	if b := slow.seen(); b[0] < 0 || b[0] > reopenTimeout {
		t.Fatalf("an admin call bounds an Open by %v", b[0])
	}
	close(slow.held)
	eventually(t, "the driver finishes the reopen", func() bool { return !w.gate.isClosed() })
}

// faultFile fails the next failSync syncs, failWrite writes (half of the
// bytes reach the file) and failTruncate truncates.
type faultFile struct {
	vfs.File
	failSync, failWrite, failTruncate int
}

var errFault = errors.New("injected fault")

func (f *faultFile) Sync(ctx context.Context) error {
	if f.failSync > 0 {
		f.failSync--
		return errFault
	}
	return f.File.Sync(ctx)
}

func (f *faultFile) WriteAt(ctx context.Context, b []byte, off int64) (int, error) {
	if f.failWrite > 0 {
		f.failWrite--
		n, err := f.File.WriteAt(ctx, b[:len(b)/2], off)
		return n, errors.Join(errFault, err)
	}
	return f.File.WriteAt(ctx, b, off)
}

func (f *faultFile) Truncate(ctx context.Context, size int64) error {
	if f.failTruncate > 0 {
		f.failTruncate--
		return errFault
	}
	return f.File.Truncate(ctx, size)
}

// B3: a hold-ack whose write or sync failed is longer than the ABORTED that
// follows it. For each of the nine allowlist entries the log still reopens
// after a clean stop and after a crash, with every record and the pins of
// the earlier complete set.
func TestLogReopensAfterAFailedAckAndAShorterAbort(t *testing.T) {
	for i, e := range allowlist().Entries {
		for _, kind := range []string{"sync", "write"} {
			t.Run(fmt.Sprintf("%s %s", kind, strings.ReplaceAll(e.Dataset, "/", "_")), func(t *testing.T) {
				w := newWorld(t, uint64(i+1))
				first, second := id(0x51), id(0x52)
				w.start(first)
				if _, err := w.m.Advance(w.ctx); err != nil {
					t.Fatal(err)
				}
				if _, err := w.ackAll(first); err != nil {
					t.Fatal(err)
				}
				w.start(second)
				if _, err := w.m.Advance(w.ctx); err != nil {
					t.Fatal(err)
				}
				file := &faultFile{File: w.log().f}
				w.log().f = file
				if kind == "sync" {
					file.failSync = 1
				} else {
					file.failWrite = 1
				}
				if _, err := w.m.HoldAck(w.ctx, ack(t, second, e)); !errors.Is(err, errFault) {
					t.Fatalf("failed ack: %v", err)
				}
				w.now += 60001 * time.Millisecond
				if st, err := w.m.Advance(w.ctx); err != nil || st.Phase != "ABORTED" {
					t.Fatalf("hold deadline: %+v %v", st, err)
				}
				want := len(w.m.log.Entries())
				for _, reopen := range []func(){w.open, w.restart} {
					w.pins = &testPins{}
					reopen()
					if got := len(w.m.log.Entries()); got != want {
						t.Fatalf("reopened with %d entries, want %d", got, want)
					}
					if got := snapshotPins(w.pins.Pins()); got != 4 {
						t.Fatalf("%d pins after the reopen, want 4", got)
					}
				}
			})
		}
	}
}

// B3: when the failed bytes cannot be removed, nothing is appended over
// them; a later append works once they are gone.
func TestLogAppendsNothingOverAFailedTruncate(t *testing.T) {
	for _, fault := range []string{"truncate", "sync"} {
		t.Run(fault, func(t *testing.T) {
			ctx := t.Context()
			sim := newSim(t, 1, vfs.Keep)
			l, err := OpenLog(ctx, sim, "barrier.log", stream(nodeA))
			if err != nil {
				t.Fatal(err)
			}
			file := &faultFile{File: l.f, failSync: 1}
			l.f = file
			add := func(body string) error {
				_, err := l.Append(ctx, launch(nodeA), 24, []byte(body))
				return err
			}
			if err := add(strings.Repeat("long", 50)); !errors.Is(err, errFault) {
				t.Fatalf("failed sync: %v", err)
			}
			before, err := readAll(ctx, l.f)
			if err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if fault == "truncate" {
					file.failTruncate = 1
				} else {
					file.failSync = 1
				}
				if err := add("short"); !errors.Is(err, errFault) {
					t.Fatalf("append over bytes that could not be removed: %v", err)
				}
			}
			after, err := readAll(ctx, l.f)
			if err != nil {
				t.Fatal(err)
			}
			if fault == "truncate" && string(after) != string(before) || fault == "sync" && len(after) != 0 || len(l.Entries()) != 0 {
				t.Fatalf("a refused append left %d bytes (%d before) and %d entries", len(after), len(before), len(l.Entries()))
			}
			if err := add("short"); err != nil {
				t.Fatal(err)
			}
			if l, err = OpenLog(ctx, sim, "barrier.log", stream(nodeA)); err != nil || len(l.Entries()) != 1 || string(l.Entries()[0].Body) != "short" {
				t.Fatalf("reopen: %+v %v", l, err)
			}
		})
	}
}
