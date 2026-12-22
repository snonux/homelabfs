package barrier

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/retention"
	"git.buetow.org/homelabfs/internal/snapshot"
)

const (
	// servicePoll is how often a running barrier, a pending reopen or a
	// failed pin install is retried.
	servicePoll = 50 * time.Millisecond
	// acquireTimeout bounds an admin call's wait for the machine and
	// reopenTimeout a Gate.Open inside an admin call or NewService (a failed
	// reopen stays pending for the driver). Together they leave the admin
	// server half of its two seconds for the records and the reply.
	acquireTimeout = 500 * time.Millisecond
	reopenTimeout  = 500 * time.Millisecond
	// driverReopenTimeout bounds a Gate.Open of the driver: twice the
	// longest gate_ms, since reopening may have to reach as far as closing.
	driverReopenTimeout = 2 * snapshot.MaxGateMS * time.Millisecond
)

// Service runs one Machine for the admin socket (W10): it implements
// admin.SnapshotService. A driver goroutine advances the running barrier
// under the barrier's own deadlines, so no admin call waits for a gate, a
// capture or a hold, and status is answered from the last published state.
//
// Gate.Close and Capturer.Capture get a context that ends with their
// phase's deadline, with an operator abort and with Close; a Gate.Open of the
// driver gets one that ends with driverReopenTimeout and with Close. All must
// honor it. Pinner.SetPins gets none and must return by itself. A record that
// cannot be written holds the pause past every deadline, because admission
// reopens only after a durable terminal record. Record writes are never canceled: an admin caller that gives up
// cannot leave a half-written record behind. Config.Now must be safe for
// concurrent use.
//
// A Service belongs to one installed authority. Its owner sets Config.Current
// and, when the authority changes, calls Supersede, closes the service and
// opens the next one over the same log (daemoncli/snapshotserve.go).
type Service struct {
	m      *Machine
	now    func() time.Duration
	report func(error)

	lock chan struct{} // guards m, failed and driving
	// superseded refuses new barriers: Supersede ended the service's authority.
	superseded bool
	// driving marks a machine call of the driver.
	driving bool
	// failed are the pins whose last install failed; retried by the driver.
	failed map[record.UUID][]retention.Pin
	pins   Pinner

	run  context.Context
	stop context.CancelFunc
	wake chan struct{}
	done chan struct{}

	mu     sync.Mutex // guards the fields below
	views  map[record.UUID]view
	cancel context.CancelFunc // ends the running Close or Capture
	aborts int                // aborts waiting for the machine
}

// view is a set's published state.
type view struct {
	status  admin.SnapshotBarrierStatus
	request record.Hash
	at      time.Duration
}

// NewService opens the machine over log (ending an interrupted barrier with
// ABORTED(restart) and reopening a gate that outlived the last service) and
// starts the driver, which retries a reopen that failed here. report, when set, receives the
// errors of driver steps, which are retried until their deadline aborts.
// The caller closes the log after Close.
func NewService(ctx context.Context, log *Log, cfg Config, report func(error)) (*Service, error) {
	if cfg.Gate == nil || cfg.Capture == nil || cfg.Pins == nil {
		return nil, errors.New("barrier: incomplete service config")
	}
	if report == nil {
		report = func(error) {}
	}
	s := &Service{now: cfg.Now, report: report, lock: make(chan struct{}, 1), failed: map[record.UUID][]retention.Pin{}, pins: cfg.Pins,
		wake: make(chan struct{}, 1), done: make(chan struct{}), views: map[record.UUID]view{}}
	s.run, s.stop = context.WithCancel(context.Background())
	cfg.Gate, cfg.Capture, cfg.Pins = serviceGate{s, cfg.Gate}, serviceCapture{s, cfg.Capture}, servicePins{s}
	m, err := Open(ctx, log, cfg)
	if err != nil {
		s.stop()
		return nil, err
	}
	s.m, m.stepped = m, s.publish
	s.publish()
	go s.drive()
	return s, nil
}

// Close stops the driver and ends a running step. It writes no record and
// opens no gate: the next NewService over the log ends a barrier that has not
// ended and reopens admission, as after a crash. Until then a closed gate
// that outlives the service stays closed. Later controls are refused; status
// and an exact repeat of a known request are still answered from the last
// published state.
func (s *Service) Close() {
	s.stop()
	<-s.done
	s.lock <- struct{}{} // wait for the last admin call
	<-s.lock
}

