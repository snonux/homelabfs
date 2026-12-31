package nfsfront

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// ObjectObserver releases the publication gate for one previously
// dispatched RPC. It must honor ctx and wait for confirmation from the
// origin before returning nil. Failure or absence of this call must leave
// the gate closed. The gate spans all fsapi calls bearing the same XID.
type ObjectObserver interface {
	Observed(context.Context, uint32) error
	// Lost says that an answer went out, or began to, and that its receipt or
	// its release failed. No RPC follows it. It may repeat a failed Observed.
	Lost()
}

type objectKey struct{}

type objectObservation struct {
	xid        uint32
	dispatched bool // written and read only by the connection owner
}

// ObjectXID identifies the enclosing lab RPC on an fsapi dispatch.
// Only this one session can use the observer. XIDs do not identify
// durable mutations and cannot authorize a retransmission.
func ObjectXID(ctx context.Context) (uint32, bool) {
	rpc, ok := ctx.Value(objectKey{}).(*objectObservation)
	if !ok {
		return 0, false
	}
	return rpc.xid, true
}

func (c *Config) checkObjectObserver() error {
	if c.ObjectObserver == nil {
		return nil
	}
	switch v := reflect.ValueOf(c.ObjectObserver); v.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		if v.IsNil() {
			return fmt.Errorf("nfsfront: %w: nil object observer", fsapi.Invalid)
		}
	}
	if !c.ObjectMode || c.MaxConnections < 0 || c.MaxConnections > 1 || len(c.Clients) != 1 ||
		!c.Clients[0].IsValid() || c.Clients[0].IsUnspecified() || c.Clients[0].IsMulticast() ||
		c.IOBytes > 16<<10 || c.DuplicateCacheEntries != 0 || c.Trace != nil {
		return fmt.Errorf("nfsfront: %w: observed object mode needs one client, one connection, at most 16 KiB I/O and no cache or trace", fsapi.Invalid)
	}
	c.MaxConnections, c.OpenHandles = 1, -1
	return nil
}

// A closed TCP socket cannot prove that the client observed its reply.
// After loss, even a successful connection drain permits no later Grant.
func (a *Authority) loseObservation() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.serving, a.unconfirmed = false, true
	a.settle()
}

func (a *Authority) observationError() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.unconfirmed {
		return ErrNotClosed
	}
	return nil
}

// No idle worker, handles or reference table to drain. Stop listening
// first and interrupt the one owner's socket and observer. A service
// operation still belongs to the service until it completes. On timeout
// the owner stays bound to its authority and shutdown fails closed.
func (s *Server) closeObserved() error {
	s.mu.Lock()
	var err error
	if !s.closed {
		s.closed = true
		close(s.stop)
		for _, p := range s.ports {
			if p.l != nil {
				err = errors.Join(err, p.l.Close())
				p.l = nil
			}
		}
	}
	var gone <-chan struct{}
	for c := range s.conns {
		c.signal(endReset)
		gone = c.gone
	}
	s.mu.Unlock()
	s.wg.Wait()
	if gone != nil {
		timer := time.NewTimer(DefaultDrainLimit)
		defer timer.Stop()
		select {
		case <-gone:
		case <-timer.C:
			return errors.Join(err, ErrNotClosed)
		}
	}
	s.connWG.Wait()
	return errors.Join(err, s.auth.observationError())
}

// The handshake must finish before even MOUNT or NULL can run. One
// successfully admitted connection per Server, including across epochs.
func (s *Server) serveObserved(conn *served) error {
	hello, err := s.objectRecord(conn, false, 48)
	if err != nil {
		return err
	}
	xid, ok := objectHello(hello)
	if !ok {
		return errObjectProtocol
	}
	epoch, admitted := s.auth.admit(conn)
	if !admitted {
		return errDropped
	}
	defer s.auth.done()
	s.mu.Lock()
	stopped := s.closed || s.objectSession
	s.objectSession = true
	s.mu.Unlock()
	if stopped {
		return errEnding
	}
	if err := s.reply(conn, accepted(xid, acceptSuccess).b, epoch, true); err != nil {
		return err
	}
	var previous uint32
	for {
		msg, err := s.objectRecord(conn, true, s.c.IOBytes+1024)
		if err != nil {
			return err
		}
		c, ok := objectDataCall(msg)
		if !ok || c.xid <= previous {
			return errObjectProtocol
		}
		previous = c.xid
		s.counters.calls.Add(1)
		if err := s.observedCall(conn, epoch, c); err != nil {
			return err
		}
	}
}

func (s *Server) observedCall(conn *served, epoch uint64, c *call) error {
	if !s.auth.current(epoch) || conn.objectContext.Err() != nil {
		return errDropped
	}
	rpc := &objectObservation{xid: c.xid}
	c.epoch = epoch
	ctx := context.WithValue(conn.objectContext, objectKey{}, rpc)
	var reply []byte
	if c.prog == progNFS {
		reply = s.checked(ctx, c)
	} else {
		reply = s.dispatch(ctx, c) // MOUNT never calls the filesystem
	}
	confirmed := false
	defer func() {
		if rpc.dispatched && !confirmed {
			s.auth.loseObservation()
			s.c.ObjectObserver.Lost()
		}
	}()
	if err := s.reply(conn, reply, epoch, true); err != nil {
		return err
	}
	msg, err := s.objectRecord(conn, false, 76)
	if err != nil {
		return err
	}
	ack, ok := objectReceipt(msg, c.xid, reply)
	if !ok || !s.auth.current(epoch) || ctx.Err() != nil {
		return errObjectProtocol
	}
	if rpc.dispatched {
		ctx, cancel := context.WithTimeout(ctx, s.c.RecordTimeout)
		defer cancel()
		if err := s.c.ObjectObserver.Observed(ctx, c.xid); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		confirmed = true
	}
	return s.reply(conn, accepted(ack, acceptSuccess).b, epoch, true)
}
