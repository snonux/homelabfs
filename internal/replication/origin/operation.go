package origin

import (
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

const (
	choiceCommit  uint8 = 1
	choiceDecline uint8 = 2
)

// operation is one admitted claim. Every ref names a frame this origin
// verified or durably wrote; nil means not yet held, never a negative fact.
type operation struct {
	id        record.UUID
	request   []byte // canonical REQUEST body: the immutable claim
	cancelled bool
	refused   bool                 // A denied it before any grant (Refused)
	denial    *record.RequestReply // what it said then, nil if op was withdrawn already
	withdrawn bool                 // A answered its CANCEL: never granted
	room      bool                 // it counts in Origin.expected
	state     State
	finished  bool
	halted    bool // the stop of the right ended its Wait
	done      chan struct{}

	grantFrame []byte
	grantRef   record.NormalRef
	grant      record.NormalGrant
	fragment   record.NormalRef

	choice       *record.NormalRef
	choiceKind   uint8
	commitAccept *record.NormalRef
	selected     *record.SelectedRef
	resultRef    *record.NormalRef
	result       record.GrantResult
	resultAccept *record.NormalRef
	published    *record.Published

	// own are this origin's durable frames of the operation, in stream order,
	// for as long as they may have to be sent again (resend).
	own [][]byte
}

func (op *operation) status() Status {
	st := Status{State: op.state, NoEffect: op.selected != nil && op.choiceKind == choiceDecline, Withdrawn: op.withdrawn && op.grantFrame == nil}
	if op.denial != nil {
		d := *op.denial
		st.Denied = &d
	}
	if op.grantFrame != nil {
		g := op.grantRef
		st.Grant = &g
	}
	if op.state == Replied {
		r := op.result
		st.Result = &r
	}
	return st
}

func (op *operation) finish() {
	if !op.finished {
		op.finished = true
		close(op.done)
	}
}

// position is the next free position of this origin's stream. On the shared
// stream (O = A) the sequencer may have placed frames since this origin's
// last one, so it is read from the allocator.
func (o *Origin) position() uint64 {
	if o.cfg.Shared != nil {
		return o.cfg.Shared.Next()
	}
	return o.next
}

// encodeAt builds this origin's creator frame at position.
func (o *Origin) encodeAt(position uint64, id record.UUID, payload any) ([]byte, error) {
	return record.EncodeNormal(record.NormalRecord{Stream: o.cfg.Stream, Sequence: position, Operation: id, Creator: o.cfg.Launch, Observed: o.cfg.Now(), Payload: payload})
}

// place encodes one creator frame at the stream's next free position and
// syncs it. On the shared stream (O = A) the allocator assigns the position
// and calls the encoder under its own lock, so a sequencer frame placed just
// before cannot make the origin's frame stale. A non-nil encoded sees each
// frame once it is encoded, before its sync, so a send can overlap the sync.
// An encoding failure and a frame without room (encErr, wrapping
// segment.ErrNoRoom) write nothing; any other error is uncertain. Room is
// asked for before encoded runs: M must never hold a frame this stream has not.
func (o *Origin) place(ctx context.Context, id record.UUID, payload any, encoded func([]byte)) (frame []byte, ref record.NormalRef, encErr, err error) {
	if err := o.mayWrite(payload); err != nil {
		return nil, record.NormalRef{}, err, nil
	}
	encode := func(position uint64) ([]byte, error) {
		frame, encErr = o.encodeAt(position, id, payload)
		if encErr == nil {
			encErr = o.room(frame)
		}
		if encErr == nil && encoded != nil {
			encoded(frame)
		}
		return frame, encErr
	}
	if o.cfg.Shared != nil {
		ref, err = o.cfg.Shared.Place(ctx, encode)
	} else if _, encErr = encode(o.next); encErr == nil {
		ref, err = o.cfg.Source.Append(ctx, frame)
		if err == nil && ref.Sequence != o.next {
			err = fmt.Errorf("source returned sequence %d, want %d", ref.Sequence, o.next)
		}
	}
	switch {
	case encErr != nil:
		return nil, record.NormalRef{}, encErr, nil
	case errors.Is(err, segment.ErrNoRoom) && encoded == nil:
		return nil, record.NormalRef{}, err, nil
	case err != nil:
		return nil, record.NormalRef{}, nil, err
	}
	o.next = ref.Sequence + 1
	return frame, ref, nil, nil
}

// room returns segment.ErrNoRoom when the stream says that it would refuse
// frame unwritten.
func (o *Origin) room(frame []byte) error {
	if a := o.admitter(); a != nil {
		if err := a.Admits(frame); errors.Is(err, segment.ErrNoRoom) {
			return err
		}
	}
	return nil // Append decides about everything else
}

type admitter interface{ Admits(frame []byte) error }

// admitter is this origin's stream when it can answer room, else nil.
func (o *Origin) admitter() admitter {
	var stream any = o.cfg.Source
	if o.cfg.Shared != nil {
		stream = o.cfg.Shared
	}
	a, _ := stream.(admitter)
	return a
}

// unwritten is the error for a frame that place did not write.
func unwritten(err error) error {
	if errors.Is(err, segment.ErrNoRoom) {
		return fmt.Errorf("%w: %w", ErrFull, err)
	}
	return fmt.Errorf("%w: %v", ErrRefused, err)
}

// append encodes and syncs one frame of op. A refused encoding writes
// nothing and is ErrRefused, a full stream ErrFull; the op keeps its state.
// Any sync failure, including cancellation and a
// frame the shared stream refuses, is uncertain: the op and the origin are
// gated, and nothing is retried or reversed.
func (o *Origin) append(ctx context.Context, op *operation, payload any, encoded func([]byte)) ([]byte, record.NormalRef, error) {
	frame, ref, encErr, err := o.place(ctx, op.id, payload, encoded)
	if encErr != nil {
		return nil, record.NormalRef{}, unwritten(encErr)
	}
	if err != nil {
		op.state = Uncertain
		op.finish()
		o.gate(fmt.Errorf("%w: %w: %v", ErrBlocked, ErrUncertain, err))
		return nil, record.NormalRef{}, fmt.Errorf("%w: %v", ErrUncertain, err)
	}
	if o.cfg.Resume || o.cfg.Evidence {
		op.own = append(op.own, frame)
	}
	return frame, ref, nil
}

// durable sends O's authenticated durable-coverage assertion to M.
func (o *Origin) durable(ctx context.Context, last record.NormalRef) error {
	return o.cfg.Peer.Control(ctx, o.m, o.control(o.m, record.Durable{Stream: o.cfg.Stream, Through: last.Sequence, Last: last}))
}

// write syncs one frame and only then sends it and DURABLE to M.
func (o *Origin) write(ctx context.Context, op *operation, payload any) (record.NormalRef, error) {
	frame, ref, err := o.append(ctx, op, payload, nil)
	if err != nil {
		return record.NormalRef{}, err
	}
	if err := o.cfg.Peer.Data(ctx, o.m, frame); err != nil {
		return ref, err
	}
	return ref, o.durable(ctx, ref)
}

// stage durably records the complete grant fragment. The sync overlaps the
// transfer of the same bytes to M; DURABLE follows only a successful sync.
// A cancelled op is DECLINEd at once. The send starts inside the encoder, so
// a frame that Place then refuses (or fails to sync) has already been sent
// to M; the origin gates as uncertain. It goes to the memory role of A alone,
// never into a copy: a copy with a frame that its origin has not synced would
// deny a cut end that is honest (Takeover part 13).
func (o *Origin) stage(ctx context.Context, op *operation) error {
	var sendErr chan error
	send := func(frame []byte) {
		sendErr = make(chan error, 1)
		go func() { sendErr <- o.cfg.Peer.Data(ctx, o.m, frame) }()
	}
	_, ref, err := o.append(ctx, op, record.OriginFragment{GrantBytes: op.grantFrame}, send)
	var serr error
	if sendErr != nil {
		serr = <-sendErr
	}
	if err != nil {
		return err
	}
	op.fragment, op.state = ref, Staged
	o.expected-- // the source counted it off with the fragment
	op.room = false
	if serr == nil {
		serr = o.durable(ctx, ref)
	}
	if op.cancelled {
		if err := o.choose(ctx, op, choiceDecline, nil); err != nil {
			return err
		}
	}
	return serr
}

// choose syncs the irrevocable COMMIT or DECLINE for a staged op. COMMIT
// names the matching PREPARED_ACCEPT; DECLINE names none.
func (o *Origin) choose(ctx context.Context, op *operation, choice uint8, prepared *record.NormalRef) error {
	c := record.OriginChoice{Grant: op.grantRef, Slot: op.grant.Slot, Choice: choice, Prepared: prepared, Fragment: []record.NormalRef{op.fragment}}
	frame, ref, err := o.append(ctx, op, c, nil)
	if err != nil {
		return err
	}
	op.choice, op.choiceKind, op.state = &ref, choice, Committed
	if choice == choiceDecline {
		op.state = Declined
	}
	if o.uncovered(op) {
		o.waits(op, frame) // SecondDisk sends it
		return nil
	}
	if err := o.cfg.Peer.Data(ctx, o.m, frame); err != nil {
		return err
	}
	return o.durable(ctx, ref)
}

// maybeReply completes the op once PUBLISHED, the durable result and the
// RESULT_ACCEPT evidence all match and the origin is still eligible.
func (o *Origin) maybeReply(op *operation) {
	if !o.entered || o.blocked != nil || op.state != Resulted || op.resultAccept == nil || op.published == nil {
		return
	}
	p := op.published
	if p.Grant != op.grantRef || p.Selected != *op.selected || p.Result != *op.resultRef {
		op.published = nil // a PUBLISHED that never matches changes nothing
		return
	}
	op.state, op.own = Replied, nil
	op.finish()
}
