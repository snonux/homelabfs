package participant

// What the log of the asks means for an attempt (T9, slice 9a, task ad5): which record may follow
// which, and the calls of the controller and its Asker.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

var (
	// ErrAttemptOver: the attempt ended or is held for good. It asks nobody any more.
	ErrAttemptOver = errors.New("participant: the attempt goes no further")
	// ErrControllerRestarted: the attempt is of an earlier launch of this node.
	ErrControllerRestarted = errors.New("participant: NEEDS_OPERATOR(controller-restarted): the attempt is of an earlier launch of its controller")
	// ErrNoAsk: the log has no such attempt or request.
	ErrNoAsk = errors.New("participant: the log of the asks has no such request")
)

// askKey is one key of an attempt.
type askKey struct {
	request Request
	notYet  time.Time
	stored  Response
	gone    bool
}

// askAttempt is what the records of one attempt come to.
type askAttempt struct {
	hashes   []record.Hash // of each record
	found    AskFound
	reserved *AskReserved
	asks     map[transition.Key]*askKey
	promises []Close            // one for each predecessor, before C1
	closed   []fence.Completion // one for each domain, by their ordinals
	stops    []record.UUID      // the nodes with a request for D3
	told     []record.Launch    // each once
	// What went to the fence broker, and every nonce of it. The nonces stay when the rest is forgotten.
	exchanges []Exchange
	nonces    []record.Hash
	end       *AskEnd
}

func newAskAttempt() *askAttempt {
	return &askAttempt{asks: map[transition.Key]*askKey{}}
}

var _ AskLog = (*AskStore)(nil)

// allows tells why r may not follow the records of a. It is asked for before a record is written
// and again when it is read, so that no log says what the controller could not have written.
func (a *askAttempt) allows(r askRecord) error {
	bad := func(what string) error { return fmt.Errorf("%w: log of the asks: %s", ErrInvalid, what) }
	first := len(a.hashes) == 0
	k := a.asks[r.key()]
	switch {
	case first != a.begins(r):
		return bad("an attempt begins once, and D1 finds once")
	case first:
		return nil
	case a.raises(r):
		return nil
	case a.end != nil:
		return fmt.Errorf("%w: %s", ErrAttemptOver, a.end.Problem)
	case r.Kind == askFound:
		return a.allowsFound(r.Found)
	case r.Kind == askReserved && (a.reserved != nil || a.found.Revision == 0):
		return bad("a second reservation, or one before D1")
	case r.Kind == askEnd && r.Step == 0:
		return nil // of no reply
	case r.Kind == askTold:
		return a.allowsTold(r.Told)
	case r.Kind > askReserved && a.reserved == nil:
		return bad("an ask before D2")
	case r.Kind == askPromises:
		return a.allowsPromises(r.Promises)
	case r.Kind == askClosed:
		return a.allowsClosed(r.Closed)
	case r.Kind == askSent:
		return a.allowsSent(r.Exchange)
	case r.Kind == askProof || r.Kind == askUnknown:
		return a.allowsReply(r)
	case r.Kind == askIntent && k != nil:
		return bad("a second request under one key")
	case r.Kind == askIntent:
		return a.allowsIntent(r.Request)
	case r.Kind > askIntent && k == nil:
		return bad("a reply without a request")
	case r.Kind > askIntent && (len(k.stored.Answer) != 0 || k.gone):
		return bad("a second reply under one key")
	case r.Kind == askNotYet && !k.notYet.IsZero():
		return bad("a second first NOT_YET")
	case r.Kind == askAnswer:
		return sameAction(k.request, r.Response, AskAnswered)
	case r.Kind == askEnd && len(r.End.Response.Answer) != 0:
		return sameAction(k.request, r.End.Response, r.End.Action)
	}
	return nil
}

// begins: r is a first record. What D1 found can also follow askBegun.
func (a *askAttempt) begins(r askRecord) bool {
	return r.Kind == askBegun || r.Kind == askFound && (len(a.hashes) == 0 || a.found.Revision != 0)
}

