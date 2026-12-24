package participant

import (
	"bytes"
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
}

func hasPromise(step uint16) bool { return step == StepPromise || step == StepRights }

// check returns the decoded promises, in the order of Closes.
func (r Request) check() ([]record.TransitionPromise, error) {
	bad := func(what string) error { return fmt.Errorf("%w: request %s", ErrInvalid, what) }
	switch {
	case !r.Cluster.Valid() || !r.Key.Attempt.Valid() || !validLaunch(r.To) || r.Key.Instance != r.To.Node:
		return nil, bad("identity")
	case !slices.Contains([]uint16{StepGate, StepPreserve, StepPromise, StepRights}, r.Key.Code):
		return nil, bad("step")
	case r.Trigger != transition.TriggerSequencer && r.Trigger != transition.TriggerCold:
		return nil, bad("trigger") // PARTNER gives these steps another scope (RC02b)
	case len(r.Closes) == 0 || len(r.Closes) > maxCloses:
		return nil, bad("predecessors")
	}
	var out []record.TransitionPromise
	for i, c := range r.Closes {
		if c.Predecessor == (record.Hash{}) || i > 0 && bytes.Compare(r.Closes[i-1].Predecessor[:], c.Predecessor[:]) >= 0 {
			return nil, bad("predecessors")
		}
		if !hasPromise(r.Key.Code) {
			if len(c.Promise) != 0 {
				return nil, bad("promise at a step without one")
			}
			continue
		}
		p, err := record.DecodeTransitionPromise(c.Promise)
		if err != nil || p.PredecessorAuthority != c.Predecessor || p.Transition != r.Key.Attempt {
			return nil, bad("promise")
		}
		if len(out) > 0 && (p.Epoch != out[0].Epoch || p.Term != out[0].Term || p.RegistryRevision != out[0].RegistryRevision) {
			return nil, bad("promises without common counters")
		}
		out = append(out, p)
	}
	return out, nil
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
	// Superseded: the promise floor is at Epoch and Term; the attempt ends.
	Superseded
	// Conflict: Existing is another promise at the same counters.
	Conflict
)

// Right is one closed right of the answering launch.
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
	Epoch, Term uint64 // Superseded
	Existing    []byte // Conflict
	LostRAM     bool   // D4: RAM of this node under the predecessor is lost, not absent
	Frames      []record.NormalRef
	Rights      []Right           // C2: every right of the launch, by kind
	Last        *record.NormalRef // C2: the node's last frame under the predecessor; nil: none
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
	if step != StepGate && step != StepPreserve && !hasPromise(step) {
		return corrupt("answer step")
	}
	if hasPromise(step) {
		p, err := record.DecodeTransitionPromise(r.Promise)
		if err != nil || p.PredecessorAuthority != r.Predecessor || p.Transition != a.Key.Attempt {
			return corrupt("answer promise")
		}
	} else if len(r.Promise) != 0 || !done {
		return corrupt("answer of a step without a promise")
	}
	if r.Outcome < Done || r.Outcome > Conflict || r.Outcome != Superseded && r.Epoch|r.Term != 0 || (r.Outcome == Conflict) != (len(r.Existing) != 0) {
		return corrupt("answer outcome")
	}
	if step != StepPreserve && (r.LostRAM || len(r.Frames) != 0) {
		return corrupt("answer frames")
	}
	closed := step == StepRights && done
	if closed != (len(r.Rights) != 0) || !closed && r.Last != nil {
		return corrupt("answer rights")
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
		b = appendBool(appendBytes(b, r.Existing), r.LostRAM)
		var err error
		if b, err = appendRefs(b, r.Frames); err != nil {
			return nil, err
		}
		b = binary.BigEndian.AppendUint32(b, uint32(len(r.Rights)))
		for _, right := range r.Rights {
			b = binary.BigEndian.AppendUint64(append(b, byte(right.Kind)), right.Frontier)
		}
		if b, err = appendRefs(b, deref(r.Last)); err != nil {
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
		res := Result{Predecessor: r.hash(), Promise: r.bytes(), Outcome: Outcome(r.u8()), Epoch: r.u64(), Term: r.u64(), Existing: r.bytes(), LostRAM: r.flag()}
		res.Frames = r.refs()
		for range r.count(9) {
			res.Rights = append(res.Rights, Right{Kind: fence.Kind(r.u8()), Frontier: r.u64()})
		}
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

// ReadAnswer is the asker's check: raw is an answer to exactly this request,
// made by the launch that it was meant for.
func ReadAnswer(r Request, raw []byte) (Answer, error) {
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
