package barrier

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/retention"
	"git.buetow.org/homelabfs/internal/vfs"
)

// liveGate is a gate used from the driver and from admin calls: Close stops
// admission at once and then drains until block is closed or ctx ends.
type liveGate struct {
	mu        sync.Mutex
	closed    bool
	opens     int
	failOpens int
	block     chan struct{} // nil drains at once
}

func (g *liveGate) Close(ctx context.Context, _ record.UUID) error {
	g.mu.Lock()
	g.closed = true
	block := g.block
	g.mu.Unlock()
	if block == nil {
		return nil
	}
	select {
	case <-block:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (g *liveGate) Open(context.Context, record.UUID) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.failOpens > 0 {
		g.failOpens--
		return errors.New("transient open failure")
	}
	g.closed = false
	g.opens++
	return nil
}

func (g *liveGate) isClosed() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.closed
}

// liveCapture blocks until ctx ends when block is set.
type liveCapture struct{ block bool }

func (c liveCapture) Capture(ctx context.Context, _ record.UUID) (Capture, error) {
	if c.block {
		<-ctx.Done()
		return Capture{}, ctx.Err()
	}
	return captureResult(), nil
}

type livePins struct {
	mu   sync.Mutex
	pins MemPins
	fail int
	// during runs at the start of every install.
	during func()
}

func (p *livePins) SetPins(set record.UUID, pins []retention.Pin) error {
	if p.during != nil {
		p.during()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.fail > 0 {
		p.fail--
		return errors.New("pin table unavailable")
	}
	return p.pins.SetPins(set, pins)
}

func (p *livePins) held() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return snapshotPins(p.pins.Pins())
}

// serviceWorld is one node A over a real temporary directory.
type serviceWorld struct {
	t       *testing.T
	dir     string
	gate    *liveGate
	capture liveCapture
	pins    *livePins
	log     *Log
	s       *Service
	// wrapGate, when set, is the service's gate instead of gate.
	wrapGate Gate
	// replaced is Config.Replaced of the next service.
	replaced bool
	// records replaces the service's view of its log.
	records func(*Log) Records
	// report is NewService's.
	report func(string, error)
}

func newServiceWorld(t *testing.T) *serviceWorld {
	return &serviceWorld{t: t, dir: t.TempDir(), gate: &liveGate{}, pins: &livePins{}}
}

func (w *serviceWorld) open(wrap func(vfs.FS) vfs.FS) {
	w.t.Helper()
	disk, err := vfs.NewOS(w.t.Context(), w.dir)
	if err != nil {
		w.t.Fatal(err)
	}
	var fsys vfs.FS = disk
	if wrap != nil {
		fsys = wrap(fsys)
	}
	if w.log, err = OpenLog(w.t.Context(), fsys, "barrier.log", stream(nodeA)); err != nil {
		w.t.Fatal(err)
	}
	start := time.Now()
	var gate Gate = w.gate
	if w.wrapGate != nil {
		gate = w.wrapGate
	}
	var records Records = w.log
	if w.records != nil {
		records = w.records(w.log)
	}
	w.s, err = NewService(w.t.Context(), records, Config{Authority: authority(), Creator: launch(nodeA), Holder: holder, Gate: gate, Capture: w.capture,
		Pins: w.pins, Replaced: w.replaced, Now: func() time.Duration { return time.Since(start) }}, w.report)
	if err != nil {
		w.t.Fatal(err)
	}
	s := w.s
	w.t.Cleanup(s.Close)
}

func (w *serviceWorld) request(ctx context.Context, set record.UUID, d admin.SnapshotDeadlines) (admin.SnapshotBarrierStatus, error) {
	w.t.Helper()
	allow := encodeAllowlist(w.t, allowlist())
	r := request(w.t, set, allow)
	r.Deadlines = d
	return w.s.BarrierRequest(ctx, encodeRequest(w.t, r), allow)
}

func (w *serviceWorld) start(set record.UUID, d admin.SnapshotDeadlines) {
	w.t.Helper()
	if st, err := w.request(w.t.Context(), set, d); err != nil || st.Phase != "REQUESTED" {
		w.t.Fatalf("request: %+v %v", st, err)
	}
}

// await polls status until phase, as a client does.
func (w *serviceWorld) await(set record.UUID, phase string) admin.SnapshotBarrierStatus {
	w.t.Helper()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(2 * time.Millisecond) {
		st, err := w.s.BarrierStatus(w.t.Context(), set.String())
		if err != nil {
			w.t.Fatal(err)
		}
		if st.Phase == phase {
			return st
		}
		if time.Now().After(end) {
			w.t.Fatalf("waiting for %s: %+v", phase, st)
		}
	}
}

