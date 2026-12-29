package participant

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// The steps answered here (transition.Steps).
const (
	StepGate     uint16 = 19 // D3
	StepPreserve uint16 = 20 // D4
	StepPromise  uint16 = 33 // C1
	StepRights   uint16 = 34 // C2
)

const (
	answerMagic   = "HFSNTPA\x00"
	requestDomain = "hfs-takeover-request\x00"
	maxCloses     = 32 // the predecessors of one attempt
)

// ErrInvalid: a request or configuration that no controller sends.
var ErrInvalid = errors.New("participant: invalid input")

// Close is one predecessor of a request. Promise is the exact stored bytes of
// its promise (C1, C2), and empty at D3 and D4.
type Close struct {
	Predecessor record.Hash
	Promise     []byte
}

// Request is one step for one node. To is the launch it is meant for. Closes is
// sorted by predecessor. A repeat is the identical request.
type Request struct {
	Cluster record.UUID
	Key     transition.Key
	To      record.Launch
	Trigger transition.Trigger
	Closes  []Close
	// Closure is what a message says of the first predecessor, zero if there was no message. It is no part of
	// the request's identity. The Door compares it with what the node knows.
	Closure record.UUID
}

func isStep(step uint16) bool { return step == StepGate || step == StepPreserve || hasPromise(step) }

func hasPromise(step uint16) bool { return step == StepPromise || step == StepRights }

// check refuses what no controller sends.
func (r Request) check() error {
	bad := func(what string) error { return fmt.Errorf("%w: request %s", ErrInvalid, what) }
	switch {
	case !r.Cluster.Valid() || !r.Key.Attempt.Valid() || !validLaunch(r.To) || r.Key.Instance != r.To.Node:
		return bad("identity")
	case !isStep(r.Key.Code):
		return bad("step")
	case r.Trigger != transition.TriggerSequencer && r.Trigger != transition.TriggerCold:
		return bad("trigger") // PARTNER gives these steps another scope (RC02b)
	}
	return checkCloses(r.Closes, r.Key.Attempt, hasPromise(r.Key.Code))
}

// checkCloses holds the predecessors of one step of an attempt, and their promises, against one another.
func checkCloses(closes []Close, attempt record.UUID, promises bool) error {
	bad := func(what string) error { return fmt.Errorf("%w: request %s", ErrInvalid, what) }
	if len(closes) == 0 || len(closes) > maxCloses {
		return bad("predecessors")
	}
	var first *record.TransitionPromise
	for i, c := range closes {
		if c.Predecessor == (record.Hash{}) || i > 0 && bytes.Compare(closes[i-1].Predecessor[:], c.Predecessor[:]) >= 0 {
			return bad("predecessors")
		}
		if !promises {
			if len(c.Promise) != 0 {
				return bad("promise at a step without one")
			}
			continue
		}
		p, err := record.DecodeTransitionPromise(c.Promise)
		if err != nil || p.PredecessorAuthority != c.Predecessor || p.Transition != attempt {
			return bad("promise")
		}
		if first == nil {
			first = &p
		}
		if p.Epoch != first.Epoch || p.Term != first.Term || p.RegistryRevision != first.RegistryRevision {
			return bad("promises without common counters")
		}
	}
	return nil
}

// own is the request with bytes of its own (C77). One that no message can carry is not copied: its answer,
// which has these promises too, could not be stored either. It comes after check.
func (r Request) own() (Request, error) {
	size := 4 // as in a message
	for _, c := range r.Closes {
		size += len(c.Predecessor) + 4 + len(c.Promise)
	}
	if size > record.MaxStepCloses {
		return Request{}, &Refusal{Reason: ReasonSize, Predecessor: r.Closes[0].Predecessor}
	}
	r.Closes = slices.Clone(r.Closes)
	for i, c := range r.Closes {
		r.Closes[i].Promise = bytes.Clone(c.Promise)
	}
	return r, nil
}

// digest names the whole request.
func (r Request) digest() record.Hash {
	b := append([]byte(requestDomain), r.Cluster[:]...)
	b = appendLaunch(appendKey(b, r.Key), r.To)
	b = binary.BigEndian.AppendUint32(append(b, byte(r.Trigger)), uint32(len(r.Closes)))
	for _, c := range r.Closes {
		b = appendBytes(append(b, c.Predecessor[:]...), c.Promise)
	}
	return sha256.Sum256(b)
}

