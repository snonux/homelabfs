package csihost

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"runtime/debug"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/nfsfront"
)

// Gate is the view's claim source, unknown (JUKEBOX) until the Backend decides.
// The front end needs it before there is a Backend.
type Gate struct{ state atomic.Int32 }

// ClaimState implements nfsfront.ClaimSource.
func (g *Gate) ClaimState() nfsfront.ClaimState { return nfsfront.ClaimState(g.state.Load()) }

func (g *Gate) set(s nfsfront.ClaimState) { g.state.Store(int32(s)) }

// Health is the filesystem service's own state.
type Health int

// Health values.
const (
	Recovering Health = iota // also anything unknown
	Serving
	Blocked // for good
)

// Config binds a Backend to one view. Everything but Launches with Boots, and Log,
// is required.
type Config struct {
	Volume csirecord.ID
	View   string
	// ReadOnly says that the view's front end refuses every mutation. The caller takes it
	// from that front end, not from what the front end was asked to be. A refuse-all server
	// has no view, so there it is the configuration's.
	ReadOnly bool
	Worker   string // must be the worker of Records
	// Closure names the installed closure authority (csirecord.Authority).
	Closure string
	Records *csirecord.Store
	Claims  csirecord.ClaimStore // the one Records uses
	// Gate and Authority are those of the view's front end. The Backend alone
	// grants the authority; the daemon revokes it when it stops.
	Gate      *Gate
	Authority *nfsfront.Authority
	// Drop gives up the front end's service references after a stage's end.
	Drop       func(context.Context) error
	Export     netip.AddrPort
	RootFileID uint64
	Health     func() Health
	// RefuseAll says that the export is a refuse-all server (task 7c5). The Backend
	// then only reports and ends what is recorded: it grants nothing, and refuses every
	// Stage and Publish. Health Serving means that this server listens. Drop must fail
	// while it does not, because something else may then serve the volume.
	RefuseAll bool
	// Stop is how the server stopped before this lifetime.
	Stop csihostapi.Stop
	// Launches observes the guest's VM process. Without it no reboot is ever
	// seen, and a stage of an earlier guest boot blocks until an operator acts.
	Launches Launches
	// Boots keeps which boot ran in which launch. Launches needs it.
	Boots *Boots
	// Retry is the time between two looks at what is not settled yet.
	Retry time.Duration
	Log   *slog.Logger
	// Refusing, if set, is told why just before the Backend refuses for a reason that the
	// next daemon may not know (task mc5): the claim is another's, which is told before the
	// mark is written; the record store failed; a call panicked. It can be called more than
	// once, must return soon, and must not call the Backend.
	Refusing func(reason string)
}

// Backend implements csihostapi.Backend for one view.
//
// One step runs at a time; a call that finds another running gets
// csirecord.ErrBusy. So no Stage runs across an authority transition.
//
// Requests can arrive late, in any order. So a Stage or Publish that answers what
// is recorded already moves the authority before it answers, and every end of a
// stage moves it too: an Unstage, Unpublish or Stage that was sent before is then
// stale (csihostapi.Backend).
type Backend struct {
	c    Config
	turn chan struct{}
	// lost is the stage, complete or ending, whose claim was seen to be another's. It is never
	// readopted, whatever the claim says later. What outlives the daemon is the mark in
	// its record (csirecord.Store.Refuse); lost holds also while that cannot be written.
	// Only a step sets it.
	lost atomic.Uint64
	// notClosed is why the last revocation failed, or nothing. Only a step uses it.
	notClosed string
	// proving is taken while one Stage proves its guest, outside a step.
	proving chan struct{}

	mu sync.Mutex
	// guestRefused is why the guest of the last Stage was not proved, or nothing.
	guestRefused string
	// installed is the authority that the export has now or, while it does not
	// serve, will have next. Its epoch is above every one that was granted or
	// reported by Status before and is over.
	installed csirecord.Authority
	adopted   bool // the record, or its absence, was checked under installed
	failed    bool // the record store failed
	broken    bool // a call panicked
}

var _ csihostapi.Backend = (*Backend)(nil)

