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
	// partnerTimeout bounds one exchange with B in the driver, and
	// adminPartnerTimeout each of the two inside a hold-ack or abort call.
	partnerTimeout      = 2 * time.Second
	adminPartnerTimeout = 300 * time.Millisecond
)

// The operations of the driver that a Service reports on.
const (
	ReportStep = "step" // a step of the running barrier, or a pending reopen
	ReportPins = "pins" // the install of the pins of a set that has ended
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
// A Service belongs to one install of an authority. After another install its
// owner closes it. It writes nothing more: A's stream then belongs to the new
// install, whose service, on whichever node is A, ends the open set
// (daemoncli/snapshotserve.go).
type Service struct {
	m      *Machine
	now    func() time.Duration
	report func(string, error)

	lock chan struct{} // guards m, failed and driving
	// driving marks a machine call of the driver.
	driving bool
	// failed are the pins whose last install failed; retried by the driver.
	failed map[record.UUID][]retention.Pin
	pins   Pinner

	run  context.Context
	stop context.CancelFunc
	wake chan struct{}
	done chan struct{}

	mu sync.Mutex // guards the fields below
	// unpinned are the sets whose pins are not known to be installed: their
	// CUT record is being written, or the last install failed.
	unpinned map[record.UUID]struct{}
	views    map[record.UUID]view
	cancel   context.CancelFunc // ends the running Close or Capture
	aborts   int                // aborts waiting for the machine
}

// view is a set's published state.
type view struct {
	status  admin.SnapshotBarrierStatus
	request record.Hash
	at      time.Duration
}

// NewService opens the machine over log (ending an interrupted barrier as Open
// does and reopening a gate that outlived the last service) and
// starts the driver, which retries a reopen that failed here. report, when set,
// receives the result of every try of an operation (ReportStep, ReportPins): an
// error each time it fails, and nil each time it succeeds or has nothing left
// to do. The driver may retry every servicePoll without end, so report decides
// what to log. It is called with the machine held and must not call the Service.
// The caller releases log after Close.
func NewService(ctx context.Context, log Records, cfg Config, report func(op string, err error)) (*Service, error) {
	if cfg.Gate == nil || cfg.Capture == nil || cfg.Pins == nil {
		return nil, errors.New("barrier: incomplete service config")
	}
	if report == nil {
		report = func(string, error) {}
	}
	s := &Service{now: cfg.Now, report: report, lock: make(chan struct{}, 1), failed: map[record.UUID][]retention.Pin{}, pins: cfg.Pins,
		wake: make(chan struct{}, 1), done: make(chan struct{}), views: map[record.UUID]view{}, unpinned: map[record.UUID]struct{}{}}
	s.run, s.stop = context.WithCancel(context.Background())
	log, cfg.Gate, cfg.Capture, cfg.Pins = serviceRecords{log, s}, serviceGate{s, cfg.Gate}, serviceCapture{s, cfg.Capture}, servicePins{s}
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
		s.report(ReportPins, err) // the abort is durable; the driver retries the pins
		return s.m.Status(id)
	}
	return st, err
}

// BackupRelease runs one backup-release (admin.BackupReleaser). It waits for B
// at most three times adminPartnerTimeout: to settle, decide and settle again.
func (s *Service) BackupRelease(ctx context.Context, in admin.BackupReleaseInput) (admin.BackupReleaseResult, error) {
	if err := s.acquire(ctx); err != nil {
		return admin.BackupReleaseResult{}, err
	}
	defer s.release()
	out, err := s.m.BackupRelease(context.WithoutCancel(ctx), in)
	if errors.Is(err, errReleasePins) {
		s.report(ReportPins, err) // the release is durable; the driver retries the pins
		err = nil
	}
	if req, err := admin.DecodeBackupReleaseRequest(in.Request); err == nil {
		s.republish(req.Set) // after an error too: the release may be pending
	}
	return out, err
}

