package barrier

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Tests of single guards of Service (t15 review, N1-N3). Each fails when its
// guard is removed.

// hookFile calls hook, once, between the next record's write and its sync.
type hookFile struct {
	vfs.File
	hook func()
}

func (f *hookFile) WriteAt(ctx context.Context, b []byte, off int64) (int, error) {
	n, err := f.File.WriteAt(ctx, b, off)
	if h := f.hook; h != nil {
		f.hook = nil
		h()
	}
	return n, err
}

// onNextRecord sets hook for the next record; the machine must be idle or
// waiting in B4.
func (w *serviceWorld) onNextRecord(hook func()) {
	w.s.lock <- struct{}{}
	defer func() { <-w.s.lock }()
	w.log.f = &hookFile{w.log.f, hook}
}

func (w *serviceWorld) lastPhase() string {
	w.t.Helper()
	es := w.log.Entries()
	return phases((&world{t: w.t, m: &Machine{log: &Log{entries: es[len(es)-1:]}}}).records(id(0x51)))
}

// An admin caller that leaves between the write and the sync of a hold-ack
// or of an abort does not undo it.
func TestServiceAckAndAbortOutliveTheirCaller(t *testing.T) {
	set := id(0x51)
	for name, call := range map[string]func(context.Context, *Service) (admin.SnapshotBarrierStatus, error){
		"ack": func(ctx context.Context, s *Service) (admin.SnapshotBarrierStatus, error) {
			return s.BarrierHoldAck(ctx, ack(t, set, allowlist().Entries[0]))
		},
		"abort": func(ctx context.Context, s *Service) (admin.SnapshotBarrierStatus, error) {
			return s.BarrierRelease(ctx, set.String(), true)
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newServiceWorld(t)
			w.open(nil)
			w.start(set, long)
			w.await(set, "HELD")
			ctx, cancel := context.WithCancel(t.Context())
			w.onNextRecord(cancel)
			before := len(w.log.Entries())
			if _, err := call(ctx, w.s); err != nil || ctx.Err() == nil {
				t.Fatalf("%v (caller %v)", err, ctx.Err())
			}
			w.s.Close()
			if got := len(w.log.Entries()); got != before+1 {
				t.Fatalf("%d records, want %d", got, before+1)
			}
		})
	}
}

// A stop between the write and the sync of the driver's own record does not
// cut the record off.
func TestServiceDriverRecordOutlivesClose(t *testing.T) {
	w := newServiceWorld(t)
	w.open(nil)
	set := id(0x51)
	w.start(set, admin.SnapshotDeadlines{GateMS: 15000, CutMS: 15000, HoldMS: 3000})
	w.await(set, "HELD")
	w.onNextRecord(w.s.stop) // well before the hold ends
	eventually(t, "the driver writes the hold-timeout", func() bool { return w.s.run.Err() != nil })
	w.s.Close()
	if got := w.lastPhase(); got != "ABORTED(hold-timeout)" {
		t.Fatalf("last record %q", got)
	}
}

// Close waits for an admin call that is writing its record, so the caller may
// close the log afterwards.
func TestServiceCloseWaitsForTheLastCall(t *testing.T) {
	w := newServiceWorld(t)
	w.open(nil)
	set := id(0x51)
	w.start(set, long)
	w.await(set, "HELD")
	writing, finish := make(chan struct{}), make(chan struct{})
	w.onNextRecord(func() { close(writing); <-finish })
	acked, closed := make(chan error, 1), make(chan struct{})
	go func() {
		_, err := w.s.BarrierHoldAck(context.Background(), ack(t, set, allowlist().Entries[0]))
		acked <- err
	}()
	<-writing
	go func() { w.s.Close(); close(closed) }()
	select {
	case <-closed:
		t.Error("Close returned while a hold-ack was being written")
	case <-time.After(300 * time.Millisecond):
	}
	close(finish)
	if err := <-acked; err != nil {
		t.Fatal(err)
	}
	<-closed
}

// stoppingCtx is a run context that is stopped right after its first check.
type stoppingCtx struct {
	context.Context
	checks int
}

func (c *stoppingCtx) Err() error {
	if c.checks++; c.checks > 1 {
		return context.Canceled
	}
	return nil
}

func (c *stoppingCtx) Done() <-chan struct{} { return nil }

// A call that gets the machine only after the stop is refused and frees it.
func TestServiceAcquireRechecksTheStop(t *testing.T) {
	s := &Service{lock: make(chan struct{}, 1), run: &stoppingCtx{Context: t.Context()}}
	if err := s.acquire(t.Context()); refusal(err) != RefuseStepRunning {
		t.Fatalf("acquired a stopped service: %v", err)
	}
	if len(s.lock) != 0 {
		t.Fatal("the refused call keeps the machine")
	}
}