// New checks c. It reads no claim and grants nothing; Run does.
func New(c Config) (*Backend, error) {
	if c.Records == nil || c.Claims == nil || c.Gate == nil || c.Authority == nil || c.Drop == nil || c.Health == nil || c.RootFileID == 0 || c.Retry <= 0 || c.Launches != nil && c.Boots == nil {
		return nil, errors.New("csihost: incomplete configuration")
	}
	if c.Records.Worker() != c.Worker {
		return nil, fmt.Errorf("csihost: the records are of worker %q, not %q", c.Records.Worker(), c.Worker)
	}
	for _, s := range c.Records.Stages() {
		if s.Volume != c.Volume || s.View != c.View {
			// Serving on would leave that stage without an export.
			return nil, fmt.Errorf("csihost: the records hold a stage of %s/%s, which this daemon does not serve", s.Volume, s.View)
		}
		if s.ReadOnly != c.ReadOnly {
			// The guest has it mounted as what it was: served as a writer's, a mount that
			// promised read-only could write; served read-only, a writer would lose its data.
			return nil, fmt.Errorf("csihost: the view is configured with read-only %t, but its recorded stage %d has read-only %t; unstage it before that changes", c.ReadOnly, s.Generation, s.ReadOnly)
		}
	}
	if c.Log == nil {
		c.Log = slog.New(slog.DiscardHandler)
	}
	b := &Backend{c: c, turn: make(chan struct{}, 1), proving: make(chan struct{}, 1),
		installed: csirecord.Authority{Incarnation: c.Records.Incarnation(), Epoch: 1, Closure: c.Closure}}
	if err := b.installed.Check(); err != nil {
		return nil, err
	}
	return b, nil
}

// errBroken answers every call after a panic.
var errBroken = errors.New("csihost: an earlier call panicked; restart the daemon")

// contain turns a panic into an error and stops all later publication. The
// export keeps the state it has: a served mount goes on, and nothing is granted
// or released any more. Ending the daemon instead would stop the data path of
// running pods, again on every retry of the same request.
func (b *Backend) contain(err *error) {
	p := recover()
	if p == nil {
		return
	}
	b.refusing("a panic in the CSI part")
	b.mu.Lock()
	b.broken = true
	b.mu.Unlock()
	b.c.Log.Error("CSI publication panicked and is stopped until a restart", "panic", fmt.Sprint(p), "stack", string(debug.Stack()))
	*err = errBroken
}

// refusing tells Config.Refusing.
func (b *Backend) refusing(reason string) {
	if f := b.c.Refusing; f != nil {
		f(reason)
	}
}

// claimLost is the reason for Config.Refusing.
const claimLost = "the claim is another's"

// step runs f alone.
func (b *Backend) step(f func() error) (err error) {
	select {
	case b.turn <- struct{}{}:
	default:
		return csirecord.ErrBusy
	}
	defer func() { <-b.turn }()
	defer b.contain(&err)
	if _, _, _, broken := b.view(); broken {
		return errBroken
	}
	err = f()
	b.noteFailed(err)
	return err
}

// noteFailed remembers that the record store failed, if err says so.
func (b *Backend) noteFailed(err error) {
	if errors.Is(err, csirecord.ErrFailed) {
		b.refusing("the CSI record store failed")
		b.mu.Lock()
		b.failed = true
		b.mu.Unlock()
	}
}

func (b *Backend) view() (installed csirecord.Authority, adopted, failed, broken bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.installed, b.adopted, b.failed, b.broken
}

// next ends the installed authority, if it was adopted, and moves installed above
// it and above every epoch the front end ever had. An adopted one can be in a
// request that is still on its way, also if it was never granted.
func (b *Backend) next(adopted bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.adopted {
		b.installed.Epoch++
	}
	if last, _ := b.c.Authority.Serving(); b.installed.Epoch <= last {
		b.installed.Epoch = last + 1
	}
	b.adopted = adopted
}

func (b *Backend) current() (csirecord.Stage, bool) { return b.c.Records.Current(b.c.Volume) }