func appendKey(b []byte, k transition.Key) []byte {
	b = binary.BigEndian.AppendUint16(append(b, k.Attempt[:]...), k.Code)
	return append(b, k.Instance[:]...)
}

// Outcome is what a step came to for one predecessor.
type Outcome uint8

const (
	// Done: the step's effect is there and durable where the step wants it.
	Done Outcome = iota + 1
	// Superseded: the promise floor is at Epoch and Term, and the promise is
	// not above it in both; the attempt ends.
	Superseded
	// Conflict: Existing is another promise at the same counters.
	Conflict
)

// RAM is what D4 found of the pending frames of one predecessor. There is no
// default: zero is never an answer to D4.
type RAM uint8

const (
	// RAMFlushed: Frames, at least one, were pending and are durable now.
	RAMFlushed RAM = iota + 1
	// RAMEmpty: the RAM is whole, and nothing was pending.
	RAMEmpty
	// RAMLost: RAM of this node under the predecessor is lost, not absent.
	// Frames names what a later launch still had.
	RAMLost
)

// LastState says whether there is a last frame. Zero is never an answer to C2.
type LastState uint8

const (
	// HasLast: Last names it.
	HasLast LastState = iota + 1
	// NoLast: no journal of the node under the predecessor that is in its place has
	// or had a frame. That proves no absence (Ledger.Last).
	NoLast
)

// Right is one closed right of the answering launch. Frontier is the highest slot that the launch
// granted under the predecessor, and only a SequencerGate has one: beside any other right it is 0
// and means nothing. An answer without a SequencerGate says no frontier, not 0.
type Right struct {
	Kind     fence.Kind
	Frontier uint64
}

// Result is the answer for one predecessor. Only the fields of the step and
// the outcome are set.
type Result struct {
	Predecessor record.Hash
	Promise     []byte // C1, C2: the exact bytes that were asked for
	Outcome     Outcome
	Epoch, Term uint64             // Superseded
	Existing    []byte             // Conflict
	RAM         RAM                // D4
	Frames      []record.NormalRef // D4: rising by stream and sequence
	Rights      []Right            // C2: every right of the launch, by kind
	LastState   LastState          // C2
	Last        *record.NormalRef  // C2: a frame that is there, exactly with HasLast; no frontier (Ledger.Last)
}

// Answer is a node's answer to one request, made by Launch.
type Answer struct {
	Cluster record.UUID
	Key     transition.Key
	Launch  record.Launch
	Request record.Hash
	Results []Result
}

// Replies are the CLOSED(P) replies of a C2 answer for fence.Closer.
func (a Answer) Replies() []fence.Reply {
	var out []fence.Reply
	for _, r := range a.Results {
		for _, right := range r.Rights {
			out = append(out, fence.Reply{Domain: fence.Key{Kind: right.Kind, Launch: a.Launch, Predecessor: r.Predecessor},
				Answer: fence.AnswerClosed, Promise: bytes.Clone(r.Promise), Frontier: right.Frontier})
		}
	}
	return out
}

func (a Answer) check() error {
	if !a.Cluster.Valid() || !a.Key.Attempt.Valid() || !validLaunch(a.Launch) || a.Key.Instance != a.Launch.Node || a.Request == (record.Hash{}) {
		return corrupt("answer identity")
	}
	if len(a.Results) == 0 || len(a.Results) > maxCloses {
		return corrupt("answer results")
	}
	for i, r := range a.Results {
		if r.Predecessor == (record.Hash{}) || i > 0 && bytes.Compare(a.Results[i-1].Predecessor[:], r.Predecessor[:]) >= 0 {
			return corrupt("answer predecessors")
		}
		if err := a.checkResult(r); err != nil {
			return err
		}
	}
	return nil
}

