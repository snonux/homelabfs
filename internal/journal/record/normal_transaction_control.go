package record

import (
	"bytes"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// The request wire of namespace transactions between the node that took a
// request (O) and the sequencer A (r15; docs/spec/Normal-format, "Transaction
// request bodies"). The kinds are carried only on a session whose HELLO
// negotiated them (HFSNCAP feature bit 2). A decoded body proves nothing: O
// vouches for principal and credentials, as in Request.

// MaxTransactionControl bounds a transaction body after its header. The
// largest valid one, an Execute of two longest paths with 1024 groups, has
// 40,169 bytes.
const MaxTransactionControl = 48 << 10

// TransactionExecute is kind 40, O to A. Ask is fresh for each message and
// names its answer; the request's identity is Original.ID.
type TransactionExecute struct {
	Ask         UUID
	Original    OriginalRequest
	Credentials Credentials
}

// TransactionCancel is kind 41, O to A: abort ID unless its commit won.
type TransactionCancel struct {
	Ask         UUID
	ID          RequestID
	Credentials Credentials
}

// TransactionStatus is kind 42, O to A: what became of ID. It never executes.
type TransactionStatus struct {
	Ask         UUID
	ID          RequestID
	Credentials Credentials
}

// TransactionSession operations.
const (
	TransactionRegister uint8 = 1
	TransactionRetire   uint8 = 2
)

// TransactionSession is kind 43, O to A: register a session, or advance its
// floor through Through and, with Close, end it for good.
type TransactionSession struct {
	Ask         UUID
	Op          uint8 `wire:"enum=1:2"`
	Session     fsapi.SessionID
	Through     uint64
	Close       bool
	Credentials Credentials
}

// TransactionDecision is a protected decision. Its request is the outcome's ID.
type TransactionDecision struct {
	Coordinator, Generation, Configuration UUID
	Epoch, Term                            uint64
	Record                                 Position
	Digest                                 Hash
}

// TransactionReceipt is the result of a committed transaction.
type TransactionReceipt struct {
	Object               ObjectID
	Replaced             *ObjectID
	Decision             TransactionDecision
	Positions            Vector
	Closure              UUID
	Manifest, Generation uint64
}

// TransactionAnswer is kind 44, A to O: fsapi.TransactionOutcome, which also
// rules its fields. It answers Execute, Cancel and Status.
type TransactionAnswer struct {
	Ask         UUID
	ID          RequestID
	Claimed     bool
	Digest      Hash
	State       uint8 `wire:"enum=1:6"`
	Code        uint8 `wire:"max=17"`
	Stage       uint8 `wire:"max=5"`
	Uncertainty uint8 `wire:"max=3"`
	Receipt     *TransactionReceipt
	Abort       *TransactionDecision
}

// TransactionSessionAnswer is kind 45, A to O: fsapi.SessionOutcome.
type TransactionSessionAnswer struct {
	Ask            UUID
	Session        fsapi.SessionID
	State          uint8 `wire:"enum=1:5"`
	RetiredThrough uint64
	Code           uint8 `wire:"max=17"`
	Uncertainty    uint8 `wire:"max=3"`
}

// TransactionNoService: this lifetime of A has no transaction service.
const TransactionNoService uint8 = 1

// TransactionRefusal is kind 46, A to O: the ask of kind Kind was not looked
// at. It says nothing about the transaction or session the ask names, which
// an earlier lifetime of A may have served, so it is no Rejected outcome.
type TransactionRefusal struct {
	Ask    UUID
	Kind   uint16 `wire:"enum=40:43"`
	Reason uint8  `wire:"enum=1:1"`
}

// TransactionControl reports whether payload is one of kinds 40 to 46.
func TransactionControl(payload any) bool { return transactionControlKind(controlKind(payload)) }

func transactionControlKind(kind uint16) bool {
	return kind >= ControlTransactionExecuteKind && kind <= ControlTransactionRefusalKind
}

// TransactionAsk returns the ask and the kind of a payload O sends to A.
func TransactionAsk(payload any) (ask UUID, kind uint16, ok bool) {
	switch p := payload.(type) {
	case TransactionExecute:
		return p.Ask, ControlTransactionExecuteKind, true
	case TransactionCancel:
		return p.Ask, ControlTransactionCancelKind, true
	case TransactionStatus:
		return p.Ask, ControlTransactionStatusKind, true
	case TransactionSession:
		return p.Ask, ControlTransactionSessionKind, true
	}
	return UUID{}, 0, false
}

func transactionPayload(kind uint16) any {
	switch kind {
	case ControlTransactionExecuteKind:
		return TransactionExecute{}
	case ControlTransactionCancelKind:
		return TransactionCancel{}
	case ControlTransactionStatusKind:
		return TransactionStatus{}
	case ControlTransactionSessionKind:
		return TransactionSession{}
	case ControlTransactionAnswerKind:
		return TransactionAnswer{}
	case ControlTransactionSessionAnswerKind:
		return TransactionSessionAnswer{}
	case ControlTransactionRefusalKind:
		return TransactionRefusal{}
	}
	return nil
}

func validateTransactionControl(value any) (valid, ok bool) {
	switch v := value.(type) {
	case TransactionSession:
		if v.Op == TransactionRegister {
			return v.Through == 0 && !v.Close, true
		}
		return v.Through != 0 || v.Close, true
	case TransactionAnswer:
		return v.Outcome().Validate() == nil, true
	case TransactionSessionAnswer:
		return v.Outcome().Validate() == nil, true
	}
	return false, false
}

// NewTransactionAnswer puts o on the wire as the answer to ask.
func NewTransactionAnswer(ask UUID, o fsapi.TransactionOutcome) TransactionAnswer {
	a := TransactionAnswer{Ask: ask, ID: o.ID, Claimed: o.Claimed, Digest: Hash(o.RequestDigest), State: uint8(o.State), Code: uint8(o.Code), Stage: uint8(o.Stage), Uncertainty: uint8(o.Uncertainty)}
	if r := o.Result; r != nil {
		positions := slices.Clone(r.Positions)
		slices.SortFunc(positions, func(x, y Position) int { return bytes.Compare(x.Volume[:], y.Volume[:]) })
		a.Receipt = &TransactionReceipt{Object: r.Object, Replaced: r.Replaced, Decision: wireDecision(r.Decision), Positions: positions,
			Closure: r.Visibility.Closure, Manifest: r.Visibility.Manifest, Generation: r.Visibility.Generation}
	}
	if o.AbortDecision != nil {
		d := wireDecision(*o.AbortDecision)
		a.Abort = &d
	}
	return a
}

// Outcome is the answer as the transaction API states it.
func (a TransactionAnswer) Outcome() fsapi.TransactionOutcome {
	o := fsapi.TransactionOutcome{ID: a.ID, Claimed: a.Claimed, RequestDigest: fsapi.Digest(a.Digest), State: fsapi.OutcomeState(a.State), Code: fsapi.TransactionCode(a.Code), Stage: fsapi.TransactionStage(a.Stage), Uncertainty: fsapi.Uncertainty(a.Uncertainty)}
	if r := a.Receipt; r != nil {
		o.Result = &fsapi.CommittedResult{Object: r.Object, Replaced: r.Replaced, Decision: r.Decision.of(a.ID), Positions: r.Positions,
			Visibility: fsapi.Visibility{Closure: r.Closure, Manifest: r.Manifest, Generation: r.Generation}}
	}
	if a.Abort != nil {
		d := a.Abort.of(a.ID)
		o.AbortDecision = &d
	}
	return o
}

func wireDecision(d fsapi.DecisionRef) TransactionDecision {
	return TransactionDecision{Coordinator: d.ID.Coordinator, Generation: d.ID.Generation, Configuration: d.ID.Configuration, Epoch: d.ID.Epoch, Term: d.ID.Term, Record: d.Record, Digest: Hash(d.Digest)}
}

func (d TransactionDecision) of(id RequestID) fsapi.DecisionRef {
	return fsapi.DecisionRef{ID: fsapi.DecisionID{Coordinator: d.Coordinator, Generation: d.Generation, Configuration: d.Configuration, Epoch: d.Epoch, Term: d.Term, Request: id}, Record: d.Record, Digest: fsapi.Digest(d.Digest)}
}

// NewTransactionSessionAnswer puts o on the wire as the answer to ask.
func NewTransactionSessionAnswer(ask UUID, o fsapi.SessionOutcome) TransactionSessionAnswer {
	return TransactionSessionAnswer{Ask: ask, Session: o.Session, State: uint8(o.State), RetiredThrough: o.RetiredThrough, Code: uint8(o.Code), Uncertainty: uint8(o.Uncertainty)}
}

// Outcome is the answer as the transaction API states it.
func (a TransactionSessionAnswer) Outcome() fsapi.SessionOutcome {
	return fsapi.SessionOutcome{Session: a.Session, State: fsapi.SessionState(a.State), RetiredThrough: a.RetiredThrough, Code: fsapi.TransactionCode(a.Code), Uncertainty: fsapi.Uncertainty(a.Uncertainty)}
}

// CheckTransactionAnswer checks an answer or refusal against the exact ask:
// the same Ask on the same session in the other direction, the kind that
// answers it, and the same transaction or session.
func CheckTransactionAnswer(ask, answer NormalControl) error {
	id, kind, ok := TransactionAsk(ask.Payload)
	back := answer.Header
	back.Sender, back.Receiver = back.Receiver, back.Sender
	valid := false
	switch a := answer.Payload.(type) {
	case TransactionRefusal:
		valid = a.Ask == id && a.Kind == kind
	case TransactionSessionAnswer:
		s, is := ask.Payload.(TransactionSession)
		valid = is && a.Ask == id && a.Session == s.Session
	case TransactionAnswer:
		var asked RequestID
		switch p := ask.Payload.(type) {
		case TransactionExecute:
			asked = p.Original.ID
		case TransactionCancel:
			asked = p.ID
		case TransactionStatus:
			asked = p.ID
		}
		valid = a.Ask == id && a.ID == asked
	}
	if !ok || !valid || back != ask.Header {
		return failure("transaction answer differs from its ask")
	}
	return nil
}
