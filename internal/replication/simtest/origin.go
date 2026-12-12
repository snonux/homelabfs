package simtest

import (
	"context"
	"errors"
	"fmt"
	"io"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/transport"
)

// OriginNode is a remote origin machine: origin.Origin on an OriginSource on
// the machine's own crashable disk.
type OriginNode struct {
	w      *World
	n      Node
	Source *gatedSource
	Origin *origin.Origin
	// claims are this origin's submissions not yet bound to a grant (G-09).
	claims map[record.UUID]*claim
}

// gatedSource lets a test make the next appends uncertain, as an fsync
// error would; the frame may or may not be durable.
type gatedSource struct {
	*segment.OriginSource
	Fail bool
}

func (s *gatedSource) Append(ctx context.Context, frame []byte) (record.NormalRef, error) {
	if s.Fail {
		return record.NormalRef{}, errors.New("simtest: injected sync failure")
	}
	return s.OriginSource.Append(ctx, frame)
}

func newOriginNode(w *World, n Node) *OriginNode {
	o := &OriginNode{w: w, n: n, claims: map[record.UUID]*claim{}}
	o.open()
	return o
}

// open (re)opens the durable source on the current lifetime and starts a
// fresh origin lifetime after its last durable frame.
func (o *OriginNode) open() {
	w := o.w
	stream := w.Stream(o.n)
	src := w.openSource(o.n, stream)
	next := uint64(1)
	cursor, err := src.Cursor(w.Ctx, nil)
	if err != nil {
		w.fatal("cursor %s: %v", o.n, err)
	}
	for {
		if _, _, err := cursor.Next(w.Ctx); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			w.fatal("cursor %s: %v", o.n, err)
		}
		next++
	}
	o.Source = &gatedSource{OriginSource: src}
	o.Origin, err = origin.New(origin.Config{Authority: w.Authority, Stream: stream, Launch: w.Launch(o.n), Session: w.Session(o.n, NodeA), Next: next,
		Source: o.Source, Peer: originPeer{o}, Now: func() record.Time { return record.Time{Seconds: 1_700_000_000} }})
	if err != nil {
		w.fatal("origin %s: %v", o.n, err)
	}
}

// Frames lists the payload types of the durable source, in order.
func (o *OriginNode) Frames() []any {
	cursor, err := o.Source.Cursor(o.w.Ctx, nil)
	if err != nil {
		o.w.fatal("cursor: %v", err)
	}
	var out []any
	for {
		raw, _, err := cursor.Next(o.w.Ctx)
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			o.w.fatal("cursor: %v", err)
		}
		r, err := record.DecodeNormal(raw)
		if err != nil {
			o.w.fatal("decode: %v", err)
		}
		out = append(out, r.Payload)
	}
}

// grant is A's grant DATA at O. The first grant for a claim binds O's
// immutable request to the granted intent after the client-visible check
// (G-09 glue); O then runs its own unchanged grant checks.
func (o *OriginNode) grant(frame []byte) error {
	r, err := record.DecodeNormal(frame)
	if err != nil {
		return err
	}
	g, ok := r.Payload.(record.NormalGrant)
	if !ok {
		return errors.New("grant DATA without a grant")
	}
	if _, known := o.Origin.Status(g.Operation); !known {
		c := o.claims[g.Operation]
		if c == nil {
			return o.Origin.HandleGrant(o.w.Ctx, frame) // refused: unknown operation
		}
		if err := c.matches(g); err != nil {
			return err
		}
		c.bound = c.request(g)
		if _, err := o.Origin.Submit(o.w.Ctx, c.bound); err != nil {
			return err
		}
		o.w.History.bound(c.id, o.Origin)
	}
	return o.Origin.HandleGrant(o.w.Ctx, frame)
}

// originPeer is the origin's Peer onto the bus; M is always A here.
type originPeer struct{ o *OriginNode }

func (p originPeer) Data(_ context.Context, to record.Launch, frame []byte) error {
	w := p.o.w
	if to != w.Launch(NodeA) {
		return fmt.Errorf("simtest: origin DATA to %v, not M=A", to)
	}
	ref, err := record.NormalReference(frame)
	if err != nil {
		return err
	}
	if ref.Kind == record.NormalBarrierKind {
		p.barrierFrame(frame)
		return nil
	}
	label := map[uint16]string{record.NormalFragmentKind: "fragment", record.NormalChoiceKind: "choice", record.NormalResultKind: "result"}[ref.Kind]
	from, f := p.o.n, append([]byte(nil), frame...)
	w.Bus.send(from, NodeA, label, transport.Data, transport.Live, f, func() error { return w.A.data(from, f) })
	return nil
}

func (p originPeer) Control(_ context.Context, _ record.Launch, c record.NormalControl) error {
	w, from := p.o.w, p.o.n
	switch body := c.Payload.(type) {
	case record.Request:
		return nil // G-09: the REQUEST was already carried to A by Submit
	case record.Durable:
		raw, err := record.EncodeControl(c)
		if err != nil {
			return err
		}
		w.Bus.send(from, NodeA, "durable", transport.NormalControl, transport.Control, raw, func() error { return w.A.durable(from, body) })
	case record.Cancel:
		raw, err := record.EncodeControl(c)
		if err != nil {
			return err
		}
		stream := w.Stream(from)
		w.Bus.send(from, NodeA, "cancel", transport.NormalControl, transport.Live, raw, func() error {
			w.A.Cancels = append(w.A.Cancels, w.A.Machine.Cancel(stream, body.Operation))
			return nil
		})
	default:
		return fmt.Errorf("simtest: unexpected origin control %T", c.Payload)
	}
	return nil
}

// Retry repeats a client call through the same origin with the identical
// claim, as after a lost reply. The origin answers from its own state; it
// never submits or appends again.
func (w *World) Retry(attempt string, of *Call) (*Call, error) {
	o := w.O[of.Node]
	c := o.claims[of.ID]
	call := w.History.invoke(attempt, of.ID, of.Node, of.Intent)
	if c == nil || c.bound.Document.Internal == nil {
		return call, errors.New("simtest: claim not bound to a grant yet")
	}
	st, err := o.Origin.Submit(w.Ctx, c.bound)
	if err == nil && st.State == origin.Replied {
		w.History.retried(call, st)
	}
	return call, err
}

// Conflicting submits a changed claim under an existing identity.
func (w *World) Conflicting(attempt string, of *Call, in Intent) (*Call, error) {
	o := w.O[of.Node]
	c := o.claims[of.ID]
	call := w.History.invoke(attempt, of.ID, of.Node, in)
	changed := c.bound
	internal := *changed.Document.Internal
	if wr, ok := internal.Intent.Arguments.(record.Write); ok && len(in.Data) > 0 {
		wr.Data = in.Data
		internal.Intent.Arguments = wr
	} else {
		internal.ID.Number++
	}
	changed.Document = record.RequestDocument{Class: 2, Internal: &internal}
	_, err := o.Origin.Submit(w.Ctx, changed)
	if errors.Is(err, origin.ErrIDConflict) {
		w.History.Conflict(call, of)
	}
	return call, err
}

// Status is the origin-side state of a call.
func (w *World) Status(c *Call) origin.Status {
	st, _ := w.O[c.Node].Origin.Status(c.ID)
	return st
}
