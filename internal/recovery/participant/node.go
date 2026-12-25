package participant

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

var (
	// ErrOtherRequest: the key was answered for another request, or the
	// attempt names another promise for the same predecessor.
	ErrOtherRequest = errors.New("participant: another request under an answered key")
	// ErrOtherLaunch: the request is for another launch of this node, which
	// left no answer. That launch needs its own exclusion.
	ErrOtherLaunch = errors.New("participant: request for another launch")
	// ErrUncertain: a write of this launch ended without a result, so nobody in it can say what
	// is on the disk. A Ledger and a fence.Flusher tell it, and only the next launch can know more.
	ErrUncertain = errors.New("participant: a write of this launch has an uncertain end")
	// ErrBusy: another request is being answered. Nothing was looked at.
	ErrBusy = errors.New("participant: at another request")
	// ErrUnknownPredecessor is UNKNOWN_PREDECESSOR: nothing was stopped.
	ErrUnknownPredecessor = errors.New("participant: unknown predecessor authority")
	// ErrPromiseGone: the node answered CLOSED(P) or that it keeps P, and P is
	// not on its disk. The answer is not given again, and the attempt gets no
	// other one: a part of the control root was lost or put back.
	ErrPromiseGone = errors.New("participant: a stored answer without its promise")
)

// Ledger is what the node holds in RAM and in its own stream under one
// predecessor. Preserve and Last come after the rights stopped and their
// admitted work ended.
type Ledger interface {
	// MaxPending is the most frames that Preserve can ever name, a limit of
	// the ledger and not what is pending now. It is asked before the rights
	// stop.
	MaxPending() int
	// Preserve syncs the pending grant and acceptance frames, names them and
	// says what the RAM was; without frames that is RAMEmpty or RAMLost. A repeat
	// names the same frames again: the answer to the first call may not have
	// been stored.
	Preserve(context.Context) ([]record.NormalRef, RAM, error)
	// Last is one durable frame of the node under the predecessor with HasLast: the
	// last of one of its journals. It proves that this frame is there. It is no
	// frontier and no upper bound, for no journal: another can have later frames.
	// Nil with NoLast means that no journal in its place has or had a frame, which
	// proves no absence. What the node has comes from S1.
	Last(context.Context) (*record.NormalRef, LastState, error)
}

// Promises is the promise store that the rights use too (promise.Store).
type Promises interface {
	// Closed is nil only while the floor lets the authority act.
	Closed(record.NormalAuthority) error
	Floor(promise.Lineage) (promise.Floor, error)
	// Holds tells whether exactly this promise is on disk.
	Holds(context.Context, promise.Lineage, []byte) (bool, error)
}

// Closure is one predecessor authority that this node is admitted to, with
// every right that this launch holds under it.
type Closure struct {
	Authority record.NormalAuthority
	Rights    []*fence.Participant
	Ledger    Ledger
}

// Config binds a Node to its launch, its store and its closures.
type Config struct {
	Self     record.Launch
	Store    *Store
	Promises Promises
	// Revision is the registry revision that this node has now. No promise above it is kept.
	Revision func() uint64
	Closures []Closure
}

// Node answers the steps D3, D4, C1 and C2 for one launch. Only its Door asks it.
type Node struct {
	self     record.Launch
	store    *Store
	promises Promises
	revision func() uint64
	closures map[record.Hash]Closure
}

// newNode checks that each closure has exactly the rights that its authority
// gives this launch, and stops those of every predecessor that a stored answer
// names or that the promise floor closes: a gate that was closed stays closed
// after a restart. So it must be called before the first right admits
// anything. While a startup floor is not complete, Admit itself refuses.
//
// An answer to D3 or D4 that cannot be read names no predecessor, and without a
// promise its gates are open again. What protects then is not in this package: a
// restarted node serves nothing until a transition, and the controller closes
// the rights of the later launch too before C4 is complete.
func newNode(cfg Config) (*Node, error) {
	if !validLaunch(cfg.Self) || cfg.Store == nil || cfg.Promises == nil || cfg.Revision == nil || cfg.Store.node != cfg.Self.Node || len(cfg.Closures) == 0 {
		return nil, fmt.Errorf("%w: node configuration", ErrInvalid)
	}
	n := &Node{self: cfg.Self, store: cfg.Store, promises: cfg.Promises, revision: cfg.Revision, closures: map[record.Hash]Closure{}}
	for _, c := range cfg.Closures {
		h, err := record.NormalAuthorityHash(c.Authority)
		if err != nil || c.Authority.Cluster != cfg.Store.cluster || c.Ledger == nil || n.closures[h].Ledger != nil {
			return nil, fmt.Errorf("%w: closure", ErrInvalid)
		}
		c.Rights = slices.Clone(c.Rights)
		slices.SortFunc(c.Rights, func(a, b *fence.Participant) int { return cmp.Compare(a.Domain().Kind, b.Domain().Kind) })
		same := func(k fence.Key, r *fence.Participant) bool { return r.Domain() == fence.Domain{Key: k} }
		if want := Rights(c.Authority, h, cfg.Self); len(want) == 0 || !slices.EqualFunc(want, c.Rights, same) {
			return nil, fmt.Errorf("%w: rights are not those of the authority: %v", ErrInvalid, want)
		}
		n.closures[h] = c
		if err := cfg.Promises.Closed(c.Authority); err != nil && !errors.Is(err, promise.ErrIncomplete) {
			c.stop()
		}
	}
	n.store.all(func(a Answer) {
		for _, r := range a.Results {
			n.closures[r.Predecessor].stop()
		}
	})
	return n, nil
}