func (w *serviceWorld) ackAll(set record.UUID) admin.SnapshotBarrierStatus {
	w.t.Helper()
	var st admin.SnapshotBarrierStatus
	for _, e := range allowlist().Entries {
		var err error
		if st, err = w.s.BarrierHoldAck(w.t.Context(), ack(w.t, set, e)); err != nil {
			w.t.Fatal(err)
		}
	}
	return st
}

func (w *serviceWorld) wantAbort(st admin.SnapshotBarrierStatus, reason string, pinned bool) {
	w.t.Helper()
	if st.AbortReason == nil || *st.AbortReason != reason || *st.Outcome != "INCOMPLETE" || st.Pinned != pinned {
		w.t.Fatalf("want abort %s, pinned %v: %+v", reason, pinned, st)
	}
}

var long = admin.SnapshotDeadlines{GateMS: 15000, CutMS: 15000, HoldMS: 60000}

// The driver runs B1-B4 without a client call; the last ack releases.
func TestServiceRunsTheBarrier(t *testing.T) {
	w := newServiceWorld(t)
	w.open(nil)
	set := id(0x51)
	w.start(set, long)
	st := w.await(set, "HELD")
	if len(st.Waiting) != 9 || st.DeadlineRemainingMS == nil || !st.Pinned || !w.gate.isClosed() || w.pins.held() != 2 {
		t.Fatalf("held: %+v gate closed %v pins %d", st, w.gate.isClosed(), w.pins.held())
	}
	if st = w.ackAll(set); st.Phase != "RELEASED" || w.gate.isClosed() || w.pins.held() != 2 {
		t.Fatalf("after the acks: %+v gate closed %v pins %d", st, w.gate.isClosed(), w.pins.held())
	}
	if again, err := w.s.BarrierRelease(t.Context(), set.String(), true); err != nil || again.Phase != "RELEASED" {
		t.Fatalf("abort after the release: %+v %v", again, err)
	}
	if _, err := w.s.BarrierStatus(t.Context(), id(0x52).String()); refusal(err) != RefuseUnknownSet {
		t.Fatalf("unknown set: %v", err)
	}
}

// While a gate drains, status and a repeated request answer at once and
// another request is refused after its caller's bound without an effect; a
// gate that never drains is aborted at gate_ms and reopened. Of three calls the
// quickest counts: a busy machine makes one late, a service that waits all.
func TestServiceGateNeverDrains(t *testing.T) {
	w := newServiceWorld(t)
	w.gate.block = make(chan struct{})
	w.open(nil)
	set, d := id(0x51), admin.SnapshotDeadlines{GateMS: 9000, CutMS: 15000, HoldMS: 60000}
	began := time.Now()
	w.start(set, d)
	for !w.gate.isClosed() {
		time.Sleep(time.Millisecond)
	}
	quickest := func(limit time.Duration, call func()) {
		t.Helper()
		best := time.Hour
		for range 3 {
			begin := time.Now()
			call()
			if best = min(best, time.Since(begin)); best <= limit {
				return
			}
		}
		t.Fatalf("no answer during the drain within %v, the quickest of three took %v", limit, best)
	}
	quickest(400*time.Millisecond, func() {
		if st, err := w.request(t.Context(), set, d); err != nil || st.Phase != "REQUESTED" {
			t.Fatalf("repeated request during the drain: %+v %v", st, err)
		}
	})
	// The caller's own bound is longer: the refusal must still leave the
	// admin server time to audit and answer within its two seconds.
	quickest(1200*time.Millisecond, func() {
		if _, err := w.request(t.Context(), id(0x52), d); refusal(err) != RefuseStepRunning {
			t.Fatalf("second barrier during the drain: %v", err)
		}
	})
	w.wantAbort(w.await(set, "ABORTED"), "gate-timeout", false)
	if took := time.Since(began); took < time.Duration(d.GateMS)*time.Millisecond {
		t.Fatalf("aborted %v after the request, before gate_ms", took)
	}
	// Status shows the end before the driver has opened the gate.
	eventually(t, "admission open after gate-timeout", func() bool { return !w.gate.isClosed() })
	if _, err := w.s.BarrierStatus(t.Context(), id(0x52).String()); refusal(err) != RefuseUnknownSet {
		t.Fatalf("the refused request left a set: %v", err)
	}
}

