package participant

// Who may ask (T6 slice 6d, C19, task ad5; docs/spec/Takeover/12-participant-messages.md, "Who
// may ask"). The Door asks it for each request. No daemon asks a door yet.

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Attempts reads etcd linearizably, with the rights of a daemon (coord.Client).
type Attempts interface {
	GetAttempt(context.Context, fsapi.UUID) (coord.AttemptRecord, error)
	GetReservation(context.Context, fsapi.UUID) (coord.ReservationRecord, error)
}

var (
	errNoAttempt     = errors.New("participant: etcd has no such attempt")
	errNotController = errors.New("participant: the asker is not the controller of the attempt")
	errDenied        = errors.New("participant: etcd denies the read of the attempt")
	errUnread        = errors.New("participant: the attempt in etcd cannot be read")
)

// shownError is an error for the controller of the attempt. Only Door.Ask makes one, so nobody
// else is ever told a refusal by name. since is the first time without a break that the attempt was told the
// same.
type shownError struct {
	error
	since time.Time
}

func (e *shownError) Unwrap() error { return e.error }

// noRightError is the word of etcd that this asker has no right, or that nobody can know it before
// a person looked. Only askers.right makes one: what the asker is told follows from this look alone,
// and from no other error (C42).
type noRightError struct{ error }

func (e *noRightError) Unwrap() error { return e.error }

// askers knows whose the attempts are that this launch was asked for.
type askers struct {
	etcd Attempts

	last time.Duration // Door.last

	mu      sync.Mutex // never held over a read
	known   map[record.UUID]*known
	looking map[record.UUID]bool // nodes that a look runs for
}

// known is what etcd said of one attempt, which never changes: its record, and the volumes whose
// reservation named it. A reservation may be lost later, which the counters are for.
type known struct {
	attempt  coord.Attempt
	reserved map[record.UUID]bool
}

// right is nil only if from is the controller of the attempt. It looks at nothing of the node, and
// what is in RAM serves the controller only: anybody else is told what etcd says now, or he would
// learn from it which attempts this node was asked for.
func (s *askers) right(ctx context.Context, from record.Launch, attempt record.UUID) error {
	err := s.look(ctx, from, attempt)
	if err == nil || errors.Is(err, ErrNotYet) {
		return err
	}
	return &noRightError{err}
}

func (s *askers) look(ctx context.Context, from record.Launch, attempt record.UUID) error {
	owner := coord.Launch{Node: from.Node, Incarnation: from.Incarnation}
	s.mu.Lock()
	if k := s.known[attempt]; k != nil && k.attempt.Controller == owner {
		s.mu.Unlock()
		return nil
	}
	// One look at a time for each asking node, so that a wrong asker holds up nobody else (C45).
	if s.looking[from.Node] {
		s.mu.Unlock()
		return fmt.Errorf("%w: another look for node %v runs", ErrNotYet, from.Node)
	}
	s.looking[from.Node] = true
	s.mu.Unlock()
	came := make(chan error, 1)
	go func() {
		err := s.read(ctx, from, owner, attempt)
		s.mu.Lock()
		delete(s.looking, from.Node)
		s.mu.Unlock()
		came <- err
	}()
	err, ok := await(ctx, s.last, came)
	if !ok {
		return fmt.Errorf("%w: the look at attempt %v still runs: %w", ErrNotYet, attempt, ctx.Err())
	}
	return err
}

// read asks etcd whether owner, by the launch from, is the controller of the attempt.
func (s *askers) read(ctx context.Context, from record.Launch, owner coord.Launch, attempt record.UUID) error {
	rec, err := s.etcd.GetAttempt(ctx, attempt)
	switch {
	case errors.Is(err, coord.ErrNotFound):
		return fmt.Errorf("%w: %v", errNoAttempt, attempt)
	case err != nil:
		return unread(ctx, err)
	case rec.Attempt.Attempt != attempt:
		return fmt.Errorf("%w: it is the record of %v", errUnread, rec.Attempt.Attempt)
	case rec.Attempt.Controller != owner:
		return fmt.Errorf("%w: %v is the controller of attempt %v, and %v asked", errNotController, rec.Attempt.Controller, attempt, from)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.known[attempt] == nil {
		s.known[attempt] = &known{rec.Attempt, map[record.UUID]bool{}}
	}
	return nil
}

// may compares a request of the controller with its attempt. closures are those of the node's own
// disk, with every predecessor of the request.
func (s *askers) may(ctx context.Context, r Request, closures map[record.Hash]Closure) error {
	s.mu.Lock()
	k := s.known[r.Key.Attempt]
	if k == nil {
		s.mu.Unlock()
		return errNotController
	}
	reserved := maps.Clone(k.reserved)
	s.mu.Unlock()
	never := func(reason Reason, c Close) error { return &Refusal{Reason: reason, Predecessor: c.Predecessor} }
	if uint8(k.attempt.Trigger) != uint8(r.Trigger) {
		return never(ReasonDiffers, r.Closes[0])
	}
	for _, c := range r.Closes {
		if !slices.Contains(k.attempt.Predecessors, hex.EncodeToString(c.Predecessor[:])) {
			return never(ReasonDiffers, c)
		}
		var p record.TransitionPromise
		if hasPromise(r.Key.Code) {
			var err error
			if p, err = record.DecodeTransitionPromise(c.Promise); err != nil {
				return err
			}
		}
		for _, v := range closures[c.Predecessor].Authority.Volumes {
			i := slices.IndexFunc(k.attempt.Reserved, func(m coord.MemberReservation) bool { return m.Volume == v.Volume })
			if i < 0 || !slices.Contains(k.attempt.Members, v.Volume) {
				return never(ReasonDiffers, c)
			}
			if h := k.attempt.Reserved[i].History; hasPromise(r.Key.Code) && (h.Epoch != p.Epoch || h.CoordinatorTerm != p.Term) {
				return never(ReasonDiffers, c)
			}
		}
	}
	for _, c := range r.Closes { // etcd after all that needs none
		for _, v := range closures[c.Predecessor].Authority.Volumes {
			if reserved[v.Volume] {
				continue
			}
			rec, err := s.etcd.GetReservation(ctx, v.Volume)
			if errors.Is(err, coord.ErrNotFound) || err == nil && rec.Reservation.Attempt != r.Key.Attempt {
				return never(ReasonNotReserved, c)
			}
			if err != nil {
				return unread(ctx, err)
			}
			s.mu.Lock()
			k.reserved[v.Volume] = true
			s.mu.Unlock()
		}
	}
	return nil
}

// unread names a read that failed: etcd is away and the request may be sent again (ErrNotYet), or
// a person is needed.
func unread(ctx context.Context, err error) error {
	refused := coord.RefusedTLS("")
	switch {
	case errors.Is(err, coord.ErrDenied) || errors.As(err, &refused):
		return fmt.Errorf("%w: %w", errDenied, err)
	case errors.Is(err, coord.ErrUnavailable) || ctx.Err() != nil:
		return fmt.Errorf("%w: %w", ErrNotYet, err)
	}
	return fmt.Errorf("%w: %w", errUnread, err)
}
