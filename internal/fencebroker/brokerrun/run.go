// Package brokerrun is one run of the process of the fence broker (docs/spec/Takeover/11-broker-process.md): a command that a person gives
// on the host of the guests. It ends what is open, answers the asks that lie in a folder, each with the broker of that moment, and ends. It
// holds the lock of the store only while it has something to do, for no guest starts meanwhile; for a document it waits without the lock.
//
// It stops a guest only for a request for which there is an approval by a person, and only if the run was given the folder of those.
package brokerrun

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/brokerend"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/brokerfiles"
)

// ErrRefused: a run did not start, or it left something as it was.
var ErrRefused = errors.New("brokerrun: refused")

// pace is the time between two rounds, and between two looks for a document.
const pace = 10 * time.Second

// Host is the way to the guests.
type Host interface {
	fencebroker.Executor
	fencebroker.Looker
	// ArmLaunch has the host watch the process of a launch that runs, so that its end can be proven. Again is no error.
	ArmLaunch(ctx context.Context, c fencebroker.Call) error
}

// Run is one run. Every field but the last two is required.
type Run struct {
	Out io.Writer
	// Read, Open, Key, Synchronized, Clock and Plans are those of brokerend.Run.
	Read         func() (fencebroker.Reader, error)
	Open         func() (brokerend.Store, error)
	Key          func() (ed25519.PrivateKey, error)
	Synchronized func() error
	Clock        fencebroker.Clock
	Plans        []fencebroker.Plan

	Host      Host
	Kernel    func() (fencebroker.Kernel, error) // launchguard.ReadKernel
	Inventory fencebroker.Collateral             // of the run of the plan, read anew at each look
	Calls     string                             // the folder of the asks and the answers
	// Approval reads a file by its name from the folder of the approvals. Nil is a run that stops nothing.
	Approval func(name string) ([]byte, error)
	// Unproven names one operation, as broker-show prints it: its exit is recorded, and the operator says that its documents never come. The run
	// then lets it end UNKNOWN, 120 s after its start, unless they are there after all.
	Unproven string
}

// run is one that is under way.
type run struct {
	Run
	watch brokerend.Watch
	store fencebroker.Reader
	allow codec.Allowlist
	// fresh are the exits without a stored proof that this session began with, nil outside of one. The 120 s of each count from its start, so one
	// that comes later is left to the next session.
	fresh map[record.Hash]bool
	tried map[string]error // asks by their names that the broker could not answer, so this run leaves them
	wrong []error          // what the operator has to know at the end, beside what is left
	said  string           // the last wait
}

// sight is what there is to do.
type sight struct {
	brokerend.Sight
	now   []brokerfiles.Ask // can be answered in a session
	waits []error           // for a document, or for the end of an operation
	left  []error           // asks that this run does not answer, as things are now
}

func (v sight) work() bool { return len(v.now) > 0 || len(v.Can) > 0 }

// Do ends when there is nothing left that it can do. Nil means that nothing is open, each ask is answered, and none with an error or UNKNOWN.
func (r Run) Do(ctx context.Context) error {
	e := &run{Run: r, tried: map[string]error{}}
	e.watch = brokerend.Watch{Synchronized: r.Synchronized, Clock: r.Clock, Plans: r.Plans,
		Ready: func(o fencebroker.OpenOperation) bool { return e.ready(ctx, o) }}
	first := true
	for {
		s, err := r.Read()
		if err != nil {
			return e.end(refusal(err))
		}
		v, err := e.look(ctx, s)
		if err != nil {
			return e.end(err)
		}
		if first && r.Unproven != "" && !slices.ContainsFunc(v.Open, func(o fencebroker.OpenOperation) bool { return e.givenUp(o) && o.Exit && !o.Proof }) {
			return refusal(fmt.Errorf("no operation %s is open whose exit is recorded without a proof", r.Unproven))
		}
		first = false
		switch {
		case v.work():
			if err := e.session(ctx); err != nil {
				return e.end(err)
			}
			continue
		case len(v.waits) == 0:
			return e.rest(v)
		}
		if err := e.waiting(v); err != nil {
			return err
		}
		if err := e.Clock.Sleep(ctx, pace); err != nil {
			return e.end(errors.Join(append(v.waits, fmt.Errorf("ended while it waited: %w", err))...))
		}
	}
}

func refusal(err error) error { return fmt.Errorf("%w: %w", ErrRefused, err) }

func (e *run) end(err error) error { return errors.Join(append(e.wrong, err)...) }

