package participant

import (
	"errors"
	"fmt"
	"math"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/promise"
)

// A request that gets no answer is refused in one of two ways, and whoever asks
// must keep them apart. Neither is silence, neither closes anything, and
// neither is stored.
var (
	// ErrNotYet: what is missing may come by itself (etcd is reached again, the
	// startup floor is complete). The identical request may be sent again. A
	// grant that etcd denies or that is damaged is neither this nor ErrNever:
	// it keeps the name of the promise store, and a person looks.
	ErrNotYet = errors.New("participant: not yet")
	// ErrNever: this request never gets another reply from this node, whichever launch
	// is asked. A *Refusal tells why.
	ErrNever = errors.New("participant: never for this request")
)

// Reason is why a request is refused for good.
type Reason uint8

const (
	// ReasonRevision: the promise is above the floor, but a promise with a
	// higher registry revision is kept. A new attempt with that revision is needed.
	ReasonRevision Reason = iota + 1
	// ReasonExhausted: a counter of the floor is at its end (NEEDS_OPERATOR).
	// A new attempt does not help, only a new generation.
	ReasonExhausted
	// ReasonRetired: a loss record retired a volume of the predecessor.
	ReasonRetired
	// ReasonInvalid: the promise does not fit its predecessor.
	ReasonInvalid
	// ReasonSize: the answer could be larger than a record may be. Nothing was
	// stopped or promised for this request.
	ReasonSize
	// ReasonConflict: as ReasonSize, and another promise at the same counters is
	// kept: the attempt goes to QUARANTINED, as after an answer that says so.
	ReasonConflict
	// ReasonSharedVolume: two predecessors of the request are over one volume.
	// The promise for the first would make the second a conflict.
	ReasonSharedVolume
	_ // not-the-controller, which nobody is told any more
	// ReasonDiffers: etcd's record of the attempt has another trigger, predecessor, volume or counter.
	ReasonDiffers
	// ReasonNotReserved: a volume of the predecessor is not reserved by the attempt.
	ReasonNotReserved
)

func (r Reason) String() string {
	return map[Reason]string{ReasonRevision: "registry-revision", ReasonExhausted: "counters-exhausted", ReasonRetired: "retired",
		ReasonInvalid: "invalid-promise", ReasonSize: "answer-too-large", ReasonConflict: "conflict-too-large", ReasonSharedVolume: "two-predecessors-of-one-volume",
		ReasonDiffers: "attempt-differs", ReasonNotReserved: "not-reserved"}[r]
}

// Refusal is an ErrNever with its reason. Epoch and Term are the floor at ReasonRevision and
// ReasonExhausted. Kept is the highest registry revision of a promise that this node keeps, over
// every volume of every predecessor of the request, at ReasonRevision only.
type Refusal struct {
	Reason      Reason
	Predecessor record.Hash
	Epoch, Term uint64
	Kept        uint64
}

func (r *Refusal) Error() string {
	return fmt.Sprintf("%v: %v (predecessor %x, floor %d,%d, kept registry revision %d)", ErrNever, r.Reason, r.Predecessor[:8], r.Epoch, r.Term, r.Kept)
}

// RevisionAhead refuses a promise whose registry revision is above that of this node, before any
// effect: kept, it would close the node for every attempt with the true one. It is no ErrNever,
// as the node's registry may rise.
type RevisionAhead struct {
	Promise, Own uint64
}

func (r *RevisionAhead) Error() string {
	return fmt.Sprintf("participant: the promise has registry revision %d, and this node has %d", r.Promise, r.Own)
}

// Is makes every Refusal an ErrNever.
func (r *Refusal) Is(target error) bool { return target == ErrNever }

// refusedBy names an error of the promise store. One that is neither for good
// nor known to pass, such as damage, stays as it is: a person decides.
func refusedBy(pred record.Hash, err error) error {
	never := func(r Reason) error { return errors.Join(&Refusal{Reason: r, Predecessor: pred}, err) }
	switch {
	case errors.Is(err, promise.ErrGrantDenied), errors.Is(err, promise.ErrGrantUnreadable):
		return err // also as the cause of an incomplete floor
	case errors.Is(err, promise.ErrIncomplete):
		return fmt.Errorf("%w: %w", ErrNotYet, err)
	case errors.Is(err, promise.ErrRetired):
		return never(ReasonRetired)
	case errors.Is(err, promise.ErrInvalid):
		return never(ReasonInvalid)
	}
	return err
}

// The fixed bytes of an answer (EncodeAnswer), without its lists and strings.
const (
	answerBytes = headerBytes + 4 + 16 + 16 + 2 + 16 + 32 + 32 + 4
	resultBytes = 32 + 4 + 1 + 8 + 8 + 4 + 1 + 4 + 4 + 1 + 4
	rightBytes  = 1 + 8
)

// fits refuses a request whose answer could be too large to be stored, before
// anything is stopped: the effect would be there and could never be told.
func (n *Node) fits(r Request) error {
	size, conflict, err := n.largest(r)
	switch {
	case err != nil:
		return err
	case size <= maxRecordBytes:
		return nil
	case conflict != (record.Hash{}):
		return &Refusal{Reason: ReasonConflict, Predecessor: conflict}
	}
	return &Refusal{Reason: ReasonSize, Predecessor: r.Closes[0].Predecessor}
}