func (a Answer) checkResult(r Result) error {
	step, done := a.Key.Code, r.Outcome == Done
	if !isStep(step) {
		return corrupt("answer step")
	}
	if hasPromise(step) {
		p, err := record.DecodeTransitionPromise(r.Promise)
		if err != nil || p.PredecessorAuthority != r.Predecessor || p.Transition != a.Key.Attempt {
			return corrupt("answer promise")
		}
		if err := checkRefusal(p, r); err != nil {
			return err
		}
	} else if len(r.Promise) != 0 || !done {
		return corrupt("answer of a step without a promise")
	}
	if r.Outcome < Done || r.Outcome > Conflict || r.Outcome != Superseded && r.Epoch|r.Term != 0 || (r.Outcome == Conflict) != (len(r.Existing) != 0) {
		return corrupt("answer outcome")
	}
	if err := checkFrames(step == StepPreserve, r); err != nil {
		return err
	}
	closed := step == StepRights && done
	if closed != (len(r.Rights) != 0) {
		return corrupt("answer rights")
	}
	if closed != (r.LastState == HasLast || r.LastState == NoLast) || !closed && r.LastState != 0 || (r.LastState == HasLast) != (r.Last != nil) {
		return corrupt("answer last frame")
	}
	for i, right := range r.Rights {
		if right.Kind < fence.SequencerGate || right.Kind >= fence.View || i > 0 && r.Rights[i-1].Kind >= right.Kind {
			return corrupt("answer right")
		}
	}
	for _, f := range append(slices.Clone(r.Frames), deref(r.Last)...) {
		if f.Stream.Origin != a.Launch.Node || f.Stream.Cluster != a.Cluster {
			return corrupt("frame of another node")
		}
	}
	return nil
}

// checkRefusal holds a refusal against the promise that it refuses: a wrong
// one would end or quarantine an attempt for nothing.
func checkRefusal(p record.TransitionPromise, r Result) error {
	switch r.Outcome {
	case Superseded:
		if p.Epoch > r.Epoch && p.Term > r.Term {
			return corrupt("superseded by a floor below the promise")
		}
	case Conflict:
		held, err := record.DecodeTransitionPromise(r.Existing)
		if err != nil || held.Epoch != p.Epoch || held.Term != p.Term || bytes.Equal(r.Existing, r.Promise) {
			return corrupt("conflict without another promise at the same counters")
		}
	}
	return nil
}

func checkFrames(preserve bool, r Result) error {
	switch {
	case !preserve && r.RAM == 0 && len(r.Frames) == 0:
		return nil
	case !preserve || r.RAM < RAMFlushed || r.RAM > RAMLost || r.RAM == RAMFlushed && len(r.Frames) == 0 || r.RAM == RAMEmpty && len(r.Frames) != 0:
		return corrupt("answer frames")
	}
	for i := 1; i < len(r.Frames); i++ {
		if compareRefs(r.Frames[i-1], r.Frames[i]) >= 0 {
			return corrupt("order of the frames")
		}
	}
	return nil
}

// compareRefs orders frames by their position, which only one frame can have:
// by stream (its canonical bytes) and sequence.
func compareRefs(a, b record.NormalRef) int {
	x, y := a.Stream, b.Stream
	return cmp.Or(bytes.Compare(x.Cluster[:], y.Cluster[:]), bytes.Compare(x.Volume[:], y.Volume[:]), bytes.Compare(x.Generation[:], y.Generation[:]),
		bytes.Compare(x.Configuration[:], y.Configuration[:]), cmp.Compare(x.Epoch, y.Epoch), bytes.Compare(x.Origin[:], y.Origin[:]),
		bytes.Compare(x.Journal[:], y.Journal[:]), cmp.Compare(a.Sequence, b.Sequence))
}

func deref(r *record.NormalRef) []record.NormalRef {
	if r == nil {
		return nil
	}
	return []record.NormalRef{*r}
}

// EncodeAnswer returns the exact bytes of an answer.
func EncodeAnswer(a Answer) ([]byte, error) {
	if err := a.check(); err != nil {
		return nil, err
	}
	b := appendLaunch(appendKey(append([]byte(nil), a.Cluster[:]...), a.Key), a.Launch)
	b = binary.BigEndian.AppendUint32(append(b, a.Request[:]...), uint32(len(a.Results)))
	for _, r := range a.Results {
		b = append(appendBytes(append(b, r.Predecessor[:]...), r.Promise), byte(r.Outcome))
		b = binary.BigEndian.AppendUint64(binary.BigEndian.AppendUint64(b, r.Epoch), r.Term)
		b = append(appendBytes(b, r.Existing), byte(r.RAM))
		var err error
		if b, err = appendRefs(b, r.Frames); err != nil {
			return nil, err
		}
		b = binary.BigEndian.AppendUint32(b, uint32(len(r.Rights)))
		for _, right := range r.Rights {
			b = binary.BigEndian.AppendUint64(append(b, byte(right.Kind)), right.Frontier)
		}
		if b, err = appendRefs(append(b, byte(r.LastState)), deref(r.Last)); err != nil {
			return nil, err
		}
	}
	return seal(answerMagic, b)
}

