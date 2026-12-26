package normalnode

import (
	"context"
	"fmt"
	"sync"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// RequestReply states that end a request which A never granted, beside
// replyBusy (snapshot_gate.go).
const (
	replyDenied      uint8 = 2
	replyUnsupported uint8 = 7
)

// waiter is one call that waits for A on one session. wake ends its wait; what
// is known then is in reply. A waiter without a reply lost its session, or
// what it waits for comes from somewhere else (origin.Wait).
type waiter struct {
	header record.ControlHeader // A to this node, on the call's session
	wake   context.CancelFunc
	reply  *record.NormalControl
}

// clientReplies hands A's REQUEST and READ replies to the calls that wait for
// them, and wakes the calls of a session that ended. Its lock is a leaf, and
// nothing in it waits: observe runs on the carrier's worker.
type clientReplies struct {
	mu      sync.Mutex
	waiting map[fsapi.UUID]*waiter // by operation or read ID
}

// add registers a call that waits on the session of header (this node to A).
// The context ends when the wait does.
func (w *clientReplies) add(ctx context.Context, id fsapi.UUID, header record.ControlHeader) (context.Context, *waiter) {
	ctx, cancel := context.WithCancel(ctx)
	call := &waiter{header: reversed(header), wake: cancel}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.waiting[id] = call
	return ctx, call
}

// take ends a wait and returns A's reply, or nil.
func (w *clientReplies) take(id fsapi.UUID, call *waiter) *record.NormalControl {
	call.wake()
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.waiting, id)
	return call.reply
}

// observe is the carrier's Observe. A reply on another session than the
// call's, one that no call waits for, and a REQUEST_REPLY that does not end
// the request are dropped.
func (w *clientReplies) observe(c record.NormalControl) {
	var id fsapi.UUID
	switch p := c.Payload.(type) {
	case record.ReadReply:
		id = p.Read
	case record.RequestReply:
		if p.State != replyDenied && p.State != replyBusy && p.State != replyUnsupported {
			return
		}
		id = p.Operation
	default:
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if call := w.waiting[id]; call != nil && call.header == c.Header && call.reply == nil {
		call.reply = &c
		call.wake()
	}
}

// ended wakes every call of a session that closed (OnSessionClose).
func (w *clientReplies) ended(session record.UUID) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, call := range w.waiting {
		if call.header.Session == session {
			call.wake()
		}
	}
}

// denial is the errno of a request that A refused.
func denial(c record.NormalControl) (fsapi.Errno, bool) {
	r, ok := c.Payload.(record.RequestReply)
	switch {
	case !ok:
		return fsapi.OK, false
	case r.State == replyBusy:
		return fsapi.Busy, true
	case r.State == replyUnsupported:
		return fsapi.Unsupported, true
	}
	return errnoOf(r.Code), true
}

// remoteReads carries one READ_REQUEST to A and returns the reply
// (allorigin.Reads). A sends nothing for a read it cannot serve, so the wait is
// bounded; a read has no effect, and an error is always true.
type remoteReads struct{ client *Client }

func (r remoteReads) Serve(ctx context.Context, request record.NormalControl) (record.NormalControl, error) {
	c := r.client
	q, ok := request.Payload.(record.ReadRequest)
	if !ok {
		return record.NormalControl{}, fmt.Errorf("normalnode: not a READ_REQUEST: %w", fsapi.Invalid)
	}
	q.AtLeast = c.newest(request.Header.Authority) // of every call of this node
	request.Payload = q
	if ctx.Err() != nil {
		return record.NormalControl{}, fsapi.Unavailable
	}
	ctx, call := c.replies.add(ctx, q.Read, request.Header)
	err := c.current(request.Header)
	if err == nil {
		// An early reply wakes this page's waiter. Keep its send alive,
		// but never give a later page more time than the entire read.
		send := sending(ctx)
		if deadline, ok := ctx.Deadline(); ok {
			var cancel context.CancelFunc
			send, cancel = context.WithDeadline(send, deadline)
			defer cancel()
		}
		err = c.carrier.Control(send, request.Header.Receiver, request)
	}
	if err == nil {
		<-ctx.Done()
	}
	reply := c.replies.take(q.Read, call)
	if err != nil {
		return record.NormalControl{}, fmt.Errorf("%w: %w", fsapi.Unavailable, err)
	}
	if reply == nil {
		return record.NormalControl{}, fmt.Errorf("normalnode: A did not answer the read: %w", fsapi.Unavailable)
	}
	if err := record.CheckReadReply(request, *reply); err != nil {
		return record.NormalControl{}, fmt.Errorf("%w: %w", fsapi.Unavailable, err)
	}
	c.saw(reply.Payload.(record.ReadReply).Cut)
	return *reply, nil
}