// reason says why the view is not ServingReady, or nothing.
func (b *Backend) reason() csihostapi.Reason {
	if b.c.RefuseAll {
		return csihostapi.ReasonNotReady
	}
	_, adopted, failed, broken := b.view()
	switch h := b.c.Health(); {
	case h == Blocked:
		return csihostapi.ReasonBlocked
	case h != Serving:
		return csihostapi.ReasonRecovering
	case failed || broken || b.c.Authority.ListenerLost():
		return csihostapi.ReasonNotReady
	case !adopted:
		return csihostapi.ReasonUnverified
	}
	return ""
}

// ready refuses a Stage or Publish without ServingReady.
func (b *Backend) ready() error {
	switch r := b.reason(); r {
	case "":
		return nil
	case csihostapi.ReasonBlocked:
		return &csihostapi.Error{Code: csihostapi.CodeRefused, Reason: string(r)}
	default:
		return &csihostapi.Error{Code: csihostapi.CodeUnavailable, Reason: string(r)}
	}
}

// revoke is the revocation of a guest's own Unstage.
func (b *Backend) revoke(ctx context.Context) error { return b.revokeWith(ctx, b.c.Authority.Revoke) }

// revokeAll is the revocation after the guest's process ended, or when an operator ends
// a refused stage. The guest proved no umount, so what it sent before can still wait on a connection that carried no call
// yet, or in the accept queue, and must not be served under the next boot's stage.
func (b *Backend) revokeAll(ctx context.Context) error {
	return b.revokeWith(ctx, b.c.Authority.RevokeAll)
}

func (b *Backend) revokeWith(ctx context.Context, revoke func(context.Context) error) error {
	b.c.Gate.set(nfsfront.ClaimRefused)
	err := revoke(ctx)
	text := ""
	if err != nil {
		text = err.Error()
	}
	if text != b.notClosed && text != "" { // it is tried again every Config.Retry
		b.c.Log.Warn("the export is not closed", "volume", b.c.Volume.String(), "listener_lost", b.c.Authority.ListenerLost(), "error", text)
	}
	b.notClosed = text
	if err != nil {
		return &csihostapi.Error{Code: csihostapi.CodeUnavailable, Reason: "export-not-closed"}
	}
	if err := b.c.Drop(context.WithoutCancel(ctx)); err != nil {
		return &csihostapi.Error{Code: csihostapi.CodeUnavailable, Reason: "export-not-closed"}
	}
	return nil
}

// serve opens the export for the current stage, whose claim was just checked.
func (b *Backend) serve() error {
	b.c.Gate.set(nfsfront.ClaimCurrent) // before the grant (ClaimSource)
	if _, serving := b.c.Authority.Serving(); serving {
		return nil
	}
	installed, _, _, _ := b.view()
	if err := b.c.Authority.Grant(installed.Epoch); err != nil {
		b.c.Gate.set(nfsfront.ClaimUnknown)
		b.next(false)
		return &csihostapi.Error{Code: csihostapi.CodeUnavailable, Reason: "export-not-closed"}
	}
	return nil
}

// doubt acts on an answer about the claim of a stage that was complete. nil and an
// unreachable claim store leave the export as it is: a claim never moves away
// from a running host. An answer that denies the claim takes the export away. For a stage
// that is ending only one that calls for the mark matters (task wc5): the authority goes
// too, so that neither the driver nor settle goes on with the end.
func (b *Backend) doubt(ctx context.Context, err error) {
	state, denied := claimState(err)
	cur, ok := b.current()
	if !denied || !ok || !cur.WasComplete() || cur.State != csirecord.Staged && state != nfsfront.ClaimRefused {
		return
	}
	b.c.Log.Error("the claim no longer names this host's stage; the export is withdrawn", "volume", b.c.Volume.String(), "stage", cur.Generation, "error", err)
	if state == nfsfront.ClaimRefused {
		b.refusing(claimLost) // withhold comes only after the revocation
	}
	if cur.State == csirecord.Staged {
		b.c.Gate.set(nfsfront.ClaimUnknown) // no IO while the revocation waits: there is no mark yet
	}
	_ = b.c.Authority.Revoke(ctx) // settle waits for the close before any grant
	b.next(false)
	if err := b.withhold(ctx, cur, state); err != nil {
		b.c.Log.Error("the refusal cannot be recorded", "volume", b.c.Volume.String(), "stage", cur.Generation, "error", err)
	}
}