// BarrierRequest runs B0 and returns; the driver runs the rest. A repeat of
// a known request is answered even while a step runs.
func (s *Service) BarrierRequest(ctx context.Context, request, allowlist []byte) (admin.SnapshotBarrierStatus, error) {
	if r, err := admin.DecodeSnapshotBarrierRequest(request); err == nil {
		set, _ := fsapi.ParseUUID(r.Set) // the codec checked the spelling
		if v, ok := s.view(set); ok && v.request == sha256.Sum256(request) {
			return s.status(set)
		}
	}
	if err := s.acquire(ctx); err != nil {
		return admin.SnapshotBarrierStatus{}, err
	}
	defer s.release()
	if s.superseded {
		return admin.SnapshotBarrierStatus{}, refuse(RefuseAuthorityChanged, "the service's authority was replaced")
	}
	if len(s.failed) > 0 { // retried by the driver only between barriers
		return admin.SnapshotBarrierStatus{}, refuse(RefuseBusy, "the pins of an earlier set are not installed yet")
	}
	return s.m.Request(context.WithoutCancel(ctx), request, allowlist)
}

// BarrierStatus reports the last published state; it never waits.
func (s *Service) BarrierStatus(_ context.Context, set string) (admin.SnapshotBarrierStatus, error) {
	id, err := fsapi.ParseUUID(set)
	if err != nil {
		return admin.SnapshotBarrierStatus{}, refuse(RefuseUnknownSet, "set %q", set)
	}
	return s.status(id)
}

// BarrierHoldAck records one hold-ack; the last one releases the barrier.
func (s *Service) BarrierHoldAck(ctx context.Context, ack []byte) (admin.SnapshotBarrierStatus, error) {
	if err := s.acquire(ctx); err != nil {
		return admin.SnapshotBarrierStatus{}, err
	}
	defer s.release()
	return s.m.HoldAck(context.WithoutCancel(ctx), ack)
}

// BarrierRelease with abort ends a barrier that has not ended, cutting a
// running gate close or capture short; without abort, and after the end, it
// only reports the state.
func (s *Service) BarrierRelease(ctx context.Context, set string, abort bool) (admin.SnapshotBarrierStatus, error) {
	st, err := s.BarrierStatus(ctx, set)
	if err != nil || !abort || st.Outcome != nil {
		return st, err
	}
	s.preempt(1)
	defer s.preempt(-1)
	if err := s.acquire(ctx); err != nil {
		return admin.SnapshotBarrierStatus{}, err
	}
	defer s.release()
	id, _ := fsapi.ParseUUID(set) // BarrierStatus parsed it
	st, err = s.m.Abort(context.WithoutCancel(ctx), id, snapshot.ReasonOperator)
	if errors.Is(err, errPins) {
		s.report(err) // the abort is durable; the driver retries the pins
		return s.m.Status(id)
	}
	return st, err
}

// Supersede ends the service's authority: no barrier starts any more, and the
// running one ends with ABORTED(transition), cutting a gate close or a
// capture short. It returns nil once that record is durable (or no barrier
// was running) and an error otherwise; the caller then retries it, and only
// after nil closes this service and opens the next one over the same log.
// ctx bounds the wait for the machine, not the record. Until Supersede
// returns, Config.Current alone keeps a barrier from completing.
func (s *Service) Supersede(ctx context.Context) error {
	s.preempt(1)
	defer s.preempt(-1)
	select {
	case s.lock <- struct{}{}:
	case <-ctx.Done():
		return fmt.Errorf("barrier: a step still runs: %w", ctx.Err())
	}
	defer s.release()
	s.superseded = true
	if s.m.active == nil {
		return nil
	}
	err := s.m.abort(context.WithoutCancel(ctx), s.m.active.st, snapshot.ReasonTransition)
	if errors.Is(err, errPins) {
		s.report(err) // the abort is durable; the next service needs the pins
		return nil
	}
	return err
}

// preempt counts a waiting abort and ends the running step; while one
// waits, the driver starts no step.
func (s *Service) preempt(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.aborts += n
	if n > 0 && s.cancel != nil {
		s.cancel()
	}
}

func (s *Service) acquire(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, acquireTimeout)
	defer cancel()
	if s.run.Err() == nil {
		select {
		case s.lock <- struct{}{}:
			if s.run.Err() == nil {
				return nil
			}
			<-s.lock
		case <-ctx.Done():
		case <-s.run.Done():
		}
	}
	return refuse(RefuseStepRunning, "a barrier step is running or the service is closed; inspect status and retry")
}