func appendRefs(b []byte, refs []record.NormalRef) ([]byte, error) {
	b = binary.BigEndian.AppendUint32(b, uint32(len(refs)))
	for _, ref := range refs {
		raw, err := record.EncodeNormalRef(ref)
		if err != nil {
			return nil, corrupt(err.Error())
		}
		b = append(b, raw...)
	}
	return b, nil
}

// DecodeAnswer accepts only bytes that EncodeAnswer writes.
func DecodeAnswer(b []byte) (Answer, error) { return decode(answerMagic, b, readAnswer, EncodeAnswer) }

func readAnswer(r *reader) Answer {
	a := Answer{Cluster: r.uuid(), Key: transition.Key{Attempt: r.uuid(), Code: r.u16(), Instance: r.uuid()}, Launch: r.launch(), Request: r.hash()}
	for range r.count(32) {
		res := Result{Predecessor: r.hash(), Promise: r.bytes(), Outcome: Outcome(r.u8()), Epoch: r.u64(), Term: r.u64(), Existing: r.bytes(), RAM: RAM(r.u8())}
		res.Frames = r.refs()
		for range r.count(9) {
			res.Rights = append(res.Rights, Right{Kind: fence.Kind(r.u8()), Frontier: r.u64()})
		}
		res.LastState = LastState(r.u8())
		if last := r.refs(); len(last) == 1 {
			res.Last = &last[0]
		} else if len(last) > 1 {
			r.bad = true
		}
		a.Results = append(a.Results, res)
	}
	return a
}

func (r *reader) refs() []record.NormalRef {
	var out []record.NormalRef
	for range r.count(record.NormalRefSize) {
		out = append(out, r.ref())
	}
	return out
}

// Response is what a node sends for a request: the stored bytes, and around
// them the launch that gives them now. A later launch hands on what an earlier
// one answered; those bytes still speak for the earlier one only.
type Response struct {
	By     record.Launch
	Answer []byte
}

// ErrHandedOn: a later launch hands on an answer to D3 or D4. The gate and the
// RAM were those of a launch that is over, and before C1 nothing binds the
// later one, so the asker must not go on as if the node had answered.
var ErrHandedOn = errors.New("participant: gate or RAM of a launch that is over")

// ReadResponse is the asker's check: resp holds an answer to exactly this
// request, made by the launch that it was meant for. handedOn says that
// another launch of the node gives it. That is an answer at C1 and C2, whose
// promise binds the node and not the launch: it closes the rights of the
// earlier launch and none of the later. At D3 and D4 it is ErrHandedOn.
func ReadResponse(r Request, resp Response) (a Answer, handedOn bool, err error) {
	if a, err = readAnswerTo(r, resp.Answer); err != nil {
		return Answer{}, false, err
	}
	if !validLaunch(resp.By) || resp.By.Node != r.To.Node {
		return Answer{}, false, fmt.Errorf("%w: answer from another node", ErrInvalid)
	}
	handedOn = resp.By != r.To
	if handedOn && !hasPromise(r.Key.Code) {
		return Answer{}, true, ErrHandedOn
	}
	return a, handedOn, nil
}

// readAnswerTo checks the bytes alone.
func readAnswerTo(r Request, raw []byte) (Answer, error) {
	if err := r.check(); err != nil {
		return Answer{}, err
	}
	a, err := DecodeAnswer(raw)
	if err != nil {
		return Answer{}, err
	}
	same := a.Cluster == r.Cluster && a.Key == r.Key && a.Launch == r.To && a.Request == r.digest() &&
		slices.EqualFunc(a.Results, r.Closes, func(res Result, c Close) bool {
			return res.Predecessor == c.Predecessor && bytes.Equal(res.Promise, c.Promise)
		})
	if !same {
		return Answer{}, fmt.Errorf("%w: answer to another request", ErrInvalid)
	}
	return a, nil
}