// republish replaces the published state of an ended set, which publish keeps.
func (s *Service) republish(name string) {
	set, _ := fsapi.ParseUUID(name) // the codec checked the spelling
	status, err := s.m.Status(set)
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.views[set]
	v.status, v.at = status, s.now()
	s.views[set] = v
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
			continue // an ended set changes only in BackupRelease, which republishes it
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
	if s.acquire(s.run) != nil {
		return s.run.Err() == nil // an admin call holds the machine: retry
	}
	defer func() { <-s.lock }()
	s.mu.Lock()
	waiting := s.aborts > 0 // read with the machine: it may have come during the wait
	s.mu.Unlock()
	if waiting {
		return true
	}
	if s.m.active == nil { // before a pending reopen: pins, then admission
		for set, pins := range s.failed {
			if err := (servicePins{s}).SetPins(set, pins); err != nil {
				s.report(ReportPins, err)
			}
		}
	}
	if len(s.failed) == 0 {
		s.report(ReportPins, nil)
	}
	return s.advanceMachine() || len(s.failed) > 0
}

// advanceMachine is the machine's part of advance: it returns whether a barrier
// still runs or a reopen is pending. Without either, nothing is left to fail:
// an abort by an operator ends a failing step too.
func (s *Service) advanceMachine() bool {
	work := func() bool { return s.m.active != nil || s.m.ReopenPending() }
	if work() {
		s.driving = true
		_, err := s.m.Advance(context.WithoutCancel(s.run))
		s.driving = false
		var r *Refusal
		if !errors.As(err, &r) { // no-barrier: only a reopen was pending
			s.report(ReportStep, err)
		}
		s.publish()
	}
	if work() {
		return true
	}
	s.report(ReportStep, nil)
	return false
}

// step is the context of one gate close or capture: it ends with the
// phase's deadline, a waiting abort and Close. The machine still decides
// expiry on its own clock. The caller holds the lock.
func (s *Service) step() (context.Context, func()) {
	return s.interruptible(time.Duration(*s.m.remaining(s.m.active)+2) * time.Millisecond)
}

// interruptible is a context that ends after limit, with a waiting abort and
// with Close. The caller holds the lock.
func (s *Service) interruptible(limit time.Duration) (context.Context, func()) {
	ctx, cancel := context.WithTimeout(s.run, limit)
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

// serviceRecords bounds the round trips to B. The driver retries them.
type serviceRecords struct {
	Records
	s *Service
}

// Append marks a set as not pinned before its CUT record can be durable. The
// mark goes with the install of the pins. A CUT whose write failed keeps it:
// the record may be durable all the same.
func (r serviceRecords) Append(ctx context.Context, creator record.Launch, kind uint16, body []byte) (record.NormalRef, error) {
	if kind == snapshot.BarrierKind {
		if b, err := snapshot.DecodeBarrier(body); err == nil && b.Phase == snapshot.PhaseCut {
			r.s.markPins(b.Set, false)
		}
	}
	return r.Records.Append(ctx, creator, kind, body)
}

func (s *Service) markPins(set record.UUID, installed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if installed {
		delete(s.unpinned, set)
	} else {
		s.unpinned[set] = struct{}{}
	}
}

// Pins returns what read finds in the table of installed pins, or an error
// while a set's pins are missing there. No CUT record becomes durable during
// the call.
func (s *Service) Pins(read func() []retention.Pin) ([]retention.Pin, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for set := range s.unpinned {
		return nil, fmt.Errorf("barrier: the pins of set %s are not installed", set)
	}
	return read(), nil
}

func (r serviceRecords) ask(ctx context.Context) (context.Context, func()) {
	switch {
	case r.s.m == nil: // Open, under the context of NewService
		return context.WithTimeout(ctx, partnerTimeout)
	case r.s.driving:
		return r.s.interruptible(partnerTimeout)
	}
	return context.WithTimeout(r.s.run, adminPartnerTimeout)
}

func (r serviceRecords) Settle(ctx context.Context) error {
	ctx, end := r.ask(ctx)
	defer end()
	return r.Records.Settle(ctx)
}

func (r serviceRecords) Decide(ctx context.Context, body []byte) error {
	ctx, end := r.ask(ctx)
	defer end()
	return r.Records.Decide(ctx, body)
}

func (r serviceRecords) DecideRelease(ctx context.Context, release []byte) error {
	ctx, end := r.ask(ctx)
	defer end()
	return r.Records.DecideRelease(ctx, release)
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
	p.s.markPins(set, err == nil)
	if err != nil {
		p.s.failed[set] = pins
	} else {
		delete(p.s.failed, set)
	}
	return err
}