// Rights lists what an authority gives a launch, by kind. A later launch of
// the sequencer or the owner partner has the choice right of its node only.
func Rights(a record.NormalAuthority, h record.Hash, l record.Launch) []fence.Key {
	var out []fence.Key
	add := func(k fence.Kind) { out = append(out, fence.Key{Kind: k, Launch: l, Predecessor: h}) }
	if a.Sequencer == l {
		add(fence.SequencerGate)
	}
	if slices.Contains(a.Admitted, l.Node) {
		add(fence.OriginChoice)
	}
	if a.OwnerPartner == l {
		add(fence.PartnerMemory)
	}
	return out
}

func (c Closure) stop() {
	for _, r := range c.Rights {
		r.Stop()
	}
}

// handle is Door.Ask behind the door. may has the last word before the first effect: it is asked
// with the closures of this node, which have every predecessor of the request. The door lets one in at a time.
func (n *Node) handle(ctx context.Context, r Request, may func(context.Context, map[record.Hash]Closure) error) (Response, error) {
	raw, err := n.answer(ctx, r, may)
	if err != nil {
		return Response{}, err
	}
	return Response{By: n.self, Answer: raw}, nil
}

func (n *Node) answer(ctx context.Context, r Request, may func(context.Context, map[record.Hash]Closure) error) ([]byte, error) {
	if err := r.check(); err != nil {
		return nil, err
	}
	if r.Cluster != n.store.cluster || r.Key.Instance != n.self.Node {
		return nil, fmt.Errorf("%w: request for another node", ErrInvalid)
	}
	if err := n.store.open(r.Key.Attempt); err != nil {
		return nil, err
	}
	s, answered := n.store.get(r.Key)
	if answered && s.answer.Request != r.digest() {
		return nil, ErrOtherRequest
	}
	for _, c := range r.Closes { // the promises are looked for by the authorities that this node knows
		if answered && n.closures[c.Predecessor].Ledger == nil {
			return nil, fmt.Errorf("%w: %x", ErrUnknownPredecessor, c.Predecessor[:8])
		}
	}
	if err := n.promisesHeld(ctx, r.Key); err != nil {
		return nil, err
	}
	if answered {
		return s.raw, nil
	}
	if err := n.admissible(r); err != nil {
		return nil, err
	}
	if err := may(ctx, n.closures); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil { // nothing begins after the end of its ask (C67)
		return nil, fmt.Errorf("%w: %w", errOver, err)
	}
	n.store.stopping(r)
	for _, c := range r.Closes {
		n.closures[c.Predecessor].stop() // all of them before the first effect
	}
	a := Answer{Cluster: r.Cluster, Key: r.Key, Launch: n.self, Request: r.digest()}
	for _, c := range r.Closes {
		res := Result{Predecessor: c.Predecessor, Promise: c.Promise, Outcome: Done}
		if err := n.apply(ctx, r.Key.Code, &res); err != nil {
			return nil, n.withKept(r, err)
		}
		a.Results = append(a.Results, res)
	}
	return n.store.put(ctx, a)
}

// promisesHeld checks every promise that this node said it keeps for an
// attempt, for each volume.
func (n *Node) promisesHeld(ctx context.Context, k transition.Key) error {
	for _, k.Code = range []uint16{StepPromise, StepRights} {
		s, _ := n.store.get(k)
		for _, res := range s.answer.Results {
			if res.Outcome != Done {
				continue
			}
			c := n.closures[res.Predecessor]
			if c.Ledger == nil {
				return fmt.Errorf("%w: %x", ErrUnknownPredecessor, res.Predecessor[:8])
			}
			for _, v := range c.Authority.Volumes {
				held, err := n.promises.Holds(ctx, promise.Lineage{Cluster: c.Authority.Cluster, Generation: c.Authority.RecoveryGeneration, Volume: v.Volume}, res.Promise)
				if err != nil {
					return fmt.Errorf("promise of volume %s: %w", v.Volume, err)
				}
				if !held {
					return fmt.Errorf("%w: volume %s", ErrPromiseGone, v.Volume)
				}
			}
		}
	}
	return nil
}

