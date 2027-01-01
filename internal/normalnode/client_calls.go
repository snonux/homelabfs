package normalnode

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/allorigin"
	"git.buetow.org/homelabfs/internal/replication/origin"
)

// The calls of the client path (client.go). A call is bound to the session with
// A that it starts on: the end of that session ends its wait.

// plan is the carrier's Planner at A (G-09).
func (c *Client) plan(_ context.Context, m record.NormalControl) (Planning, error) {
	q, ok := m.Payload.(record.Request)
	if !ok {
		return Planning{}, fmt.Errorf("normalnode: not a REQUEST: %w", fsapi.Invalid)
	}
	a, _, err := c.repl.clientAuthority()
	if err != nil {
		return Planning{}, err
	}
	return planningOf(q, a.Volumes[0].Volume, c.view)
}

// session returns the header, this node to A, of the READY session with A, and
// this node's origin.
func (c *Client) session(a record.NormalAuthority) (record.ControlHeader, *origin.Origin, error) {
	id, ok := c.repl.SessionWith(a.Sequencer.Node)
	if !ok {
		return record.ControlHeader{}, nil, ErrNotReady
	}
	header, err := c.repl.sessionHeader(id)
	if err != nil {
		return header, nil, err
	}
	if err := c.repl.Admit(reversed(header)); err != nil {
		return header, nil, err
	}
	o, err := c.repl.Origin()
	return header, o, err
}

// current reports whether the session of header is still bound. A call asks
// after it registered: from then on the end of the session wakes it. Without
// that, a session that ended in between would wake nobody, and a mutation that
// need not have been sent would end in doubt.
func (c *Client) current(header record.ControlHeader) error {
	if now, err := c.repl.sessionHeader(header.Session); err != nil || now != header {
		return fmt.Errorf("%w: the session with A ended", ErrNotReady)
	}
	return nil
}

// sending is the context of a Send inside a call. A's reply, which ends the
// call's own context, can arrive before the Send returned, and the transport
// closes the connection of a Send that is cancelled. The transport's write
// deadline bounds the Send.
func sending(ctx context.Context) context.Context { return context.WithoutCancel(ctx) }

// failed is the result of an error before anything had an effect.
func failed(err error) fsapi.Result {
	var code fsapi.Errno
	if !errors.As(err, &code) || code == fsapi.OK {
		code = fsapi.Unavailable
	}
	return fsapi.Result{Code: code}
}

// mutate runs one mutation from the REQUEST to the reply.
func (c *Client) mutate(call clientCall) fsapi.Result { return c.send(call, nil) }

// send is mutate; seen is what the origin found under the names of the call, if its
// intent says so. Unavailable means that this REQUEST had no effect and never will.
func (c *Client) send(call clientCall, seen *namedObjects) fsapi.Result {
	return c.sendID(call, seen, record.RequestID{})
}

// sendID sends the call again while A's gate is closed. No number goes with
// it there: prepareClient refuses the two together.
func (c *Client) sendID(call clientCall, seen *namedObjects, id record.RequestID) fsapi.Result {
	return c.throughGate(func() fsapi.Result { return c.sendOnce(call, seen, id) })
}

func (c *Client) sendOnce(call clientCall, seen *namedObjects, id record.RequestID) fsapi.Result {
	if c.ctx.Err() != nil {
		return fsapi.Result{Code: fsapi.Unavailable} // closed before it was sent
	}
	a, hash, err := c.repl.clientAuthority()
	if err != nil {
		return failed(err)
	}
	header, o, err := c.session(a)
	if err != nil {
		return failed(err)
	}
	if call.only.Valid() && header.Session != call.only {
		return failed(fsapi.Unavailable)
	}
	if c.repl.noSecondDisk(a) {
		return failed(fsapi.Unavailable) // before A gives a slot for it
	}
	stream := originStream(a, header.Sender.Node, c.repl.roles.cfg.Journal)
	call.names = a.NamesObjects()
	call.row, _ = a.Runs()
	request, object, err := c.claim(call, stream, seen)
	if err != nil {
		return failed(err)
	}
	if id.Valid() {
		if c.checkMutationSession(id.Session) != nil {
			return failed(fsapi.Stale)
		}
		request.Document.Internal.ID = id
	}
	ctx, wait := c.replies.add(c.ctx, request.Operation, header)
	if err = c.current(header); err != nil {
		c.replies.take(request.Operation, wait)
		return failed(err)
	}
	call.doubt.sends(request.Operation, object, hash, o)
	var expired bool
	if _, err = o.SubmitOn(sending(ctx), call.only, request); err == nil {
		expired = c.waitForMutation(ctx, o, request.Operation)
	}
	reply := c.replies.take(request.Operation, wait)
	result := c.settle(call.command, object, request.Operation, o, reply, err)
	if expired && result.Code == fsapi.IO {
		c.stopAdmission()
	}
	if result.Code == fsapi.IO {
		c.doubts(call, false)
	}
	return result
}

// A timeout only ends this wait. Settle still checks the origin and any
// denial that raced the timer before answering the caller.
func (c *Client) waitForMutation(ctx context.Context, o *origin.Origin, id fsapi.UUID) bool {
	if c.survives { // the end of the session ends the wait, or Quit: A can keep a session and never answer, as with a disk that hangs
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		defer cancel()
		defer context.AfterFunc(c.mount.quit, cancel)()
	} else if c.replyTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.replyTimeout)
		defer cancel()
	}
	_, err := o.Wait(ctx, id)
	return errors.Is(err, context.DeadlineExceeded)
}

