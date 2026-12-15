package origin

import (
	"context"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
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
	sent      bool
	cancelled bool
	state     State
	finished  bool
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
}

func (op *operation) status() Status {
	st := Status{State: op.state, NoEffect: op.selected != nil && op.choiceKind == choiceDecline}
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

// encode builds this origin's next creator frame.
func (o *Origin) encode(op *operation, payload any) ([]byte, error) {
	return o.encodeID(op.id, payload)
}

func (o *Origin) encodeID(id record.UUID, payload any) ([]byte, error) {
	return record.EncodeNormal(record.NormalRecord{Stream: o.cfg.Stream, Sequence: o.position(), Operation: id, Creator: o.cfg.Launch, Observed: o.cfg.Now(), Payload: payload})
}

// sync appends one frame encoded at position(). On the shared stream a frame
// whose position the sequencer took meanwhile is refused unwritten; the
// caller still treats every error as uncertain.
func (o *Origin) sync(ctx context.Context, frame []byte) (record.NormalRef, error) {
	want := o.position()
	ref, err := o.cfg.Source.Append(ctx, frame)
	if err == nil && ref.Sequence != want {
		err = fmt.Errorf("source returned sequence %d, want %d", ref.Sequence, want)
	}
	if err != nil {
		return record.NormalRef{}, err
	}
	o.next = want + 1
	return ref, nil
}

// append syncs one frame. Any failure, including cancellation, is uncertain:
// the op and the origin are gated, and nothing is retried or reversed.
func (o *Origin) append(ctx context.Context, op *operation, frame []byte) (record.NormalRef, error) {
	ref, err := o.sync(ctx, frame)
	if err != nil {
		op.state = Uncertain
		op.finish()
		o.gate(fmt.Errorf("%w: %w: %v", ErrBlocked, ErrUncertain, err))
		return record.NormalRef{}, fmt.Errorf("%w: %v", ErrUncertain, err)
	}
	return ref, nil
}

// durable sends O's authenticated durable-coverage assertion to M.
func (o *Origin) durable(ctx context.Context, last record.NormalRef) error {
	return o.cfg.Peer.Control(ctx, o.m, o.control(o.m, record.Durable{Stream: o.cfg.Stream, Through: last.Sequence, Last: last}))
}

// write syncs one frame and only then sends it and DURABLE to M.
func (o *Origin) write(ctx context.Context, op *operation, payload any) (record.NormalRef, error) {
	frame, err := o.encode(op, payload)
	if err != nil {
		return record.NormalRef{}, fmt.Errorf("%w: %v", ErrRefused, err)
	}
	ref, err := o.append(ctx, op, frame)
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
// A cancelled op is DECLINEd at once.
func (o *Origin) stage(ctx context.Context, op *operation) error {
	frame, err := o.encode(op, record.OriginFragment{GrantBytes: op.grantFrame})
	if err != nil {
		return fmt.Errorf("%w: %v", ErrRefused, err)
	}
	sendErr := make(chan error, 1)
	go func() { sendErr <- o.cfg.Peer.Data(ctx, o.m, frame) }()
	ref, err := o.append(ctx, op, frame)
	serr := <-sendErr
	if err != nil {
		return err
	}
	op.fragment, op.state = ref, Staged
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
	frame, err := o.encode(op, c)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrRefused, err)
	}
	ref, err := o.append(ctx, op, frame)
	if err != nil {
		return err
	}
	op.choice, op.choiceKind, op.state = &ref, choice, Committed
	if choice == choiceDecline {
		op.state = Declined
	}
	if err := o.cfg.Peer.Data(ctx, o.m, frame); err != nil {
		return err
	}
	return o.durable(ctx, ref)
}

// maybeReply completes the op once PUBLISHED, the durable result and the
// RESULT_ACCEPT evidence all match and the origin is still eligible.
func (o *Origin) maybeReply(op *operation) {
	if o.blocked != nil || op.state != Resulted || op.resultAccept == nil || op.published == nil {
		return
	}
	p := op.published
	if p.Grant != op.grantRef || p.Selected != *op.selected || p.Result != *op.resultRef {
		op.published = nil // a PUBLISHED that never matches changes nothing
		return
	}
	op.state = Replied
	op.finish()
}