// admissible refuses a new request before it has any effect.
func (n *Node) admissible(r Request) error {
	if r.To != n.self {
		return ErrOtherLaunch
	}
	volumes := map[record.UUID]bool{}
	for _, c := range r.Closes {
		known := n.closures[c.Predecessor]
		if known.Ledger == nil {
			return fmt.Errorf("%w: %x", ErrUnknownPredecessor, c.Predecessor[:8])
		}
		for _, v := range known.Authority.Volumes {
			if volumes[v.Volume] {
				return &Refusal{Reason: ReasonSharedVolume, Predecessor: c.Predecessor}
			}
			volumes[v.Volume] = true
		}
	}
	if hasPromise(r.Key.Code) { // C1 and C2 of one attempt carry the same bytes
		other := r.Key
		other.Code = StepPromise + StepRights - r.Key.Code
		s, _ := n.store.get(other)
		for _, res := range s.answer.Results {
			if slices.ContainsFunc(r.Closes, func(c Close) bool {
				return c.Predecessor == res.Predecessor && !bytes.Equal(c.Promise, res.Promise)
			}) {
				return ErrOtherRequest
			}
		}
	}
	if err := n.fits(r); err != nil {
		return err
	}
	if err := n.store.writable(); err != nil {
		return err
	}
	return n.notAhead(r)
}

// apply runs one step for one predecessor, whose rights are stopped.
func (n *Node) apply(ctx context.Context, step uint16, res *Result) error {
	c := n.closures[res.Predecessor]
	if step == StepPreserve {
		return n.preserve(ctx, c, res)
	}
	if !hasPromise(step) {
		return nil // D3: the rights are stopped
	}
	p, err := record.DecodeTransitionPromise(res.Promise)
	if err != nil {
		return err
	}
	if err := keepPromise(ctx, c, p, res); err != nil || step == StepPromise || res.Outcome != Done {
		return err
	}
	return closeRights(ctx, c, p, res)
}

// keepPromise makes the promise durable for every volume of the predecessor.
// Both C1 and C2 begin with it, so they refuse in the same words.
func keepPromise(ctx context.Context, c Closure, p record.TransitionPromise, res *Result) error {
	pr, err := c.Rights[0].Promise(ctx, p)
	if err != nil {
		return refusedBy(res.Predecessor, err)
	}
	never := &Refusal{Predecessor: res.Predecessor, Epoch: pr.Epoch, Term: pr.Term}
	switch pr.Outcome {
	case promise.Accepted, promise.Duplicate:
		return nil
	case promise.Superseded:
		res.Outcome, res.Epoch, res.Term = Superseded, pr.Epoch, pr.Term
		return nil
	case promise.Conflict:
		res.Outcome, res.Existing = Conflict, pr.Existing
		return nil
	case promise.WaitingCoordination:
		return fmt.Errorf("%w: %v", ErrNotYet, pr.Outcome)
	case promise.LowRevision:
		never.Reason = ReasonRevision
	case promise.NeedsOperator:
		never.Reason = ReasonExhausted
	default:
		return fmt.Errorf("promise store: %v", pr.Outcome)
	}
	return never
}

func (n *Node) preserve(ctx context.Context, c Closure, res *Result) error {
	for _, r := range c.Rights {
		if err := r.Drain(ctx); err != nil {
			return err
		}
	}
	frames, ram, err := c.Ledger.Preserve(ctx)
	if err != nil {
		return fmt.Errorf("preserve RAM: %w", err)
	}
	// The RAM of the launch that was sequencer or owner partner went with it,
	// whatever the ledger of a later launch says.
	for _, l := range []record.Launch{c.Authority.Sequencer, c.Authority.OwnerPartner} {
		if l.Node == n.self.Node && l != n.self {
			ram = RAMLost
		}
	}
	res.Frames, res.RAM = slices.Clone(frames), ram
	slices.SortFunc(res.Frames, compareRefs)
	res.Frames = slices.Compact(res.Frames)
	return nil
}

// closeRights closes every right under the promise that is kept. If the floor
// rose meanwhile, its refusal is the answer for all of them.
func closeRights(ctx context.Context, c Closure, p record.TransitionPromise, res *Result) error {
	for _, r := range c.Rights {
		reply, err := r.Close(ctx, p)
		if err != nil {
			return err
		}
		if reply.Answer != fence.AnswerClosed {
			res.Rights = nil
			if err := keepPromise(ctx, c, p, res); err != nil || res.Outcome != Done {
				return err
			}
			return fmt.Errorf("participant: %s answered %d under a kept promise", r.Domain().Key, reply.Answer)
		}
		res.Rights = append(res.Rights, Right{r.Domain().Kind, reply.Frontier})
	}
	last, state, err := c.Ledger.Last(ctx)
	if err != nil {
		return fmt.Errorf("last frame: %w", err)
	}
	res.Last, res.LastState = last, state
	return nil
}