// allowsFound: D1 finds what the attempt began against.
func (a *askAttempt) allowsFound(f AskFound) error {
	if !reflect.DeepEqual(a.found, f.begins()) {
		return fmt.Errorf("%w: D1 of another attempt than the one that began", ErrInvalid)
	}
	return nil
}

// raises: the attempt was ended by somebody else while a node was asked, and the reply of that node has a
// higher registry revision. The first end stays; only the revision counts.
func (a *askAttempt) raises(r askRecord) bool {
	return a.end != nil && r.Kind == askEnd && r.Step != 0 && r.End.Floor.Revision > a.end.Floor.Revision
}

// allowsIntent holds a request against D1 and D2, as the node that is asked will.
func (a *askAttempt) allowsIntent(r Request) error {
	bad := func(what string) error { return fmt.Errorf("%w: request with %s", ErrInvalid, what) }
	if r.Trigger != a.found.Trigger {
		return bad("another trigger than the attempt")
	}
	for _, c := range r.Closes {
		if !slices.Contains(a.found.Predecessors, c.Predecessor) {
			return bad("a predecessor that is not of the attempt")
		}
		if hasPromise(r.Key.Code) && !slices.ContainsFunc(a.promises, func(p Close) bool { return sameClose(p, c) }) {
			return bad("a promise whose bytes were not stored first")
		}
	}
	return nil
}

// allowsPromises: they are written once, whole, and are what D1 and D2 make them.
func (a *askAttempt) allowsPromises(promises []Close) error {
	bad := func(what string) error { return fmt.Errorf("%w: promises %s", ErrInvalid, what) }
	if a.promises != nil {
		return bad("beside those that were stored first")
	}
	if !slices.EqualFunc(promises, a.found.Predecessors, func(c Close, h record.Hash) bool { return c.Predecessor == h }) {
		return bad("for other predecessors than the attempt has")
	}
	p, err := record.DecodeTransitionPromise(promises[0].Promise) // the others have the same counters
	if err != nil {
		return err
	}
	if p.Epoch != a.reserved.Epoch || p.Term != a.reserved.Term || p.RegistryRevision != a.found.Revision {
		return bad("with other counters than were reserved, or another registry revision")
	}
	return nil
}

// allowsClosed: a domain is closed once, for the promise that its predecessor got.
func (a *askAttempt) allowsClosed(c fence.Completion) error {
	switch {
	case !slices.ContainsFunc(a.promises, func(p Close) bool { return sameClose(p, Close{c.Domain.Predecessor, c.Promise}) }):
		return fmt.Errorf("%w: a close for another promise than was stored", ErrInvalid)
	case a.hasClosed(c.Domain):
		return fmt.Errorf("%w: a second close of %s", ErrInvalid, c.Domain)
	case c.Ordinal != uint64(len(a.closed))+1:
		return fmt.Errorf("%w: close %d of %s, after %d", ErrInvalid, c.Ordinal, c.Domain, len(a.closed))
	}
	return nil
}

// allowsTold: a launch is noted once.
func (a *askAttempt) allowsTold(launches []record.Launch) error {
	for i, l := range launches {
		if slices.Contains(a.told, l) || slices.Contains(launches[:i], l) {
			return fmt.Errorf("%w: launch %v of node %v is told twice", ErrInvalid, l.Incarnation, l.Node)
		}
	}
	return nil
}

func (a *askAttempt) hasClosed(k fence.Key) bool {
	return slices.ContainsFunc(a.closed, func(c fence.Completion) bool { return c.Domain == k })
}

// sameAction: the reply answers exactly this request, and it means what the record says of it.
func sameAction(r Request, resp Response, want AskAction) error {
	n, err := answerNote(r, resp)
	if err == nil && n.Action != want {
		err = fmt.Errorf("%w: the answer means another action than %d", ErrInvalid, want)
	}
	return err
}

