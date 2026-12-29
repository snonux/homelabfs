package participant

// The asking side of T6, step 7 (Takeover, parts 12 and 13). Only the
// controller can supply the synced request and its whole D2 inventory.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// AskIntent is read back from the controller log. Request includes the
// exact promise bytes. Members includes every volume reserved at D2, even
// those the particular participant does not serve. Stored, when present,
// is the first checked answer, including the launch that handed it on.
type AskIntent struct {
	Controller  record.Launch
	Request     Request
	Members     []record.UUID
	FirstNotYet time.Time
	Stored      Response
	Gone        bool // the launch in Request.To was told to be over (AskExclude)
}

// RevisionFloor is the highest Kept seen for these volumes and who told it.
type RevisionFloor struct {
	Node     record.UUID
	Revision uint64
}

// AskLog is the sync boundary of the controller. AskStore is the one on a disk.
// Load refuses a stopped attempt and returns only a synced intent. It
// binds Request and the complete ordered Members to the D2 record. Sync
// commits the first NOT_YET once and the first answer once. It must refuse
// to replace either, stop the entire attempt on a terminal refusal,
// supersession or conflict, and raise the floor for all D2 members in
// that same commit. A failed sync grants nothing. Highest reads the maximum
// across earlier attempts on any of the supplied volumes. An uncertain
// write must block Load and Highest until the log has been reread.
type AskLog interface {
	Load(context.Context, transition.Key) (AskIntent, error)
	Sync(context.Context, transition.Key, AskNote) error
	Highest(context.Context, []record.UUID) (RevisionFloor, error)
}

// AskAction is the next move of the controller. Only AskAnswered gives it
// a successful step. AskExclude leaves the old launch to C3.
type AskAction uint8

const (
	AskRepeat AskAction = iota + 1
	AskAnswered
	AskExclude
	AskSuperseded
	AskQuarantined
	AskNeedsOperator
	AskLeave // the attempt belongs to another node
)

// AskReservedElse is the problem of an AskSuperseded for which etcd names another attempt.
const AskReservedElse = "another attempt reserved the volume"

// AskNote describes the reply, if any. Refusal is for display only.
// The controller acts on Action, never on a raw reason number or Detail.
type AskNote struct {
	Action      AskAction
	Response    Response
	Refusal     *record.StepRefusal
	Floor       RevisionFloor
	FirstNotYet time.Time
	Problem     string
}

// AskConfig binds an asker to one launch. Dial returns a new takeover
// session with its greeting. AskSelf is normalnode.Node.AskSelf. Waiting
// can publish the latest wait, including loss of a session, in status.
type AskConfig struct {
	Cluster  record.UUID
	Self     record.Launch
	Revision uint64
	Log      AskLog
	Attempts Attempts
	Dial     func(context.Context, record.UUID) (Ends, Carrier, error)
	AskSelf  func(context.Context, Request) (Response, error)
	Timeout  time.Duration // transport read timeout
	Waiting  func(transition.Key, AskNote)
}

// Asker serializes asks of this controller. There is no queue and no
// background work. The controller must not advance a step on any error.
type Asker struct {
	cfg     AskConfig
	mu      sync.Mutex
	stopped error // an observed decision could not be made durable
}

// NewAsker starts nothing. A missing route is refused when it is needed.
func NewAsker(cfg AskConfig) (*Asker, error) {
	if !cfg.Cluster.Valid() || !validLaunch(cfg.Self) || cfg.Revision == 0 || cfg.Timeout <= 0 ||
		cfg.Log == nil || cfg.Attempts == nil || cfg.Dial == nil && cfg.AskSelf == nil {
		return nil, fmt.Errorf("%w: incomplete asker configuration", ErrInvalid)
	}
	return &Asker{cfg: cfg}, nil
}

// ErrAskerStopped: a reply was not made durable, for whatever reason. Only a new Asker goes on, after the
// log was reread. It is never a wait, also if the reason is a deadline.
var ErrAskerStopped = errors.New("participant: asker stopped after log failure")

// ErrRegistryBehind prevents a second round at the same registry revision.
var ErrRegistryBehind = errors.New("participant: registry behind kept revision")

// BeforeReserve checks the proposed closure before D2. Ask checks it again.
func (a *Asker) BeforeReserve(ctx context.Context, members []record.UUID) error {
	return a.Reserve(ctx, members, func(context.Context) error { return nil })
}

// Reserve is BeforeReserve and then reserve, with no ask between or beside the two: the reply to
// one could name a registry revision that forbids the reservation.
func (a *Asker) Reserve(ctx context.Context, members []record.UUID, reserve func(context.Context) error) error {
	if !a.mu.TryLock() {
		return ErrBusy
	}
	defer a.mu.Unlock()
	if a.stopped != nil {
		return a.stopped
	}
	if err := a.checkFloor(ctx, members); err != nil {
		return err
	}
	return reserve(ctx)
}