// rest is the end of a run that can do nothing more.
func (e *run) rest(v sight) error {
	if why := append(slices.Clone(v.Stays), v.left...); len(why) > 0 {
		return e.end(refusal(errors.Join(why...)))
	}
	if len(e.wrong) > 0 {
		return e.end(nil)
	}
	return e.say("nothing is open, and nothing is asked")
}

func (e *run) say(format string, a ...any) error {
	_, err := fmt.Fprintf(e.Out, format+"\n", a...)
	return err
}

// waiting says for what, once.
func (e *run) waiting(v sight) error {
	text := errors.Join(v.waits...).Error()
	if text == e.said {
		return nil
	}
	e.said = text
	return e.say("waits, without the lock of the store, until these are there or this command is ended:\n%s", text)
}

// ready implements brokerend.Watch.Ready.
func (e *run) ready(ctx context.Context, o fencebroker.OpenOperation) bool {
	if e.fresh != nil && !e.fresh[o.Request] {
		return false
	}
	return e.givenUp(o) || e.documents(ctx, o.Asked()) == nil
}

func (e *run) givenUp(o fencebroker.OpenOperation) bool {
	return e.Unproven != "" && e.Unproven == hex.EncodeToString(o.Request[:8])
}

// documents says why the inventory or the approval does not answer for a request, as the broker would ask them.
func (e *run) documents(ctx context.Context, req codec.Request) error {
	i := slices.IndexFunc(e.allow.Targets, func(t codec.EnrolledTarget) bool { return t.VM == req.Target.VM })
	if i < 0 {
		return nil // the broker refuses it, and no document helps
	}
	if e.Approval == nil {
		return errNoApprovals
	}
	if _, err := e.Inventory.Roles(ctx, e.allow, e.allow.Targets[i], req); err != nil {
		return fmt.Errorf("inventory: %w", err)
	}
	_, err := Authorizer{Read: e.Approval, Store: e.store}.Authorize(ctx, req)
	return err
}

var errNoApprovals = errors.New("this run was given no folder of approvals, so it stops nothing")

// look is steps 1 to 3 without a wait: the clock, the store, the plans, and which asks have what they need.
func (e *run) look(ctx context.Context, s fencebroker.Reader) (v sight, err error) {
	raw, err := s.Get(fencebroker.AllowlistPath)
	if err != nil {
		return v, refusal(err)
	}
	if e.allow, err = codec.DecodeAllowlist(raw); err != nil {
		return v, refusal(err)
	}
	e.store = s
	if v.Sight, err = e.watch.Look(s); err != nil {
		return v, err
	}
	for _, o := range v.Waits {
		if e.Approval == nil {
			continue // it is in Stays
		}
		why := e.documents(ctx, o.Asked())
		if why == nil {
			why = errors.New("its documents are there now")
		}
		v.waits = append(v.waits, fmt.Errorf("%s operation %x of run %v, whose exit is recorded: %w", e.watch.Name(o.Target.VM), o.Request[:8], o.Run, why))
	}
	asks, unread, err := brokerfiles.Waiting(ctx, e.Calls)
	if err != nil {
		return v, refusal(err)
	}
	if unread != nil {
		v.left = append(v.left, unread)
	}
	for _, q := range asks {
		wait, never := error(nil), e.tried[q.Name]
		if never == nil {
			wait, never = e.needs(ctx, v.Sight, q)
		}
		switch {
		case never != nil:
			v.left = append(v.left, fmt.Errorf("%s is not answered: %w", q.Name, never))
		case wait != nil:
			v.waits = append(v.waits, fmt.Errorf("%s: %w", q.Name, wait))
		default:
			v.now = append(v.now, q)
		}
	}
	return v, ctx.Err()
}

// needs says what q waits for, or why this run never answers it. What a person can still bring leaves the ask where it is; what the broker
// or the host refuses is an answer, for the node then goes on in its own way.
func (e *run) needs(ctx context.Context, v brokerend.Sight, q brokerfiles.Ask) (wait, never error) {
	switch q.Kind {
	case brokerfiles.RecordedStop:
		s, err := codec.DecodeStopQuestion(q.Body)
		if err != nil {
			return nil, nil
		}
		if !e.planned(s.Run) {
			return nil, fmt.Errorf("the plans file has no run %v", s.Run)
		}
		return e.behind(v, func(o fencebroker.OpenOperation) bool { return o.Target.VM == s.Target.VM })
	case brokerfiles.Submit:
		return e.needsStop(ctx, v, q.Body)
	}
	return nil, nil
}

func (e *run) planned(run record.UUID) bool {
	return slices.ContainsFunc(e.Plans, func(p fencebroker.Plan) bool { return p.Run == run })
}