func (a *askAttempt) apply(r askRecord, hash record.Hash) {
	a.hashes = append(a.hashes, hash)
	switch k := a.asks[r.key()]; r.Kind {
	case askFound, askBegun:
		a.found = r.Found
	case askReserved:
		a.reserved = &r.Reserved
	case askIntent:
		a.asks[r.key()] = &askKey{request: r.Request}
		if r.Step == StepGate {
			a.stops = append(a.stops, r.Node)
		}
	case askPromises:
		a.promises = r.Promises
	case askClosed:
		a.closed = append(a.closed, r.Closed)
	case askTold:
		a.told = append(a.told, r.Told...)
	case askSent, askProof, askUnknown:
		a.applyBroker(r)
	case askNotYet:
		k.notYet = r.At
	case askAnswer:
		k.stored = r.Response
	case askGone:
		k.gone = true
	case askEnd:
		if a.end != nil { // what Attempts gave to others is not changed
			first := *a.end
			first.Floor = r.End.Floor
			r.End = first
		}
		a.end = &r.End
		a.forget()
	}
}

// forget drops the bytes of an attempt that asks nobody any more. The disk has them.
func (a *askAttempt) forget() { a.asks, a.promises, a.closed, a.exchanges = nil, nil, nil, nil }

// attempt gives an attempt of this launch that goes on. The caller holds s.mu.
func (s *AskStore) attempt(id record.UUID) (*askAttempt, error) {
	if err := s.usable(); err != nil {
		return nil, err
	}
	a := s.attempts[id]
	switch {
	case a == nil:
		return nil, fmt.Errorf("%w: attempt %v", ErrNoAsk, id)
	case a.end != nil:
		return nil, fmt.Errorf("%w: attempt %v: %s", ErrAttemptOver, id, a.end.Problem)
	case a.found.Controller != s.self:
		return nil, fmt.Errorf("%w: %v", ErrControllerRestarted, id)
	}
	return a, nil
}

// Found begins an attempt of this launch, before D2. The same again is no second one.
func (s *AskStore) Found(ctx context.Context, attempt record.UUID, f AskFound) error {
	if f.Controller != s.self {
		return fmt.Errorf("%w: an attempt of another launch", ErrInvalid)
	}
	f.Members, f.Predecessors, f.Activations = slices.Clone(f.Members), slices.Clone(f.Predecessors), slices.Clone(f.Activations)
	s.mu.Lock()
	defer s.mu.Unlock()
	if a, err := s.attempt(attempt); err == nil && reflect.DeepEqual(a.found, f) {
		return nil
	} else if err != nil && !errors.Is(err, ErrNoAsk) {
		return err
	}
	return s.append(ctx, askRecord{Attempt: attempt, Kind: askFound, Found: f})
}

// Begin begins an attempt of this launch that was told of launches before D1 found all, so that StoreTold has a place.
// Found follows, with the same volumes and predecessors. Of an attempt that began it writes nothing.
func (s *AskStore) Begin(ctx context.Context, attempt record.UUID, members []record.UUID, predecessors []record.Hash) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.attempt(attempt); !errors.Is(err, ErrNoAsk) {
		return err
	}
	return s.append(ctx, askRecord{Attempt: attempt, Kind: askBegun, Found: AskFound{Controller: s.self, Members: slices.Clone(members), Predecessors: slices.Clone(predecessors)}})
}

// Reserved notes what D2 reserved, read back from etcd. The same again is no second one.
func (s *AskStore) Reserved(ctx context.Context, attempt record.UUID, v AskReserved) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, err := s.attempt(attempt)
	if err != nil {
		return err
	}
	if a.reserved != nil && *a.reserved == v {
		return nil
	}
	return s.append(ctx, askRecord{Attempt: attempt, Kind: askReserved, Reserved: v})
}