// While an abort waits, the driver starts no step, and a step that starts
// anyway gets an ended context.
func TestServiceStartsNoStepWhileAnAbortWaits(t *testing.T) {
	w := newServiceWorld(t)
	w.open(nil)
	set := id(0x51)
	w.s.preempt(1)
	w.start(set, long)
	time.Sleep(5 * servicePoll)
	if st, err := w.s.BarrierStatus(t.Context(), set.String()); err != nil || st.Phase != "REQUESTED" || w.gate.isClosed() {
		t.Fatalf("a step ran past a waiting abort: %+v %v, gate closed %v", st, err, w.gate.isClosed())
	}
	w.s.lock <- struct{}{}
	ctx, end := w.s.step()
	if ctx.Err() == nil {
		t.Error("a step that starts while an abort waits has a live context")
	}
	end()
	<-w.s.lock
	w.s.preempt(-1)
	w.await(set, "HELD")
}

// An abort that comes while the driver already waits for the machine stops the
// driver's step as well.
func TestServiceStartsNoStepBeforeALateAbort(t *testing.T) {
	w := newServiceWorld(t)
	w.open(nil)
	set := id(0x51)
	w.s.preempt(1)
	w.start(set, long)
	w.s.lock <- struct{}{}
	w.s.preempt(-1)
	time.Sleep(3 * servicePoll) // the driver saw no abort and waits for the machine
	w.s.preempt(1)
	<-w.s.lock
	time.Sleep(3 * servicePoll)
	if st, err := w.s.BarrierStatus(t.Context(), set.String()); err != nil || st.Phase != "REQUESTED" || w.gate.isClosed() {
		t.Fatalf("a step ran past a waiting abort: %s %v, gate closed %v", st.Phase, err, w.gate.isClosed())
	}
	w.s.preempt(-1)
	w.await(set, "HELD")
}

// Close ends a running gate close, capture and driver reopen; none is waited
// for until its own bound.
func TestServiceCloseEndsARunningStep(t *testing.T) {
	set := id(0x51)
	closeFast := func(w *serviceWorld) {
		w.t.Helper()
		begin := time.Now()
		w.s.Close()
		if d := time.Since(begin); d > 3*time.Second {
			w.t.Fatalf("Close took %v", d)
		}
	}
	d := admin.SnapshotDeadlines{GateMS: 8000, CutMS: 8000, HoldMS: 100}
	t.Run("gate", func(t *testing.T) {
		w := newServiceWorld(t)
		w.gate.block = make(chan struct{})
		w.open(nil)
		w.start(set, d)
		eventually(t, "the gate drains", w.gate.isClosed)
		closeFast(w)
	})
	t.Run("capture", func(t *testing.T) {
		w := newServiceWorld(t)
		w.capture.block = true
		w.open(nil)
		w.start(set, d)
		w.await(set, "GATED")
		closeFast(w)
	})
	t.Run("reopen", func(t *testing.T) {
		w := newServiceWorld(t)
		slow := &slowGate{liveGate: w.gate, delay: 8 * time.Second}
		w.wrapGate = slow
		w.open(nil)
		w.start(set, d)
		eventually(t, "the driver reopens", func() bool { return len(slow.seen()) > 0 })
		closeFast(w)
	})
}

// Status counts the deadline down between two published states.
func TestServiceStatusCountsTheDeadlineDown(t *testing.T) {
	w := newServiceWorld(t)
	w.gate.block = make(chan struct{})
	w.open(nil)
	set := id(0x51)
	w.start(set, long)
	eventually(t, "the gate drains", w.gate.isClosed)
	left := func() uint64 {
		st, err := w.s.BarrierStatus(t.Context(), set.String())
		if err != nil || st.DeadlineRemainingMS == nil {
			t.Fatalf("%+v %v", st, err)
		}
		return *st.DeadlineRemainingMS
	}
	first := left()
	time.Sleep(200 * time.Millisecond)
	if second := left(); second+150 > first {
		t.Fatalf("deadline %d ms, then %d ms after 200 ms", first, second)
	}
}

// Only an exact repeat is answered from the published state.
func TestServiceRepeatWithAnotherDigestIsRefused(t *testing.T) {
	w := newServiceWorld(t)
	w.open(nil)
	set := id(0x51)
	w.start(set, long)
	w.await(set, "HELD")
	other := long
	other.HoldMS--
	if st, err := w.request(t.Context(), set, other); refusal(err) != RefuseSetReused {
		t.Fatalf("another request for the set: %+v %v", st, err)
	}
	if st, err := w.request(t.Context(), set, long); err != nil || st.Phase != "HELD" {
		t.Fatalf("exact repeat: %+v %v", st, err)
	}
}