func (e *run) needsStop(ctx context.Context, v brokerend.Sight, raw []byte) (wait, never error) {
	settled, err := fencebroker.Settled(e.store, raw)
	if err != nil {
		return nil, err
	}
	req, bad := codec.DecodeRequest(raw, codec.Form1)
	if settled || bad != nil { // form 2 has no approval, and the Authorizer says so
		return nil, nil
	}
	if e.Approval == nil {
		return nil, errNoApprovals
	}
	if err := fencebroker.Planned(e.Plans, req); err != nil { // the broker would not even go on with it; what is open under it ends all the same
		return nil, fmt.Errorf("the plans file: %w", err)
	}
	d := record.Hash(sha256.Sum256(raw))
	if wait, never := e.behind(v, func(o fencebroker.OpenOperation) bool { return o.Request != d }); wait != nil || never != nil {
		return wait, never
	}
	own := func(o fencebroker.OpenOperation) bool { return o.Request == d }
	if slices.ContainsFunc(v.Open, own) && !slices.ContainsFunc(v.Can, own) {
		return e.behind(v, own)
	}
	return e.documents(ctx, req), nil
}

// behind is for an ask that has to wait until the operations that which names have ended.
func (e *run) behind(v brokerend.Sight, which func(fencebroker.OpenOperation) bool) (wait, never error) {
	for _, o := range v.Open {
		if !which(o) {
			continue
		}
		is := func(x fencebroker.OpenOperation) bool { return x.Request == o.Request }
		err := fmt.Errorf("operation %x is open", o.Request[:8])
		if !slices.ContainsFunc(v.Can, is) && (e.Approval == nil || !slices.ContainsFunc(v.Waits, is)) {
			return nil, fmt.Errorf("%w, and this run cannot end it", err)
		}
		wait = errors.Join(wait, err)
	}
	return wait, nil
}

// session holds the lock of the store: it looks once more, and then ends and answers in rounds until there is nothing to do or only a document
// is missing.
func (e *run) session(ctx context.Context) (retErr error) {
	s, err := e.Open()
	if err != nil {
		return refusal(err)
	}
	defer func() { e.fresh = nil; retErr = errors.Join(retErr, s.Close()) }()
	v, err := e.look(ctx, s) // it may have changed, and the clock too
	if err != nil || !v.work() {
		return err
	}
	b, err := e.broker(s)
	if err != nil {
		return err
	}
	e.fresh = map[record.Hash]bool{}
	for _, o := range v.Can {
		if o.Exit && !o.Proof {
			e.fresh[o.Request] = true
		}
	}
	for {
		if err := e.round(ctx, s, b, v); err != nil {
			return err
		}
		if v, err = e.look(ctx, s); err != nil || !v.work() {
			return err
		}
		if err := e.say("%d open and not over, %d not answered; every launch of the enrolled guests is refused meanwhile", len(v.Can), len(v.now)); err != nil {
			return err
		}
		if err := e.Clock.Sleep(ctx, pace); err != nil {
			return refusal(fmt.Errorf("stopped with %d open, the next run goes on: %w", len(v.Can), err))
		}
		// Not one round without a look before it: the clock or the store may have changed.
		if v, err = e.look(ctx, s); err != nil || !v.work() {
			return err
		}
	}
}

// broker makes the one broker of this session.
func (e *run) broker(s brokerend.Store) (*fencebroker.Broker, error) {
	kernel, err := e.Kernel()
	if err != nil {
		return nil, refusal(fmt.Errorf("the boot of this host: %w", err))
	}
	key, err := e.Key()
	if err != nil {
		return nil, refusal(err)
	}
	var boot record.UUID
	if _, err := rand.Read(boot[:]); err != nil {
		return nil, err
	}
	boot[6], boot[8] = boot[6]&0x0f|0x40, boot[8]&0x3f|0x80
	b, err := fencebroker.New(fencebroker.Config{Profile: fencebroker.ProfileNative, Store: s, Executor: e.Host, Collateral: e.Inventory,
		Authorizer: authorizerOf(e.Approval, s), Clock: e.Clock, Key: key, HostBoot: kernel.Boot, Boot: boot, Plans: e.Plans, Kernel: e.Kernel})
	if err != nil {
		return nil, refusal(err)
	}
	return b, nil
}

func authorizerOf(read func(string) ([]byte, error), s fencebroker.Reader) Authorizer {
	if read == nil {
		read = func(string) ([]byte, error) { return nil, errNoApprovals }
	}
	return Authorizer{Read: read, Store: s}
}
