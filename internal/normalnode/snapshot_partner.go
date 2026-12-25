package normalnode

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/promise"
)

// The snapshot barrier's record exchange between A and B (task bb5;
// docs/spec/Backup-policy/03-stale-clients-restore-sn09-sn10.md). A asks over
// the session to its owner partner and B answers beside the carrier's worker, so
// that a slow disk under B's store holds up nothing else on the session. The
// Authorizer passes an ask only from the installed A to the installed B on a
// READY session, and nothing once a promise closed the authority.

// SnapshotAnswerer is B's record store (book.Book.Answer). authority returns
// the asker's authority while it is installed here and no promise closed it.
// It waits for no disk and no session.
type SnapshotAnswerer func(ctx context.Context, ask record.SnapshotAsk, authority func() (record.NormalAuthority, error)) (record.SnapshotAnswer, error)

type snapshotPartner struct {
	carrier  *SessionCarrier
	promises *promise.Store
	serving  chan struct{} // capacity 1: held while the store works on an ask

	mu      sync.Mutex
	answer  SnapshotAnswerer
	waiting map[record.UUID]chan record.SnapshotAnswer // by nonce
}

// snapshotAskTimeout bounds the wait for B's answer, from the end of the send,
// when the caller sets no shorter limit.
const snapshotAskTimeout = 5 * time.Second

// AnswerSnapshots makes answer the store this node answers A's asks from.
// Before it, and after nil, every answer is BUSY.
func (r *Replication) AnswerSnapshots(answer SnapshotAnswerer) {
	if r.snapshot == nil {
		return
	}
	r.snapshot.partner.mu.Lock()
	defer r.snapshot.partner.mu.Unlock()
	r.snapshot.partner.answer = answer
}

// snapshotControl serves an ask or hands an answer to its asker. An answer
// nobody waits for is late and ignored. It never waits for the store: the store
// works on one ask at a time, and until then every other one is answered BUSY.
func (r *Replication) snapshotControl(ctx context.Context, s *SessionCarrier, l carrierLink, c record.NormalControl) error {
	if r.snapshot == nil || c.Header != reversed(l.header) {
		return errors.New("normalnode: snapshot record exchange outside its session")
	}
	p := &r.snapshot.partner
	if a, ok := c.Payload.(record.SnapshotAnswer); ok {
		p.mu.Lock()
		defer p.mu.Unlock()
		if out := p.waiting[a.Nonce]; out != nil {
			delete(p.waiting, a.Nonce)
			out <- a // capacity 1
		}
		return nil
	}
	ask := c.Payload.(record.SnapshotAsk)
	p.mu.Lock()
	answer := p.answer
	p.mu.Unlock()
	busy := record.SnapshotAnswer{Nonce: ask.Nonce, State: record.SnapshotBusy}
	if answer == nil {
		return s.controlTo(ctx, l.launch, busy)
	}
	select {
	case p.serving <- struct{}{}:
	default:
		return s.controlTo(ctx, l.launch, busy)
	}
	// Held until the store is done: a takeover that stopped B's right waits for the write.
	done, err := r.partnerRight(c.Header.Authority)
	if err != nil {
		<-p.serving
		s.note(fmt.Errorf("normalnode: snapshot ask %d: %w", ask.Op, err))
		return s.controlTo(ctx, l.launch, busy)
	}
	go func() {
		// The end of the carrier must not cut the store's write short.
		a, err := answer(context.WithoutCancel(ctx), ask, func() (record.NormalAuthority, error) { return r.openAuthority(c.Header.Authority) })
		done()
		<-p.serving // before the reply: the next ask may follow it at once
		if err != nil {
			s.note(fmt.Errorf("normalnode: snapshot ask %d: %w", ask.Op, err))
		}
		if err := s.controlTo(ctx, l.launch, a); err != nil {
			s.note(fmt.Errorf("normalnode: answer to snapshot ask %d: %w", ask.Op, err))
		}
	}()
	return nil
}

// openAuthority returns the authority with this hash while it is installed and
// not promised away. It holds nothing: a promise or an install may follow at
// once, and never waits for what the caller does next. The caller orders that
// against the later sequencer's reads, which come after its install
// (book.decideLocked).
func (r *Replication) openAuthority(hash record.Hash) (record.NormalAuthority, error) {
	authority, now, _, ok := r.installedAt()
	if !ok || now != hash || r.auth.Permitted(r.local) == 0 {
		return record.NormalAuthority{}, ErrSnapshotAuthority
	}
	if p := r.snapshot.partner.promises; p != nil {
		if err := p.Closed(authority); err != nil {
			return record.NormalAuthority{}, err
		}
	}
	return authority, nil
}

