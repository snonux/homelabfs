package record

import (
	"bytes"
	"fmt"
	"reflect"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The control bodies by which the controller of a takeover asks a node for a step and gets
// its answer or a refusal (docs/spec/Takeover/12-participant-messages.md; ad5, T6). Only a
// takeover session (HFSNCAP features 18) carries them. A decoded body proves nothing.

// The limits of the three bodies. With every envelope a message stays below 1 MiB, the most
// that a daemon's connection takes.
const (
	MaxStepControl = MaxOrderControl // a body after its header
	MaxStepAnswer  = 1<<20 - 8<<10   // StepAnswer.Answer, and so a whole stored answer
	MaxStepCloses  = MaxStepAnswer   // StepAsk.Closes, encoded with its count
	MaxStepDetail  = 1024            // StepRefusal.Detail

	stepAskFixed = 16 + 16 + 2 + 32 + 1 // the bytes of a StepAsk before Closes
)

// Steps that a node is asked for (internal/recovery/participant).
const (
	stepGate     uint16 = 19 // D3
	stepPreserve uint16 = 20 // D4
	stepPromise  uint16 = 33 // C1
	stepRights   uint16 = 34 // C2
)

// StepAsk is kind 49, controller to node. Ask is fresh for each message and only pairs it
// with its reply. To is the launch that is asked, which may be over: its node is the
// header's receiver.
type StepAsk struct {
	Ask     UUID
	Attempt UUID
	Step    uint16
	To      Launch
	Trigger uint8
	Closes  []StepClose `wire:"min=1,max=32"`
}

// StepClose is one predecessor of a StepAsk. Promise is empty at D3 and D4, and the
// canonical bytes of the promise at C1 and C2.
type StepClose struct {
	Predecessor Hash
	Promise     []byte `wire:"max=1040384"`
}

// StepAnswer is kind 50, node to controller: exactly the stored record HFSNTPA.
type StepAnswer struct {
	Ask    UUID
	Answer []byte `wire:"min=28,max=1040384"`
}

// StepRefusal is kind 51, node to controller. It is no answer and no evidence, and does not
// say that nothing was stopped.
type StepRefusal struct {
	Ask         UUID
	Attempt     UUID
	Step        uint16
	Verdict     uint8  `wire:"min=1"`
	Reason      uint16 // of the verdict; 0 at BUSY and OTHER_LAUNCH
	Predecessor Hash   // zero: about none
	Epoch, Term uint64 // the floor
	Kept        uint64 // the highest registry revision of a kept promise
	Own         uint64 // the node's registry revision
	Waiting     uint64 // milliseconds
	Detail      string `wire:"max=1024"` // for a person
}

// Verdicts of a StepRefusal. A larger one is of a later version; see Read.
const (
	StepBusy uint8 = iota + 1
	StepNotYet
	StepNever
	StepPerson
	StepOtherLaunch
)

// Reasons of StepNotYet.
const (
	StepWaitsCoordination uint16 = iota + 1
	StepWaitsFloor
	StepWaitsWork
	StepWaitsRoom
	StepNotShown // the asker has no name for it: its right could not be looked up yet
)

// Reasons of StepNever. The first seven are those of participant.Reason.
const (
	StepNeverRevision uint16 = iota + 1
	StepNeverExhausted
	StepNeverRetired
	StepNeverInvalid
	StepNeverSize
	StepNeverConflict
	StepNeverSharedVolume
	StepNeverController
	StepNeverDiffers
	StepNeverReserved
)

// Reasons of StepPerson.
const (
	StepPersonDamage uint16 = iota + 1
	StepPersonNewer
	StepPersonStoreFull
	StepPersonStoreFailed
	StepPersonPromiseGone
	StepPersonOtherRequest
	StepPersonPredecessor
	StepPersonDenied
	StepPersonUnreadable
	StepPersonRevisionAhead
	StepPersonAttemptUnknown
	StepPersonOther
	StepPersonEmergency
	StepPersonRefused   // all that an asker without the right is told
	StepPersonUncertain // a write of a frame ended without a result: only the end of this launch helps
)

// Read is the verdict and its reason as this version reads them. known is false if either is of
// a later version. What it does not know is a refusal that needs a person, never an answer and
// never a wait: StepPerson with reason 0, as reasons are counted per verdict and the number means
// nothing here. Only StepNever stays what it is, with the number of its reason, which names
// nothing. Whoever decides by a refusal asks this and not the fields, which are for showing.
func (r StepRefusal) Read() (verdict uint8, reason uint16, known bool) {
	named, known := stepFields(r.Verdict, r.Reason)
	switch {
	case known && (named&stepReason != 0) == (r.Reason != 0):
		return r.Verdict, r.Reason, true
	case r.Verdict == StepNever:
		return StepNever, r.Reason, false
	}
	return StepPerson, 0, false
}

var stepVerdicts = [...]string{StepBusy: "BUSY", StepNotYet: "NOT_YET", StepNever: "NEVER", StepPerson: "PERSON", StepOtherLaunch: "OTHER_LAUNCH"}

var stepReasons = map[uint8][]string{
	StepNotYet: {"coordination", "startup-floor", "work", "no-room", "not-shown"},
	StepNever: {"registry-revision", "counters-exhausted", "retired", "invalid-promise", "answer-too-large", "conflict-too-large",
		"two-predecessors-of-one-volume", "not-the-controller", "attempt-differs", "not-reserved"},
	StepPerson: {"damage", "newer-format", "store-full", "store-failed", "promise-gone", "other-request", "unknown-predecessor",
		"coordination-denied", "coordination-unreadable", "revision-ahead", "attempt-unknown", "other", "emergency", "refused", "write-uncertain"},
}

// Name is what a person is shown, such as NEVER(registry-revision). One of a later version has
// the verdict that Read gives it, and its numbers.
func (r StepRefusal) Name() string {
	verdict, reason, known := r.Read()
	switch {
	case !known:
		return fmt.Sprintf("%s(unknown %d.%d)", stepVerdicts[verdict], r.Verdict, r.Reason)
	case reason == 0:
		return stepVerdicts[verdict]
	}
	return stepVerdicts[verdict] + "(" + stepReasons[verdict][reason-1] + ")"
}

// StepDetail makes an error fit for StepRefusal.Detail, whatever is in it: a body that does
// not encode would be silence. Joined errors have line ends, which become "; ".
func StepDetail(err error) string {
	if err == nil {
		return ""
	}
	const cut = "..."
	var out strings.Builder
	gap := false
	for _, r := range err.Error() { // a byte that is no UTF-8 comes as U+FFFD
		if r == '\n' || r == '\r' {
			gap = out.Len() > 0
			continue
		}
		if unicode.IsControl(r) {
			r = ' '
		}
		text := string(r)
		if gap {
			text, gap = "; "+text, false
		}
		if out.Len()+len(text) > MaxStepDetail {
			whole := out.String()
			for len(whole) > MaxStepDetail-len(cut) {
				_, n := utf8.DecodeLastRuneInString(whole)
				whole = whole[:len(whole)-n]
			}
			return whole + cut
		}
		out.WriteString(text)
	}
	return out.String()
}

// StepControl reports whether payload is one of kinds 49 to 57, those of a takeover session.
func StepControl(payload any) bool { return stepControlKind(payload) != 0 }

func stepPayload(kind uint16) any {
	switch kind {
	case ControlStepAskKind:
		return StepAsk{}
	case ControlStepAnswerKind:
		return StepAnswer{}
	case ControlStepRefusalKind:
		return StepRefusal{}
	case ControlTakeoverQuestionKind:
		return TakeoverQuestion{}
	case ControlTakeoverFactsKind:
		return TakeoverFacts{}
	case ControlReportAskKind:
		return ReportAsk{}
	case ControlReportPartKind:
		return ReportPart{}
	case ControlFenceAskKind:
		return FenceAsk{}
	case ControlFenceSaidKind:
		return FenceSaid{}
	}
	return nil
}

func stepControlKind(payload any) uint16 {
	switch payload.(type) {
	case StepAsk:
		return ControlStepAskKind
	case StepAnswer:
		return ControlStepAnswerKind
	case StepRefusal:
		return ControlStepRefusalKind
	case TakeoverQuestion:
		return ControlTakeoverQuestionKind
	case TakeoverFacts:
		return ControlTakeoverFactsKind
	case ReportAsk:
		return ControlReportAskKind
	case ReportPart:
		return ControlReportPartKind
	case FenceAsk:
		return ControlFenceAskKind
	case FenceSaid:
		return ControlFenceSaidKind
	}
	return 0
}

// inStepField puts the name of the field before an error in one of the bodies.
func inStepField(t reflect.Type, field string, err error) error {
	switch t {
	case reflect.TypeFor[StepAsk](), reflect.TypeFor[StepClose](), reflect.TypeFor[StepAnswer](), reflect.TypeFor[StepRefusal](),
		reflect.TypeFor[TakeoverQuestion](), reflect.TypeFor[TakeoverFacts](), reflect.TypeFor[FactsBlock](), reflect.TypeFor[FactsSpace](), reflect.TypeFor[FactsPlace](), reflect.TypeFor[JournalWork](), reflect.TypeFor[ReportAsk](), reflect.TypeFor[ReportPart](),
		reflect.TypeFor[FenceAsk](), reflect.TypeFor[FenceSaid]():
		if e, ok := err.(*Error); ok {
			return &Error{e.Kind, t.Name() + "." + field + ": " + e.Detail}
		}
	}
	return err
}

// checkStepSize is the bound that a field of the body adds to that of the whole. All before
// Closes has a fixed size, so nothing is read for it.
func checkStepSize(kind uint16, body int) error {
	if kind == ControlStepAskKind && body-stepAskFixed > MaxStepCloses {
		return failure("StepAsk.Closes: size")
	}
	return nil
}

// validateStep checks the fields of the bodies, each refusal with the field's name.
func validateStep(value any) (err error, ok bool) {
	switch v := value.(type) {
	case StepAsk:
		return validateStepAsk(v), true
	case StepClose:
		if v.Predecessor == (Hash{}) {
			return failure("StepClose.Predecessor: zero"), true
		}
		return nil, true
	case StepAnswer:
		if !bytes.HasPrefix(v.Answer, []byte("HFSNTPA\x00")) {
			return failure("StepAnswer.Answer: not a stored answer"), true
		}
		return nil, true
	case StepRefusal:
		return validateStepRefusal(v), true
	case TakeoverFacts:
		return validateFacts(v), true
	case ReportAsk:
		return validateReportAsk(v), true
	case ReportPart:
		return validateReportPart(v), true
	case FenceAsk:
		return validateFenceAsk(v), true
	case FenceSaid:
		return validateFenceSaid(v), true
	}
	return nil, false
}

func knownStep(step uint16) bool {
	return step == stepGate || step == stepPreserve || step == stepPromise || step == stepRights
}

func validateStepAsk(v StepAsk) error {
	if !knownStep(v.Step) {
		return failure("StepAsk.Step: unknown")
	}
	if v.Trigger != 1 && v.Trigger != 3 && v.Trigger != 7 && v.Trigger != 8 { // SEQUENCER, COLD, REPLACE and THIRD
		return failure("StepAsk.Trigger: not one of these steps")
	}
	for i, c := range v.Closes {
		if i > 0 && bytes.Compare(v.Closes[i-1].Predecessor[:], c.Predecessor[:]) >= 0 {
			return failure("StepAsk.Closes: predecessors not strictly rising")
		}
		if v.Step == stepGate || v.Step == stepPreserve {
			if len(c.Promise) != 0 {
				return failure("StepClose.Promise: at a step without one")
			}
		} else if _, err := DecodeTransitionPromise(c.Promise); err != nil {
			return failure("StepClose.Promise: " + err.Error())
		}
	}
	return nil
}

// A field of a StepRefusal that only some refusals name.
const (
	stepReason uint8 = 1 << iota
	stepPredecessor
	stepFloor
	stepKept
	stepOwn
	stepWaiting
	stepDetail
)

// stepFields is what a refusal names, and false for a verdict or reason of a later version,
// whose fields this one cannot know.
func stepFields(verdict uint8, reason uint16) (named uint8, known bool) {
	switch verdict {
	case StepBusy:
		return stepWaiting | stepDetail, true
	case StepNotYet:
		if reason == StepNotShown {
			return stepReason, true
		}
		return stepReason | stepWaiting | stepDetail, reason <= StepWaitsRoom
	case StepNever:
		named = stepReason | stepPredecessor
		switch reason {
		case StepNeverRevision:
			named |= stepFloor | stepKept
		case StepNeverExhausted:
			named |= stepFloor
		}
		return named, reason <= StepNeverReserved
	case StepPerson:
		named = stepReason | stepDetail
		switch reason {
		case StepPersonRevisionAhead:
			named |= stepOwn
		case StepPersonRefused:
			named = stepReason
		}
		return named, reason <= StepPersonUncertain
	case StepOtherLaunch:
		return 0, true
	}
	return 0, false
}

func validateStepRefusal(v StepRefusal) error {
	if !knownStep(v.Step) {
		return failure("StepRefusal.Step: unknown")
	}
	if !utf8.ValidString(v.Detail) {
		return failure("StepRefusal.Detail: not UTF-8")
	}
	for _, r := range v.Detail {
		if unicode.IsControl(r) {
			return failure("StepRefusal.Detail: control character")
		}
	}
	named, known := stepFields(v.Verdict, v.Reason)
	if named&stepReason != 0 && v.Reason == 0 {
		return failure("StepRefusal.Reason: missing")
	}
	if !known {
		return nil
	}
	for _, f := range []struct {
		field uint8
		name  string
		set   bool
	}{
		{stepReason, "Reason", v.Reason != 0},
		{stepPredecessor, "Predecessor", v.Predecessor != Hash{}},
		{stepFloor, "Epoch", v.Epoch != 0},
		{stepFloor, "Term", v.Term != 0},
		{stepKept, "Kept", v.Kept != 0},
		{stepOwn, "Own", v.Own != 0},
		{stepWaiting, "Waiting", v.Waiting != 0},
		{stepDetail, "Detail", v.Detail != ""},
	} {
		if f.set && named&f.field == 0 {
			return failure("StepRefusal." + f.name + ": not of this verdict and reason")
		}
		// Zero is no registry revision, and without the number nobody can act on the reason.
		if !f.set && named&f.field&(stepKept|stepOwn) != 0 {
			return failure("StepRefusal." + f.name + ": missing")
		}
	}
	return nil
}

// stepContext binds a body to its header, whose authority is the first predecessor of the
// request and not an installed one.
func stepContext(h ControlHeader, payload any) error {
	if StepControl(payload) && h.Authority == (Hash{}) {
		return failure("ControlHeader.Authority: zero")
	}
	if ask, ok := payload.(StepAsk); ok {
		switch {
		case h.Authority != ask.Closes[0].Predecessor:
			return failure("ControlHeader.Authority: not the first predecessor of the StepAsk")
		case ask.To.Node != h.Receiver.Node:
			return failure("StepAsk.To: not of the receiver's node")
		}
	}
	if ask, ok := payload.(ReportAsk); ok && ask.To.Node != h.Receiver.Node {
		return failure("ReportAsk.To: not of the receiver's node")
	}
	return nil
}

// CheckStepReply checks a StepAnswer or StepRefusal against the exact StepAsk that it
// replies to: the same Ask on the same session in the other direction, with the same
// authority and closure; a refusal also names its attempt and step, and no predecessor
// that was not asked for, and is not OTHER_LAUNCH from the launch that was asked: the asker
// would leave a living launch to its exclusion. What a stored answer says is participant.ReadResponse's to check.
func CheckStepReply(ask, reply NormalControl) error {
	q, ok := ask.Payload.(StepAsk)
	if !ok {
		return failure("step reply: not to a StepAsk")
	}
	h, r := ask.Header, reply.Header
	switch {
	case r.Authority != h.Authority:
		return failure("step reply: ControlHeader.Authority differs")
	case r.Closure != h.Closure:
		return failure("step reply: ControlHeader.Closure differs")
	case r.Sender != h.Receiver:
		return failure("step reply: ControlHeader.Sender differs")
	case r.Receiver != h.Sender:
		return failure("step reply: ControlHeader.Receiver differs")
	case r.Session != h.Session:
		return failure("step reply: ControlHeader.Session differs")
	}
	switch a := reply.Payload.(type) {
	case StepAnswer:
		if a.Ask != q.Ask {
			return failure("step reply: StepAnswer.Ask differs")
		}
		return nil
	case StepRefusal:
		switch {
		case a.Ask != q.Ask:
			return failure("step reply: StepRefusal.Ask differs")
		case a.Attempt != q.Attempt:
			return failure("step reply: StepRefusal.Attempt differs")
		case a.Step != q.Step:
			return failure("step reply: StepRefusal.Step differs")
		case a.Verdict == StepOtherLaunch && r.Sender == q.To:
			return failure("step reply: StepRefusal.Verdict: OTHER_LAUNCH from the launch that was asked")
		case a.Predecessor == Hash{}:
			return nil
		}
		for _, c := range q.Closes {
			if c.Predecessor == a.Predecessor {
				return nil
			}
		}
		return failure("step reply: StepRefusal.Predecessor was not asked for")
	}
	return failure("step reply: neither StepAnswer nor StepRefusal")
}