// StorePromises syncs the exact bytes of every promise of an attempt, before the INTENT of C1. They are written
// once. If the log has some, nothing is written, and other ones are ErrOtherRequest: what is sent is what Promises gives.
func (s *AskStore) StorePromises(ctx context.Context, attempt record.UUID, promises []Close) error {
	r, err := Request{Closes: promises}.own()
	if len(promises) == 0 || err != nil {
		return errors.Join(fmt.Errorf("%w: promises", ErrInvalid), err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	a, err := s.attempt(attempt)
	if err != nil {
		return err
	}
	if a.promises != nil {
		if !slices.EqualFunc(a.promises, r.Closes, sameClose) {
			return ErrOtherRequest
		}
		return nil
	}
	return s.append(ctx, askRecord{Attempt: attempt, Kind: askPromises, Promises: r.Closes})
}

func sameClose(a, b Close) bool {
	return a.Predecessor == b.Predecessor && bytes.Equal(a.Promise, b.Promise)
}

// Promises gives the stored bytes, none before StorePromises.
func (s *AskStore) Promises(attempt record.UUID) ([]Close, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, err := s.attempt(attempt)
	if err != nil || a.promises == nil {
		return nil, err
	}
	r, err := Request{Closes: a.promises}.own()
	return r.Closes, err
}

// StoreClosed syncs the FENCE_COMPLETED record of one domain (Takeover, part 8, P7). The first one of a domain
// stays, and the store counts them: a Closer that was made again begins at 1.
func (s *AskStore) StoreClosed(ctx context.Context, attempt record.UUID, c fence.Completion) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, err := s.attempt(attempt)
	if err != nil || a.hasClosed(c.Domain) {
		return err
	}
	c.Promise, c.Ordinal = bytes.Clone(c.Promise), uint64(len(a.closed))+1
	return s.append(ctx, askRecord{Attempt: attempt, Kind: askClosed, Closed: c})
}

// Closed gives the FENCE_COMPLETED records of an attempt that goes on.
func (s *AskStore) Closed(attempt record.UUID) ([]fence.Completion, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, err := s.attempt(attempt)
	if err != nil {
		return nil, err
	}
	out := slices.Clone(a.closed)
	for i, c := range out {
		out[i].Promise = bytes.Clone(c.Promise)
	}
	return out, nil
}

// StoreTold syncs the launches that nodes told of and that the attempt does not have yet. They stay for every later
// attempt, also once this one is over.
func (s *AskStore) StoreTold(ctx context.Context, attempt record.UUID, launches []record.Launch) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, err := s.attempt(attempt)
	if err != nil {
		return err
	}
	var news []record.Launch
	for _, l := range launches {
		if !slices.Contains(a.told, l) && !slices.Contains(news, l) {
			news = append(news, l)
		}
	}
	for part := range slices.Chunk(news, maxAskTold) {
		if err := s.append(ctx, askRecord{Attempt: attempt, Kind: askTold, Told: part}); err != nil {
			return err
		}
	}
	return nil
}

// Prepare syncs a request before its first send. If the key has one already it has to be the same,
// byte for byte, and nothing is written: what is sent is what Load gives, never r.
func (s *AskStore) Prepare(ctx context.Context, r Request) error {
	if err := r.check(); err != nil {
		return err
	}
	r, err := r.own()
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	a, err := s.attempt(r.Key.Attempt)
	if err != nil {
		return err
	}
	if k := a.asks[r.Key]; k != nil {
		if k.request.digest() != r.digest() || k.request.Closure != r.Closure {
			return ErrOtherRequest
		}
		return nil
	}
	return s.append(ctx, askRecord{Attempt: r.Key.Attempt, Kind: askIntent, Step: r.Key.Code, Node: r.Key.Instance, Request: r})
}

// Load implements AskLog.
func (s *AskStore) Load(ctx context.Context, key transition.Key) (AskIntent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return AskIntent{}, err
	}
	a, err := s.attempt(key.Attempt)
	if err != nil {
		return AskIntent{}, err
	}
	k := a.asks[key]
	if k == nil {
		return AskIntent{}, fmt.Errorf("%w: step %d at node %v", ErrNoAsk, key.Code, key.Instance)
	}
	r, err := k.request.own()
	return AskIntent{Controller: a.found.Controller, Request: r, Members: slices.Clone(a.found.Members), FirstNotYet: k.notYet,
		Stored: Response{By: k.stored.By, Answer: bytes.Clone(k.stored.Answer)}, Gone: k.gone}, err
}