// withhold makes the export answer state for a stage that is not served, and marks the stage
// if state is IO because of the claim. A stage that is not complete or is ending has no
// mount to wait for: always IO. A complete one gets IO only once its mark is durable, and
// JUKEBOX until then.
func (b *Backend) withhold(ctx context.Context, cur csirecord.Stage, state nfsfront.ClaimState) error {
	mark := state == nfsfront.ClaimRefused && !cur.Refused && cur.WasComplete()
	unmarked := nfsfront.ClaimUnknown
	if cur.State != csirecord.Staged || cur.Refused {
		state, unmarked = nfsfront.ClaimRefused, nfsfront.ClaimRefused
	}
	if mark {
		b.refusing(claimLost)
		b.lost.Store(cur.Generation)
		b.c.Gate.set(unmarked)
		if err := b.c.Records.Refuse(ctx, cur.Volume, cur.Generation); err != nil {
			b.noteFailed(err)
			return b.unwritten(cur, err)
		}
	}
	b.c.Gate.set(state)
	return nil
}

// unwritten says what it means that the mark cannot be written.
func (b *Backend) unwritten(cur csirecord.Stage, err error) error {
	answers, then := "so the export answers JUKEBOX, not IO", "serves the stage"
	if b.c.RefuseAll {
		answers = "and the refuse-all server answers IO all the same"
	}
	if cur.State != csirecord.Staged {
		answers, then = "and its end stops", "goes on with the end and frees the claim"
	}
	return fmt.Errorf("the refusal of stage %d cannot be recorded, %s; a new daemon %s if the claim names it: check every other host first: %w", cur.Generation, answers, then, err)
}

// refused reports that cur is never served again, and that only an operator frees a claim
// that names it: it has the mark, or this lifetime saw that it needs one.
func (b *Backend) refused(cur csirecord.Stage) bool {
	return cur.Refused || cur.Generation == b.lost.Load()
}

// ClaimIO names the current stage if it got IO because of its claim, in this lifetime or
// an earlier one (task 7c5), or waits because that cannot be recorded. A stage that is ending
// counts too (task wc5): what is not recorded, a new daemon forgets. It waits for no step.
func (b *Backend) ClaimIO() (stage uint64, io bool) {
	cur, ok := b.current()
	if !ok || !b.refused(cur) {
		return 0, false
	}
	return cur.Generation, true
}

// claimState is what the export answers after a claim check failed with err.
// denied is false if err says nothing about the claim.
func claimState(err error) (state nfsfront.ClaimState, denied bool) {
	switch {
	case errors.Is(err, csirecord.ErrNoClaim), errors.Is(err, csirecord.ErrClaimFree), errors.Is(err, csirecord.ErrClaimOlder), errors.Is(err, csirecord.ErrCorrupt):
		// A lost claim that nobody else is known to have had. Waiting keeps the
		// guest's unwritten pages while an operator looks; IO would drop them.
		return nfsfront.ClaimUnknown, true
	case errors.Is(err, csirecord.ErrClaimHeld), errors.Is(err, csirecord.ErrClaimMismatch):
		return nfsfront.ClaimRefused, true
	}
	return nfsfront.ClaimUnknown, false
}

// Status implements csihostapi.Backend. It never waits for a step.
func (b *Backend) Status(ctx context.Context, _ csirecord.ID, _ string) (st csihostapi.StatusResult, err error) {
	defer b.contain(&err)
	if err := ctx.Err(); err != nil {
		return st, err
	}
	reason := b.reason()
	st = csihostapi.StatusResult{Ready: reason == "", Reason: reason, ReadOnly: b.c.ReadOnly, Answer: b.answer(), Stop: b.c.Stop}
	if s, ok := b.current(); ok {
		// Answer says it already, and a node service that does not know the field would
		// take the whole report for malformed.
		s.Refused = false
		st.Stage = &s
	}
	// An authority that the stage was not readopted under is not reported.
	if installed, adopted, _, _ := b.view(); adopted {
		st.Authority = installed
	} else if st.Ready {
		st.Ready, st.Reason = false, csihostapi.ReasonUnverified // withdrawn since
	}
	return st, nil
}