// N2: no barrier starts while the pins of an earlier set are missing. N3: an
// abort whose record is durable is reported as done although its pins are
// not installed, and a refused hold-ack keeps its reason.
func TestServiceMissingPins(t *testing.T) {
	first, second := id(0x51), id(0x52)
	failPins := func(w *serviceWorld, n int) {
		w.pins.mu.Lock()
		w.pins.fail = n
		w.pins.mu.Unlock()
	}
	bad := allowlist().Entries[0]
	bad.DatasetGUID = "9999"
	for name, end := range map[string]func(*serviceWorld) (admin.SnapshotBarrierStatus, error){
		"abort": func(w *serviceWorld) (admin.SnapshotBarrierStatus, error) {
			return w.s.BarrierRelease(w.t.Context(), first.String(), true)
		},
		"ack-refused": func(w *serviceWorld) (admin.SnapshotBarrierStatus, error) {
			return w.s.BarrierHoldAck(w.t.Context(), ack(w.t, first, bad))
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newServiceWorld(t)
			w.open(nil)
			w.start(first, long)
			w.await(first, "HELD")
			failPins(w, 1<<30)
			st, err := end(w)
			if name == "abort" {
				if err != nil {
					t.Fatalf("a durable abort: %v", err)
				}
				w.wantAbort(st, "operator", true)
			} else if refusal(err) != RefuseAckRefused {
				t.Fatalf("a refused ack: %v", err)
			}
			if _, err := w.request(t.Context(), second, long); refusal(err) != RefuseBusy {
				t.Fatalf("a barrier over missing pins: %v", err)
			}
			failPins(w, 0)
			eventually(t, "the next barrier starts", func() bool {
				_, err := w.request(t.Context(), second, long)
				if err != nil && refusal(err) != RefuseBusy {
					t.Fatal(err)
				}
				return err == nil
			})
			w.await(second, "HELD")
			if got := w.pins.held(); got != 4 {
				t.Fatalf("%d pins, want 4", got)
			}
		})
	}
}

// nc5: whoever logs what the service reports learns that a fault has ended: each
// failed try is an error, and the first good one is nil, for each operation.
func TestServiceReportsTheEndOfAFault(t *testing.T) {
	w := newServiceWorld(t)
	var mu sync.Mutex
	results := map[string][]error{}
	w.report = func(op string, err error) {
		mu.Lock()
		defer mu.Unlock()
		results[op] = append(results[op], err)
	}
	// ended waits until op failed n times in a row and then succeeded.
	ended := func(op string, n int) {
		t.Helper()
		eventually(t, op+" ends", func() bool {
			mu.Lock()
			defer mu.Unlock()
			first := slices.IndexFunc(results[op], func(err error) bool { return err != nil })
			if first < 0 || len(results[op]) <= first+n {
				return false
			}
			for _, err := range results[op][first : first+n] {
				if err == nil {
					t.Fatalf("%s: a success between the failures: %v", op, results[op])
				}
			}
			return results[op][first+n] == nil
		})
	}
	fail := func(n int) {
		w.pins.mu.Lock()
		defer w.pins.mu.Unlock()
		w.pins.fail = n
	}
	w.open(nil)
	set := id(0x51)
	fail(3) // of the running barrier: a step fails
	w.start(set, long)
	w.await(set, "HELD")
	ended(ReportStep, 3)
	fail(3) // of the abort, and then of the driver without a barrier
	if _, err := w.s.BarrierRelease(t.Context(), set.String(), true); err != nil {
		t.Fatal(err)
	}
	ended(ReportPins, 3)
}

// yc5, N3 of batch review 7: an operator's abort ends a step that fails, also
// when no step succeeds any more.
func TestServiceAbortEndsAFailingStep(t *testing.T) {
	w := newServiceWorld(t)
	var mu sync.Mutex
	var last error // of the steps
	w.report = func(op string, err error) {
		mu.Lock()
		defer mu.Unlock()
		if op == ReportStep {
			last = err
		}
	}
	failing := func() bool {
		mu.Lock()
		defer mu.Unlock()
		return last != nil
	}
	w.open(nil)
	set := id(0x51)
	w.pins.mu.Lock()
	w.pins.fail = 1 << 30 // for good: only the abort can end the fault
	w.pins.mu.Unlock()
	w.start(set, long)
	eventually(t, "a step fails", failing)
	if _, err := w.s.BarrierRelease(t.Context(), set.String(), true); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the fault of the step ends", func() bool { return !failing() })
}

// N3: an ack after the hold deadline keeps its reason when the pins fail.
func TestLateAckKeepsItsReasonWithoutPins(t *testing.T) {
	w := newWorld(t, 1)
	set := id(0x51)
	w.start(set)
	if _, err := w.m.Advance(w.ctx); err != nil {
		t.Fatal(err)
	}
	w.now += 60001 * time.Millisecond
	w.pins.fail = 1
	if _, err := w.m.HoldAck(w.ctx, ack(t, set, allowlist().Entries[0])); refusal(err) != RefuseAborted {
		t.Fatalf("late ack: %v", err)
	}
	// Not a durable end: a failed record stays an error.
	w = newWorld(t, 1)
	w.start(set)
	if _, err := w.m.Advance(w.ctx); err != nil {
		t.Fatal(err)
	}
	w.now += 60001 * time.Millisecond
	w.log().f = &faultFile{File: w.log().f, failSync: 1}
	if _, err := w.m.HoldAck(w.ctx, ack(t, set, allowlist().Entries[0])); !errors.Is(err, errFault) {
		t.Fatalf("late ack without a record: %v", err)
	}
}