// note records an error that keeps its session.
func (s *SessionCarrier) note(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastErr = err
}

// SnapshotLink is A's side of one install: its stream and its session with B
// (book.Link).
type SnapshotLink struct {
	r       *Replication
	in      SnapshotInstall
	sending chan struct{} // capacity 1: held while an ask is being sent
}

// SnapshotLink returns the link of the install in.
func (r *Replication) SnapshotLink(in SnapshotInstall) SnapshotLink {
	return SnapshotLink{r: r, in: in, sending: make(chan struct{}, 1)}
}

// Place writes payload durably at the next position of A's origin stream. A
// frame with an error may be there or not. With segment.ErrNoRoom there is no
// frame: nothing was written, and another record takes the position.
func (k SnapshotLink) Place(ctx context.Context, set record.UUID, payload any) ([]byte, error) {
	cl, err := k.r.snapshotClosure(k.in.Generation, k.in.Authority.Closure)
	if err != nil {
		return nil, err
	}
	var frame []byte
	_, err = cl.serial.Place(ctx, func(position uint64) ([]byte, error) {
		var err error
		frame, err = record.EncodeNormal(record.NormalRecord{Stream: cl.serial.Stream(), Sequence: position, Operation: set, Creator: k.r.local, Payload: payload})
		return frame, err
	})
	if errors.Is(err, segment.ErrNoRoom) {
		return nil, err
	}
	return frame, err
}

// Ask sends ask to B and waits for the answer. An error leaves open what B
// did.
func (k SnapshotLink) Ask(ctx context.Context, ask record.SnapshotAsk) (record.SnapshotAnswer, error) {
	p := &k.r.snapshot.partner
	if p.carrier == nil {
		return record.SnapshotAnswer{}, fmt.Errorf("%w: no session carrier", ErrNotReady)
	}
	nonce, err := newCorrelation()
	if err != nil {
		return record.SnapshotAnswer{}, err
	}
	ask.Nonce = nonce
	out := make(chan record.SnapshotAnswer, 1)
	p.mu.Lock()
	p.waiting[nonce] = out
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		delete(p.waiting, nonce)
	}()
	if err := k.send(ctx, ask); err != nil {
		return record.SnapshotAnswer{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, snapshotAskTimeout)
	defer cancel()
	select {
	case a := <-out:
		return a, nil
	case <-ctx.Done():
		return record.SnapshotAnswer{}, fmt.Errorf("normalnode: B did not answer a snapshot ask: %w", ctx.Err())
	}
}

// send returns once ask is written to the session, or when ctx ends. In that
// case the ask is still sent, for as long as the transport lets any message
// wait (its write timeout): a context that ends while a frame is queued closes
// the session with all that is queued on it. An install closes the session, so
// no ask outlives its install. A's right is held until the ask is sent.
func (k SnapshotLink) send(ctx context.Context, ask record.SnapshotAsk) error {
	select {
	case k.sending <- struct{}{}:
	case <-ctx.Done():
		return fmt.Errorf("normalnode: B does not read an earlier snapshot ask: %w", ctx.Err())
	}
	sent := make(chan error, 1)
	err := ctx.Err() // a caller that is gone already sends nothing
	if err == nil {
		err = k.r.SnapshotCurrent(k.in.Generation) // the wait may have been long
	}
	leave := func() {}
	if err == nil {
		leave, err = k.enter()
	}
	if err == nil {
		err = k.r.snapshot.partner.carrier.detached(func(ctx context.Context, s *SessionCarrier) {
			err := s.controlTo(ctx, k.in.Authority.OwnerPartner, ask)
			leave()
			<-k.sending
			sent <- err
		})
		if err != nil {
			leave() // nothing is sent
		}
	}
	if err != nil {
		<-k.sending
		return err
	}
	select {
	case err := <-sent:
		return err
	case <-ctx.Done():
		return fmt.Errorf("normalnode: B does not read a snapshot ask: %w", ctx.Err())
	}
}

// enter takes the right of A for one ask.
func (k SnapshotLink) enter() (leave func(), err error) {
	cl, err := k.r.snapshotClosure(k.in.Generation, k.in.Authority.Closure)
	if err != nil {
		return nil, err
	}
	return cl.serial.enter()
}

// detached runs send in its own goroutine, with a context that ends only when
// the carrier closes. Close waits for it.
func (s *SessionCarrier) detached(send func(context.Context, *SessionCarrier)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrCarrierClosed
	}
	s.readers.Add(1)
	go func() {
		defer s.readers.Done()
		send(s.readCtx, s)
	}()
	return nil
}