func (b *Backend) answer() csihostapi.Answer {
	_, serving := b.c.Authority.Serving()
	health := b.c.Health()
	if b.c.RefuseAll {
		if health == Serving {
			return csihostapi.AnswerRefusing
		}
		return csihostapi.AnswerWaiting
	}
	switch state := b.c.Gate.ClaimState(); {
	case health == Blocked || state == nfsfront.ClaimRefused:
		return csihostapi.AnswerRefusing
	case health == Serving && serving && state == nfsfront.ClaimCurrent:
		return csihostapi.AnswerServing
	}
	return csihostapi.AnswerWaiting
}

func (b *Backend) mine(volume csirecord.ID, view string) error {
	if volume != b.c.Volume || view != b.c.View {
		return fmt.Errorf("%w: not the view of this daemon", csirecord.ErrInvalid)
	}
	return nil
}

// kind refuses an access mode that is not of the view's kind. The server of the host API
// refuses it before; this holds without it.
func (b *Backend) kind(m csirecord.Mode) error {
	if m.ReadOnly() != b.c.ReadOnly {
		return fmt.Errorf("%w: %s for a view with read-only %t", csirecord.ErrModeRefused, m, b.c.ReadOnly)
	}
	return nil
}

// Stage implements csihostapi.Backend.
func (b *Backend) Stage(ctx context.Context, r csirecord.StageRequest) (st csihostapi.StageResult, err error) {
	if b.c.Launches == nil {
		return b.stage(ctx, r, "")
	}
	proved, err := b.prove(ctx, r)
	if err == nil {
		st, err = b.stage(ctx, r, proved)
	}
	b.noteGuest(ctx, r.Boot, proved, err)
	return st, err
}

// stage is the Stage's one step. proved is the VM process of the boot, if there is an
// observer. Everything that was checked before the proof is checked here again.
func (b *Backend) stage(ctx context.Context, r csirecord.StageRequest, proved string) (st csihostapi.StageResult, err error) {
	err = b.step(func() error {
		if err := errors.Join(b.mine(r.Volume, r.View), b.kind(r.Mode), b.ready()); err != nil {
			return err
		}
		if err := b.enterBoot(ctx, r.Boot, proved); err != nil {
			return err
		}
		_, recorded := b.current()
		installed, _, _, _ := b.view()
		generation, err := b.c.Records.Stage(ctx, r, installed)
		if recorded {
			b.ended() // it drops a stage whose claim another worker got first
		}
		// Whatever Stage returned, it can have left a record of a guest whose VM
		// process has ended meanwhile.
		over, endErr := b.endBoot(ctx)
		if err != nil {
			b.doubt(ctx, err)
			return err
		}
		if over {
			return errors.Join(csirecord.ErrOtherBoot, endErr)
		}
		if endErr != nil {
			return endErr // not served; the repeated request looks again
		}
		if recorded {
			if err := b.move(ctx); err != nil {
				return err
			}
		}
		if err := b.serve(); err != nil {
			return err
		}
		st = csihostapi.StageResult{Stage: generation, Export: b.c.Export, RootFileID: b.c.RootFileID}
		return nil
	})
	return st, err
}

// Unstage implements csihostapi.Backend.
func (b *Backend) Unstage(ctx context.Context, r csirecord.StageRef, a csirecord.Authority) error {
	return b.step(func() error {
		if err := b.mine(r.Volume, r.View); err != nil {
			return err
		}
		cur, recorded := b.current()
		if recorded && b.refused(cur) && !cur.Refused {
			// Only this lifetime knows of the refusal, because the mark could not be written
			// yet. Without it the records would free a claim that names the stage again.
			if err := b.withhold(ctx, cur, nfsfront.ClaimRefused); err != nil {
				return errors.Join(csirecord.ErrClaimMismatch, err)
			}
		}
		err := b.c.Records.Unstage(ctx, r, a, b.revoke)
		if recorded {
			b.ended()
		}
		b.doubt(ctx, err) // the release read the claim
		return err
	})
}