// release publishes what the call changed, frees the machine and wakes the
// driver.
func (s *Service) release() {
	s.publish()
	<-s.lock
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// publish copies every set's state for status; the caller holds the lock.
func (s *Service) publish() {
	at := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	for set, st := range s.m.sets {
		if v, ok := s.views[set]; ok && v.status.Outcome != nil {
			continue // an ended set changes only through kind 26, not served here
		}
		if status, err := s.m.Status(set); err == nil {
			s.views[set] = view{status: status, request: st.requested.Request, at: at}
		}
	}
}

func (s *Service) view(set record.UUID) (view, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.views[set]
	return v, ok
}

// status is the published state with the deadline counted down to now.
func (s *Service) status(set record.UUID) (admin.SnapshotBarrierStatus, error) {
	v, ok := s.view(set)
	if !ok {
		return admin.SnapshotBarrierStatus{}, refuse(RefuseUnknownSet, "set %s", set)
	}
	if left := v.status.DeadlineRemainingMS; left != nil {
		gone := uint64(max(s.now()-v.at, 0).Milliseconds())
		v.status.DeadlineRemainingMS = ptrTo(*left - min(gone, *left))
	}
	return v.status, nil
}

// drive advances the machine while it has work and sleeps otherwise.
func (s *Service) drive() {
	defer close(s.done)
	timer := time.NewTimer(servicePoll)
	defer timer.Stop()
	for {
		var tick <-chan time.Time
		if s.advance() {
			timer.Reset(servicePoll)
			tick = timer.C
		}
		select {
		case <-tick:
		case <-s.wake:
		case <-s.run.Done():
			return
		}
	}
}

// advance runs the machine as far as it goes and reports whether it still
// has work: a running barrier, a pending reopen or a failed pin install.
func (s *Service) advance() bool {
	s.mu.Lock()
	waiting := s.aborts > 0
	s.mu.Unlock()
	if waiting {
		return true
	}
	if s.acquire(s.run) != nil {
		return s.run.Err() == nil // an admin call holds the machine: retry
	}
	defer func() { <-s.lock }()
	if s.m.active == nil { // before a pending reopen: pins, then admission
		for set, pins := range s.failed {
			if err := (servicePins{s}).SetPins(set, pins); err != nil {
				s.report(err)
			}
		}
	}
	if s.m.active != nil || s.m.ReopenPending() {
		s.driving = true
		_, err := s.m.Advance(context.WithoutCancel(s.run))
		s.driving = false
		var r *Refusal
		if err != nil && !errors.As(err, &r) { // no-barrier: only a reopen was pending
			s.report(err)
		}
		s.publish()
	}
	return s.m.active != nil || s.m.ReopenPending() || len(s.failed) > 0
}

// step is the context of one gate close or capture: it ends with the
// phase's deadline, a waiting abort and Close. The machine still decides
// expiry on its own clock. The caller holds the lock.
func (s *Service) step() (context.Context, func()) {
	left := time.Duration(*s.m.remaining(s.m.active)+2) * time.Millisecond
	ctx, cancel := context.WithTimeout(s.run, left)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.aborts > 0 {
		cancel()
	}
	s.cancel = cancel
	return ctx, func() {
		s.mu.Lock()
		s.cancel = nil
		s.mu.Unlock()
		cancel()
	}
}

type serviceGate struct {
	s    *Service
	gate Gate
}

func (g serviceGate) Close(_ context.Context, closure record.UUID) error {
	ctx, end := g.s.step()
	defer end()
	return g.gate.Close(ctx, closure)
}

func (g serviceGate) Open(ctx context.Context, closure record.UUID) error {
	ctx, limit := context.WithoutCancel(ctx), reopenTimeout
	if g.s.driving {
		g.s.publish() // the terminal record is durable: status need not wait
		ctx, limit = g.s.run, driverReopenTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	return g.gate.Open(ctx, closure)
}

type serviceCapture struct {
	s       *Service
	capture Capturer
}

func (c serviceCapture) Capture(_ context.Context, closure record.UUID) (Capture, error) {
	ctx, end := c.s.step()
	defer end()
	return c.capture.Capture(ctx, closure)
}

// servicePins remembers a failed install, so that a barrier that ended
// meanwhile still gets the pins its CUT record requires.
type servicePins struct{ s *Service }

func (p servicePins) SetPins(set record.UUID, pins []retention.Pin) error {
	err := p.s.pins.SetPins(set, pins)
	if err != nil {
		p.s.failed[set] = pins
	} else {
		delete(p.s.failed, set)
	}
	return err
}