// largest is the size of the largest answer that r can get, and a predecessor
// for which another promise is kept at the same counters. C1 counts what C2 of
// the same attempt adds, so that C2 does not fail behind it.
func (n *Node) largest(r Request) (size int, conflict record.Hash, err error) {
	size = answerBytes
	for _, want := range r.Closes {
		c := n.closures[want.Predecessor]
		size += resultBytes + len(want.Promise)
		switch {
		case r.Key.Code == StepPreserve:
			frames := c.Ledger.MaxPending()
			if frames < 0 || frames > maxRecordBytes/record.NormalRefSize {
				return 0, conflict, &Refusal{Reason: ReasonSize, Predecessor: want.Predecessor}
			}
			size += frames * record.NormalRefSize
		case hasPromise(r.Key.Code):
			held, err := n.conflicting(c, want.Promise)
			if err != nil {
				return 0, conflict, refusedBy(want.Predecessor, err)
			}
			if held != 0 {
				conflict = want.Predecessor
			}
			size += max(held, len(c.Rights)*rightBytes+record.NormalRefSize)
		}
	}
	return size, conflict, nil
}

// notAhead refuses a promise above the registry revision of this node.
func (n *Node) notAhead(r Request) error {
	if !hasPromise(r.Key.Code) {
		return nil
	}
	own := n.revision() // 0, which no registry has, refuses all
	for _, c := range r.Closes {
		p, err := record.DecodeTransitionPromise(c.Promise)
		if err != nil {
			return err
		}
		if p.RegistryRevision > own {
			if worse := n.worse(r); worse != nil {
				return worse
			}
			return &RevisionAhead{Promise: p.RegistryRevision, Own: own}
		}
	}
	return nil
}

// worse is a refusal for good by any predecessor of r that raising the registry would not cure
// (C43, finding 40), or nil. It is asked before a person is told to raise it. Another promise at
// the same counters has no such name, and needs a person: the attempt would end in quarantine.
func (n *Node) worse(r Request) error {
	for _, want := range r.Closes {
		p, err := record.DecodeTransitionPromise(want.Promise)
		if err != nil {
			return err
		}
		a := n.closures[want.Predecessor].Authority
		for _, v := range a.Volumes {
			f, err := n.promises.Floor(promise.Lineage{Cluster: a.Cluster, Generation: a.RecoveryGeneration, Volume: v.Volume})
			if err != nil {
				return refusedBy(want.Predecessor, fmt.Errorf("the floor of volume %s: %w", v.Volume, err))
			}
			epoch, term := f.Effective()
			same := f.Promise != nil && f.Promise.Epoch == p.Epoch && f.Promise.Term == p.Term
			switch kept := same && slices.Equal(f.PromiseBytes, want.Promise); {
			case v.Epoch >= p.Epoch:
				return &Refusal{Reason: ReasonInvalid, Predecessor: want.Predecessor}
			case !kept && (epoch == math.MaxUint64 || term == math.MaxUint64):
				return &Refusal{Reason: ReasonExhausted, Predecessor: want.Predecessor, Epoch: epoch, Term: term}
			case same && !kept:
				return fmt.Errorf("%w: volume %s", errOtherPromise, v.Volume)
			}
		}
	}
	return nil
}

var errOtherPromise = errors.New("participant: another promise is kept at the counters of this one")

// withKept completes a refusal for the registry revision, if no predecessor has a worse one. If a floor cannot be read, the highest
// kept revision is not known, and its error is told instead: an attempt with one that is too low
// would be refused again.
func (n *Node) withKept(r Request, err error) error {
	why, ok := errors.AsType[*Refusal](err)
	if !ok || why.Reason != ReasonRevision {
		return err
	}
	if worse := n.worse(r); worse != nil {
		return worse
	}
	for _, want := range r.Closes {
		a := n.closures[want.Predecessor].Authority
		for _, v := range a.Volumes {
			f, err := n.promises.Floor(promise.Lineage{Cluster: a.Cluster, Generation: a.RecoveryGeneration, Volume: v.Volume})
			if err != nil {
				return fmt.Errorf("the highest kept registry revision: %w", err)
			}
			if f.Promise != nil {
				why.Kept = max(why.Kept, f.Promise.RegistryRevision)
			}
		}
	}
	return err
}

// conflicting is the size of the largest other promise that is kept at the
// counters of body for a volume of c, or 0.
func (n *Node) conflicting(c Closure, body []byte) (size int, err error) {
	p, err := record.DecodeTransitionPromise(body)
	if err != nil {
		return 0, err
	}
	for _, v := range c.Authority.Volumes {
		f, err := n.promises.Floor(promise.Lineage{Cluster: c.Authority.Cluster, Generation: c.Authority.RecoveryGeneration, Volume: v.Volume})
		if err != nil {
			return 0, err
		}
		if f.Promise != nil && f.Promise.Epoch == p.Epoch && f.Promise.Term == p.Term && !slices.Equal(f.PromiseBytes, body) {
			size = max(size, len(f.PromiseBytes))
		}
	}
	return size, nil
}