// Sync implements AskLog. It waits for the disk, not for ctx: the reply is known already. That a launch is gone is said again by each later reply, and is noted once.
func (s *AskStore) Sync(ctx context.Context, key transition.Key, n AskNote) error {
	n = n.copy()
	r := askRecord{Attempt: key.Attempt, Step: key.Code, Node: key.Instance}
	switch n.Action {
	case AskRepeat:
		r.Kind, r.At = askNotYet, n.FirstNotYet
	case AskAnswered:
		r.Kind, r.Response = askAnswer, n.Response
	case AskExclude:
		r.Kind = askGone
	case AskSuperseded, AskQuarantined, AskNeedsOperator:
		r.Kind = askEnd
		r.End = AskEnd{Step: key.Code, Node: key.Instance, Action: n.Action, Response: n.Response, Floor: n.Floor, Problem: askProblem(n.Problem), At: time.Now()}
	default:
		return fmt.Errorf("%w: action %d is not for the log", ErrInvalid, n.Action)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reply(ctx, r)
}

// End ends an attempt of this launch, or holds it for good, for a reason that is no reply to an ask.
func (s *AskStore) End(ctx context.Context, attempt record.UUID, action AskAction, problem string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.attempt(attempt); err != nil {
		return err
	}
	return s.append(ctx, askRecord{Attempt: attempt, Kind: askEnd, End: AskEnd{Action: action, Problem: askProblem(problem), At: time.Now()}})
}

// Highest implements AskLog, over the attempts of every launch.
func (s *AskStore) Highest(ctx context.Context, volumes []record.UUID) (RevisionFloor, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := errors.Join(ctx.Err(), s.usable()); err != nil {
		return RevisionFloor{}, err
	}
	var top RevisionFloor
	for _, id := range s.order() {
		a := s.attempts[id]
		if a.end != nil && a.end.Floor.Revision > top.Revision && slices.ContainsFunc(volumes, func(v record.UUID) bool { return slices.Contains(a.found.Members, v) }) {
			top = a.end.Floor
		}
	}
	return top, nil
}

func (s *AskStore) order() []record.UUID {
	return slices.SortedFunc(maps.Keys(s.attempts), func(a, b record.UUID) int { return bytes.Compare(a[:], b[:]) })
}

// AskedAttempt is what the log has of one attempt.
type AskedAttempt struct {
	Attempt  record.UUID
	Found    AskFound
	Reserved *AskReserved
	End      *AskEnd
	// Stops are the nodes that a D3 was meant for. Each may have it, also without an answer: a request is
	// synced before it is sent. Who has it stays stopped, whatever becomes of the attempt.
	Stops []record.UUID
	// Told are the launches under the authority that nodes told this attempt of, beside those of Found.
	Told []record.Launch
	// Restarted: it is of an earlier launch of this node, and goes no further.
	Restarted bool
}

// Finds is false for an attempt that only began: of Found it has the controller, the volumes and the predecessors.
func (a AskedAttempt) Finds() bool { return a.Found.Revision != 0 }

// Attempts lists every attempt in the log, by its ID. What it gives is not to be changed.
func (s *AskStore) Attempts() ([]AskedAttempt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.usable(); err != nil {
		return nil, err
	}
	return s.asked(), nil
}

func (s *AskStore) asked() (out []AskedAttempt) {
	for _, id := range s.order() {
		a := s.attempts[id]
		out = append(out, AskedAttempt{Attempt: id, Found: a.found, Reserved: a.reserved, End: a.end, Stops: slices.Clone(a.stops), Told: slices.Clone(a.told),
			Restarted: a.found.Controller != s.self})
	}
	return out
}