// move gives the recorded stage and its publications the next authority: revoke,
// higher epoch, readopt; the caller serves. A guest that uses the mount loses its
// connection and repeats its calls, which are answered JUKEBOX until then. If the
// move fails half way the export goes on waiting, and settle finishes it.
//
// It cannot go on without end: only a request that names the installed authority
// gets here, and it moves that once. So a copy of it is stale, and a caller that
// lost the reply moves it again only by asking Status and sending a new request.
func (b *Backend) move(ctx context.Context) error {
	b.c.Gate.set(nfsfront.ClaimUnknown)
	b.next(false)
	if err := b.readopt(ctx); err != nil {
		return err
	}
	b.next(true)
	return nil
}

// ended installs the next authority once no stage is left, so that a request
// from before the end is stale. The caller saw one before.
func (b *Backend) ended() {
	if _, adopted, _, _ := b.view(); !adopted {
		return
	}
	if _, ok := b.current(); !ok {
		b.c.Gate.set(nfsfront.ClaimRefused)
		b.next(true)
	}
}

// Publish implements csihostapi.Backend.
func (b *Backend) Publish(ctx context.Context, r csirecord.PublishRequest) (g uint64, err error) {
	err = b.step(func() error {
		if err := errors.Join(b.mine(r.Volume, r.View), b.kind(r.Mode), b.ready()); err != nil {
			return err
		}
		before, _ := b.current()
		// Nothing is recorded or moved for a stage without its claim. Any other
		// request than one for this stage is refused below, whatever the claim says.
		if before.State == csirecord.Staged && before.Generation == r.Stage && before.Boot == r.Boot && before.Authority == r.Authority {
			if err := b.verify(ctx); err != nil {
				return err
			}
		}
		if g, err = b.c.Records.Publish(ctx, r); err != nil {
			return err
		}
		if !slices.ContainsFunc(before.Publications, func(p csirecord.Publication) bool { return p.Generation == g }) {
			return nil
		}
		if err := b.move(ctx); err != nil {
			return err
		}
		return b.serve()
	})
	return g, err
}

// verify checks the current stage's claim, and withdraws the export if the claim
// is denied.
func (b *Backend) verify(ctx context.Context) error {
	installed, _, _, _ := b.view()
	err := b.c.Records.Readopt(ctx, b.c.Volume, installed) // the same authority: only a look
	b.doubt(ctx, err)
	return err
}

// Unpublish implements csihostapi.Backend. It does not move the authority: that
// would reset the connection of every other pod whenever one ends. A Publish that
// arrives after it only adds a record that nothing is bound under. That keeps the
// stage from ending until the node service retires it, and exposes nothing.
func (b *Backend) Unpublish(ctx context.Context, r csirecord.PublishRequest, publication uint64) error {
	return b.step(func() error {
		if err := b.mine(r.Volume, r.View); err != nil {
			return err
		}
		return b.c.Records.Unpublish(ctx, r, publication)
	})
}

// Claim implements csihostapi.Backend. If the answer is not the claim of the
// stage here, that is looked at again, alone, and acted on, also before the first pass and
// while the old export cannot be closed (review of wc5, N1). The caller gets that second
// answer or an error: what cannot be remembered is not reported.
func (b *Backend) Claim(ctx context.Context, volume csirecord.ID) (c csirecord.Claim, err error) {
	defer b.contain(&err)
	if err := b.mine(volume, b.c.View); err != nil {
		return c, err
	}
	r, err := csirecord.ReadClaim(ctx, b.c.Claims, volume)
	_, denied := claimState(err)
	if cur, ok := b.current(); ok && cur.WasComplete() && !cur.Refused && (denied || err == nil && (r.Claim.Worker != b.c.Worker || r.Claim.Stage != cur.Generation)) {
		err = b.step(func() (err error) {
			r.Claim, err = b.c.Records.Look(ctx, volume)
			b.doubt(ctx, err)
			return err
		})
		if errors.Is(err, csirecord.ErrClaimHeld) || errors.Is(err, csirecord.ErrClaimMismatch) {
			return r.Claim, nil // a claim that was read, whatever it says about the stage
		}
		if err != nil {
			return c, err
		}
	}
	return r.Claim, err
}