func (a *Asker) checkFloor(ctx context.Context, members []record.UUID) error {
	if len(members) == 0 {
		return fmt.Errorf("%w: no volumes", ErrInvalid)
	}
	for i, v := range members {
		if !v.Valid() || i > 0 && bytes.Compare(members[i-1][:], v[:]) >= 0 {
			return fmt.Errorf("%w: invalid or unordered volumes", ErrInvalid)
		}
	}
	f, err := a.cfg.Log.Highest(ctx, slices.Clone(members))
	if err != nil {
		return err
	}
	if f.Node.Valid() != (f.Revision > 0) {
		return corrupt("registry floor")
	}
	if a.cfg.Revision < f.Revision {
		return fmt.Errorf("%w: NEEDS_OPERATOR(registry-revision:%v:%d)", ErrRegistryBehind, f.Node, f.Revision)
	}
	return ctx.Err()
}

// Ask follows a stored step until it has a checked disposition or ctx ends.
// Another launch cannot resume an attempt, even on the same node.
func (a *Asker) Ask(ctx context.Context, k transition.Key) (AskNote, error) {
	if !a.mu.TryLock() {
		return AskNote{}, ErrBusy
	}
	defer a.mu.Unlock()
	if a.stopped != nil {
		return AskNote{}, a.stopped
	}
	p, err := a.cfg.Log.Load(ctx, k)
	if err != nil {
		return AskNote{}, err
	}
	r := p.Request
	if p.Controller != a.cfg.Self || r.Cluster != a.cfg.Cluster || r.Key != k || !r.Closure.Valid() {
		return AskNote{}, fmt.Errorf("%w: another controller or request", ErrInvalid)
	}
	if err := r.check(); err != nil {
		return AskNote{}, err
	}
	if p.Request, err = r.own(); err != nil {
		return AskNote{}, err
	}
	p.Members = slices.Clone(p.Members)
	if err := a.checkFloor(ctx, p.Members); err != nil {
		return AskNote{}, err
	}
	if n, ok, err := p.settled(); ok || err != nil {
		return n, err
	}
	if (r.To.Node == a.cfg.Self.Node && a.cfg.AskSelf == nil) || (r.To.Node != a.cfg.Self.Node && a.cfg.Dial == nil) {
		return AskNote{}, fmt.Errorf("%w: no route to participant", ErrInvalid)
	}
	return a.repeat(ctx, p)
}

// settled is what an earlier Ask came to, if that is in the log. A launch that is gone would say
// the same again.
func (p AskIntent) settled() (n AskNote, ok bool, err error) {
	switch {
	case p.Stored.Answer != nil || p.Stored.By != (record.Launch{}):
		if n, err = answerNote(p.Request, p.Stored); err != nil {
			return AskNote{}, false, err
		}
	case p.Gone:
		n = AskNote{Action: AskExclude, Problem: "the launch is over"}
	default:
		return AskNote{}, false, nil
	}
	n.FirstNotYet = p.FirstNotYet
	return n, true, nil
}

func (a *Asker) repeat(ctx context.Context, p AskIntent) (AskNote, error) {
	k := p.Request.Key
	for pause := time.Second; ctx.Err() == nil; pause = min(2*pause, 30*time.Second) {
		n, err := a.once(ctx, p)
		if err != nil {
			return AskNote{}, err
		}
		n.FirstNotYet = p.FirstNotYet
		if n.Action == AskLeave {
			return n, nil
		}
		first := n.Action == AskRepeat && n.Refusal != nil && n.Refusal.Verdict == record.StepNotYet && p.FirstNotYet.IsZero()
		if first {
			p.FirstNotYet = time.Now()
			n.FirstNotYet = p.FirstNotYet
		}
		if first || n.Action != AskRepeat {
			if err := a.save(ctx, k, n); err != nil {
				return AskNote{}, err
			}
		}
		if ctx.Err() != nil {
			return AskNote{}, ctx.Err()
		}
		if n.Action != AskRepeat {
			return n, nil
		}
		if a.cfg.Waiting != nil {
			a.cfg.Waiting(k, n.copy())
		}
		select {
		case <-ctx.Done():
			return AskNote{}, ctx.Err()
		case <-time.After(retryDelay(pause)):
		}
	}
	return AskNote{}, ctx.Err()
}

// A caller can leave as the session closes, after a reply was checked.
// Its cancellation cannot undo a conflict or lower the revision we know.
// Finish this one log write under a separate deadline. Even a definite
// failure leaves the log behind our knowledge, so retire this Asker.
func (a *Asker) save(ctx context.Context, k transition.Key, n AskNote) error {
	write, cancel := context.WithTimeout(context.WithoutCancel(ctx), a.cfg.Timeout)
	defer cancel()
	if err := a.cfg.Log.Sync(write, k, n.copy()); err != nil {
		a.stopped = fmt.Errorf("%w: %w", ErrAskerStopped, err)
	}
	return a.stopped
}

func (n AskNote) copy() AskNote {
	n.Response.Answer = bytes.Clone(n.Response.Answer)
	if n.Refusal != nil {
		r := *n.Refusal
		n.Refusal = &r
	}
	return n
}

// Leave room for jitter at the ceiling too, without exceeding 30 seconds.
func retryDelay(base time.Duration) time.Duration {
	if base == 30*time.Second {
		base = 27 * time.Second
	}
	return base + rand.N(base/10)
}