// An operator abort cuts a running gate close or capture short.
func TestServiceAbortPreemptsAStep(t *testing.T) {
	for name, capture := range map[string]bool{"gate": false, "capture": true} {
		t.Run(name, func(t *testing.T) {
			w := newServiceWorld(t)
			w.capture.block = capture
			if !capture {
				w.gate.block = make(chan struct{})
			}
			w.open(nil)
			set := id(0x51)
			w.start(set, long)
			if capture {
				w.await(set, "GATED")
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			st, err := w.s.BarrierRelease(ctx, set.String(), true)
			if err != nil {
				t.Fatal(err)
			}
			w.wantAbort(st, "operator", false)
			if w.gate.isClosed() {
				t.Fatal("admission stays closed after the abort")
			}
		})
	}
}

// The hold deadline aborts without any client call and keeps the pins; a
// release without --abort changes nothing before it.
func TestServiceHoldTimeout(t *testing.T) {
	w := newServiceWorld(t)
	w.open(nil)
	set := id(0x51)
	// The hold is long enough for the release below to come before its end.
	w.start(set, admin.SnapshotDeadlines{GateMS: 15000, CutMS: 15000, HoldMS: 3000})
	w.await(set, "HELD")
	if st, err := w.s.BarrierRelease(t.Context(), set.String(), false); err != nil || st.Phase != "HELD" {
		t.Fatalf("release without abort: %+v %v", st, err)
	}
	w.wantAbort(w.await(set, "ABORTED"), "hold-timeout", true)
	eventually(t, "admission open and both pins held after hold-timeout", func() bool { return !w.gate.isClosed() && w.pins.held() == 2 })
	if _, err := w.s.BarrierHoldAck(t.Context(), ack(t, set, allowlist().Entries[0])); refusal(err) != RefuseAborted {
		t.Fatalf("late ack: %v", err)
	}
}

// Close ends a running step and later calls are refused; the next service
// over the same file aborts the interrupted set with reason restart and
// reinstalls its pins.
func TestServiceCloseThenRestart(t *testing.T) {
	w := newServiceWorld(t)
	w.open(nil)
	set := id(0x51)
	w.start(set, long)
	w.await(set, "HELD")
	w.s.Close()
	if _, err := w.s.BarrierHoldAck(t.Context(), ack(t, set, allowlist().Entries[0])); refusal(err) != RefuseStepRunning {
		t.Fatalf("ack after Close: %v", err)
	}
	if err := w.log.Close(); err != nil {
		t.Fatal(err)
	}
	w.gate, w.pins = &liveGate{}, &livePins{} // RAM is lost
	w.open(nil)
	w.wantAbort(w.await(set, "ABORTED"), "restart", true)
	if w.gate.isClosed() || w.pins.held() != 2 {
		t.Fatalf("after the restart: gate closed %v pins %d", w.gate.isClosed(), w.pins.held())
	}
}

// The driver retries a failed reopen and a failed pin install after the
// barrier has ended, with no client call.
func TestServiceRetriesReopenAndPins(t *testing.T) {
	w := newServiceWorld(t)
	w.gate.failOpens, w.pins.fail = 3, 1<<30
	w.open(nil)
	set := id(0x51)
	w.start(set, admin.SnapshotDeadlines{GateMS: 15000, CutMS: 200, HoldMS: 60000})
	w.wantAbort(w.await(set, "ABORTED"), "cut-timeout", true)
	w.pins.mu.Lock()
	w.pins.fail = 1
	w.pins.mu.Unlock()
	for end := time.Now().Add(10 * time.Second); w.gate.isClosed() || w.pins.held() != 2; time.Sleep(2 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("gate closed %v pins %d", w.gate.isClosed(), w.pins.held())
		}
	}
}

// cancelOnWrite cancels the caller between a record's write and its sync.
type cancelOnWrite struct {
	vfs.FS
	cancel func()
}

type cancelFile struct {
	vfs.File
	fs *cancelOnWrite
}

func (c *cancelOnWrite) Open(ctx context.Context, name string, flags int, mode os.FileMode) (vfs.File, error) {
	f, err := c.FS.Open(ctx, name, flags, mode)
	if err != nil {
		return nil, err
	}
	return cancelFile{f, c}, nil
}

func (f cancelFile) WriteAt(ctx context.Context, b []byte, off int64) (int, error) {
	n, err := f.File.WriteAt(ctx, b, off)
	f.fs.cancel()
	return n, err
}

// An admin caller that gives up between the write and the sync of a record
// does not leave the record half done.
func TestServiceRecordOutlivesItsCaller(t *testing.T) {
	w := newServiceWorld(t)
	ctx, cancel := context.WithCancel(t.Context())
	w.open(func(f vfs.FS) vfs.FS { return &cancelOnWrite{f, cancel} })
	set := id(0x51)
	if st, err := w.request(ctx, set, long); err != nil || st.Phase != "REQUESTED" || ctx.Err() == nil {
		t.Fatalf("request whose caller left: %+v %v (caller %v)", st, err, ctx.Err())
	}
	w.await(set, "HELD")
}