// settle turns what the origin and A said about an operation into its result.
// Only the origin's Replied is a success, and only A's denial of a request that
// it never granted is a known failure. Anything else is in doubt.
func (c *Client) settle(command fsapi.Command, object fsapi.ObjectID, id fsapi.UUID, o *origin.Origin, reply *record.NormalControl, submit error) fsapi.Result {
	status, admitted := o.Status(id)
	if !admitted {
		return notAdmitted(submit)
	}
	if out, ok := o.Outcome(id); ok {
		c.saw(out.Cut)
		return outcome(command, object, out)
	}
	if status.Withdrawn { // this node stops (drain)
		return fsapi.Result{Code: fsapi.Unavailable}
	}
	// The origin hears of a denial before the call does, and that ends the call's wait
	// (origin.Wait). The reply alone counts if the origin was not admitted to it any more.
	if status.Denied != nil {
		reply = &record.NormalControl{Payload: *status.Denied}
	}
	if reply != nil && status.Grant == nil {
		if code, denied := denial(*reply); denied {
			o.Forget(id)
			return fsapi.Result{Code: code}
		}
	}
	return fsapi.Result{Code: fsapi.IO}
}

// notAdmitted is the result of a Submit that the origin refused before it
// registered or sent anything.
func notAdmitted(err error) fsapi.Result {
	switch {
	case errors.Is(err, origin.ErrFull):
		return fsapi.Result{Code: fsapi.NoSpace}
	case errors.Is(err, origin.ErrRefused):
		return fsapi.Result{Code: fsapi.Invalid} // it has no wire form
	}
	return fsapi.Result{Code: fsapi.Unavailable}
}

// outcome is the result of a Replied operation on object: what A granted
// before the choice, which is what O's durable result holds.
func outcome(command fsapi.Command, object fsapi.ObjectID, out origin.Outcome) fsapi.Result {
	if out.NoEffect || out.Result.Code != 0 { // no effect: cancelled by drain
		return fsapi.Result{Code: errnoOf(out.Result.Code)}
	}
	if command.Operation == fsapi.RenameOp && len(out.After) == 0 {
		return fsapi.Result{} // both names are the same object: a success that changes nothing
	}
	i := slices.IndexFunc(out.After, func(e record.ObjectEdit) bool { return e.Object == object })
	if i < 0 || command.Operation == fsapi.Write && out.Result.AcceptedBytes != uint64(len(command.Data)) {
		return fsapi.Result{Code: fsapi.IO} // committed, but not what was asked for
	}
	m := out.After[i].After
	return fsapi.Result{Count: int64(out.Result.AcceptedBytes), Attr: &fsapi.Attr{Object: object, Kind: fsapi.Kind(m.Type), UID: m.UID, GID: m.GID, Mode: m.Mode,
		Size: int64(m.Size), Nlink: m.Nlink, Revision: m.Revision, Atime: m.Atime, Mtime: m.Mtime, Ctime: m.Ctime}}
}

// claim builds the REQUEST of a call under fresh IDs, and names the object that
// it creates or changes.
func (c *Client) claim(call clientCall, stream record.OriginStream, seen *namedObjects) (record.Request, fsapi.ObjectID, error) {
	newOperation := newCorrelation
	if call.row {
		newOperation = c.repl.roles.ids.next
	}
	operation, err := newOperation()
	if err != nil {
		return record.Request{}, fsapi.ObjectID{}, err
	}
	object := call.command.Object
	if creates(call.command.Operation) {
		allocation := operation
		if !call.names {
			if allocation, err = newCorrelation(); err != nil {
				return record.Request{}, object, err
			}
		}
		object = fsapi.ObjectID{Home: stream.Volume, Allocation: allocation}
	}
	var replaced *fsapi.ObjectID
	if seen != nil {
		object, replaced = seen.object, seen.replaced
	}
	intent, err := intentOf(call.command, object, replaced)
	if err != nil {
		return record.Request{}, object, err
	}
	// Ordinary dispatch uses the operation as its own session. For an
	// explicit number, sendID replaces this ID before the first Submit.
	id := record.RequestID{Number: 1, Session: fsapi.SessionID{Principal: fsapi.Principal{Realm: stream.Cluster, Subject: "client-path"}, Anchor: stream.Volume, Nonce: operation}}
	return record.Request{Operation: operation, Origin: stream, Credentials: wireCredentials(call.request.Credentials()),
		Document: record.RequestDocument{Class: 2, Internal: &record.InternalRequest{Version: 1, ID: id, NamespaceVolume: stream.Volume, View: c.view, Intent: intent}}}, object, nil
}

// read serves one read from A's committed view.
func (c *Client) read(call clientCall) fsapi.Result { return c.readUntil(c.ctx, call) }

func (c *Client) readUntil(ctx context.Context, call clientCall) fsapi.Result {
	// All pages of one directory call share one deadline.
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	a, _, err := c.repl.clientAuthority()
	if err != nil {
		return failed(err)
	}
	header, o, err := c.session(a)
	if err != nil {
		return failed(err)
	}
	newID := func() record.UUID {
		id, _ := newCorrelation() // a zero ID has no wire form, so the read fails
		return id
	}
	adapter, err := allorigin.New(allorigin.Config{Enabled: true, Authority: a, Launch: header.Sender, Session: header.Session,
		Volume: a.Volumes[0].Volume, Generation: a.Volumes[0].Generation, View: c.view, Origin: o, Reads: remoteReads{c}, NewID: newID})
	if err != nil {
		return failed(err)
	}
	call.command.Size = min(call.command.Size, int64(c.limit)) // A reads no more at once: a short read
	r, err := adapter.Dispatch(ctx, call.request.Credentials(), call.command)
	if err != nil {
		return failed(err)
	}
	return r
}
