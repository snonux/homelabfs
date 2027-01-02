package takeover

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/transport"
)

// closeNotBuilt is why an attempt ends behind D5, unless Config.Close is there.
const closeNotBuilt = "close-not-built"

const (
	firstPause = time.Second
	mostPause  = 30 * time.Second
	// askRound is how long one round of asks goes on before the activation is read again.
	askRound = time.Minute
)

// EtcdClient is etcd with the rights of a controller (Rights in a daemon, coord.Client).
type EtcdClient interface {
	Reader
	participant.Attempts
	Reserve(context.Context, coord.ReserveRequest) (coord.AttemptRecord, error)
	Activate(context.Context, coord.ActivateRequest) (coord.ActivatedClosure, error)
}

// Config is what a controller works with. It opens nothing itself, and all of it has to live longer.
type Config struct {
	// Ask has the launch, the registry revision and the routes to the nodes. Log and Attempts are
	// set here.
	Ask participant.AskConfig
	// Facts asks a node of the authority what it has (Question for another one). An answer that came from
	// another node, or was not of one look, is an error. A call has a minute, and no second one is made beside it
	// for the same node; so it is with Emergency.
	Facts func(context.Context, record.UUID) (Facts, error)
	// Emergency gives nil only while this node knows of no emergency, and ErrEmergencyUnknown if it cannot say.
	// Any other error ends the attempt; ErrEmergencyChanged is one with a name of its own.
	Emergency func(context.Context) error
	Etcd      EtcdClient
	Attempts  *transition.Store
	Asks      *participant.AskStore
	Clock     transport.Clock
	NewID     func() (record.UUID, error)
	// Progress hears where the attempt is, before a step and at each wait and end, so that a status can tell while Run
	// is at work. It must not wait, and must not call the Controller. Nil for none.
	Progress func(Stand)
	// Forgot hears of each attempt that the log of the asks no longer has, as a person moved its directory away. Nil for none.
	Forgot func(attempt record.UUID)
	// Close is nil in every daemon: then nothing behind D5 is begun.
	Close *CloseConfig
}

// Controller is the one controller of a node. It has one attempt at a time.
type Controller struct {
	cfg Config

	mu      sync.Mutex // held as long as a command or an attempt is at work
	asker   *participant.Asker
	current *Attempt
	// What the attempt log alone knows of whom an attempt was to stop, for a log of the asks from which a person moved one away
	// (beside). unsure: not even that is known of each attempt.
	moved  []participant.AskedAttempt
	unsure bool
	told   map[record.Hash][]record.Launch // Facts.Launches of every look so far, by the authority (tells)
}

// New starts nothing and reads nothing.
func New(cfg Config) (*Controller, error) {
	if cfg.Facts == nil || cfg.Emergency == nil || cfg.Etcd == nil || cfg.Attempts == nil || cfg.Asks == nil || cfg.Clock == nil || cfg.NewID == nil || !cfg.Close.whole() {
		return nil, errors.New("takeover: incomplete configuration")
	}
	cfg.Ask.Log, cfg.Ask.Attempts = cfg.Asks, cfg.Etcd
	c := &Controller{}
	cfg.Ask.Waiting = c.asking
	asker, err := participant.NewAsker(cfg.Ask)
	if err != nil {
		return nil, err
	}
	if r, ok := cfg.Etcd.(*Rights); ok && !r.own() {
		return nil, errors.New("takeover: a launch has one controller, and these rights have theirs")
	}
	c.cfg, c.asker = cfg.bounded(), asker
	return c, nil
}

// useEtcd is ErrNoRights if no command has the client now, and keeps it until done.
func (c *Controller) useEtcd() (done func(), err error) {
	if r, ok := c.cfg.Etcd.(*Rights); ok {
		return r.use()
	}
	return func() {}, nil
}

func (c *Controller) self() record.Launch { return c.cfg.Ask.Self }

// renew replaces an asker that cannot be trusted any more: the log is read again from the disk first,
// and what a node said and the log does not have yet is written then. The caller holds c.mu.
func (c *Controller) renew(ctx context.Context) error {
	if c.asker != nil {
		return nil
	}
	if err := c.cfg.Asks.Reconcile(ctx); err != nil {
		return err
	}
	asker, err := participant.NewAsker(c.cfg.Ask)
	c.asker = asker
	return err
}

// renewForACommand is renew when a person gives a command: they may have moved a damaged attempt out of the log. If it
// was the current one, nobody can go on with it.
func (c *Controller) renewForACommand(ctx context.Context) error {
	err := c.renew(ctx)
	if !errors.Is(err, participant.ErrCorrupt) {
		return err
	}
	forgot, err := c.cfg.Asks.Reopen(ctx)
	if c.cfg.Forgot != nil {
		for _, id := range forgot {
			c.cfg.Forgot(id)
		}
	}
	if err != nil {
		return err
	}
	if a := c.current; a != nil && a.over == nil && a.seen != nil {
		if _, ok, err := c.asked(a.id); err != nil {
			return err
		} else if !ok {
			a.over = &Stand{Attempt: a.id, Hold: transition.NeedsOperator, Reason: reasonAsksDamaged, Over: true}
			if a.sends {
				a.over.Hold = transition.Quarantined
			}
		}
	}
	return c.renew(ctx)
}

// beside reads from the attempt log whom the attempts over volume were to stop that the log of the asks does not have. What
// it cannot read it only notes: a stand is needed also then. The caller holds c.mu.
func (c *Controller) beside(ctx context.Context, volume record.UUID) {
	c.moved, c.unsure = nil, true
	asked, err := c.cfg.Asks.Attempts()
	if err != nil {
		return
	}
	known := func(id record.UUID) bool {
		return slices.ContainsFunc(asked, func(a participant.AskedAttempt) bool { return a.Attempt == id })
	}
	meant, all := c.cfg.Attempts.Meant(ctx, volume, participant.StepGate, known)
	c.unsure = !all
	for _, m := range meant {
		c.moved = append(c.moved, participant.AskedAttempt{Attempt: m.Attempt, Stops: m.Nodes,
			Found: participant.AskFound{Members: m.Header.Members, Predecessors: m.Header.Predecessors}})
	}
}

// complete is Stand.complete with what beside found.
func (c *Controller) complete(s Stand, asked []participant.AskedAttempt, counts func(participant.AskFound) bool) Stand {
	s.Unsure = c.unsure
	return s.complete(slices.Concat(asked, c.moved), counts)
}

// Start looks, and begins an attempt if nothing stands against it. A *Refused has written nothing;
// after any other error the attempt that it names, if it names one, may have begun, and a later
// command has to name it too. Nothing is reserved or asked before Run.
func (c *Controller) Start(ctx context.Context, cmd Command) (*Attempt, error) {
	if !c.mu.TryLock() {
		return nil, ErrRuns
	}
	defer c.mu.Unlock()
	done, err := c.useEtcd()
	if err != nil {
		return nil, err
	}
	defer done()
	if err := c.renewForACommand(ctx); err != nil {
		return nil, err
	}
	if a, err := c.goesOn(ctx, cmd); a != nil || err != nil {
		return a, err
	}
	c.beside(ctx, cmd.Volume)
	cmd.Supersedes, cmd.NodesGone = slices.Clone(cmd.Supersedes), slices.Clone(cmd.NodesGone)
	s, l, err := c.look(ctx, cmd, record.UUID{})
	if err != nil {
		return nil, fmt.Errorf("takeover: the look was not finished, and nothing was written: %w", err)
	}
	if len(l) > 0 {
		return nil, &Refused{Lines: l}
	}
	id, err := c.cfg.NewID()
	if err != nil {
		return nil, err
	}
	a := &Attempt{c: c, id: id, cmd: cmd, supersedes: s.supersedes, pair: s.pair}
	// Whoever has the old attempt may not go on with it, whatever becomes of the new one.
	c.current = a
	a.log, err = c.cfg.Attempts.Create(ctx, id, c.self(), transition.AttemptHeader{Trigger: cmd.trigger(s.authority), Members: []record.UUID{s.volume()},
		Predecessors: []record.Hash{cmd.Authority}, Supersedes: s.supersedes}, append(s.pair[:], c.told[cmd.Authority]...)...)
	if err != nil {
		a.over = &Stand{Attempt: id, Hold: transition.NeedsOperator, Reason: "attempt-not-begun", Over: true}
		return nil, fmt.Errorf("takeover: attempt %v may have begun: %w", id, err)
	}
	if err := c.closeOld(ctx, a); err != nil {
		return nil, fmt.Errorf("takeover: attempt %v began, and nobody runs it: %w", id, err)
	}
	return a, nil
}

// closeOld ends what this launch began before, in the log of the asks too. An attempt of an earlier
// launch is closed anyway.
func (c *Controller) closeOld(ctx context.Context, a *Attempt) error {
	asked, err := c.cfg.Asks.Attempts()
	for _, old := range asked {
		if err == nil && slices.Contains(a.supersedes, old.Attempt) && old.End == nil && !old.Restarted {
			err = c.cfg.Asks.End(ctx, old.Attempt, participant.AskSuperseded, supersededBy+a.id.String())
		}
	}
	if err != nil {
		c.asker = nil
	}
	return err
}

// Last is where the attempt stands that has the volume in the log of this node, and false without
// one. After a restart it is the only thing that is left of an attempt, and it goes no further. If an attempt is known here
// only by its name, or not even that can be read, the stand is without an attempt, and Unsure.
func (c *Controller) Last(ctx context.Context, volume record.UUID) (Stand, bool, error) {
	if !c.mu.TryLock() {
		return Stand{}, false, ErrRuns
	}
	defer c.mu.Unlock()
	return c.last(ctx, volume)
}

func (c *Controller) last(ctx context.Context, volume record.UUID) (Stand, bool, error) {
	c.beside(ctx, volume)
	id, ok, err := c.cfg.Attempts.Owner(ctx, volume)
	if damage := new(transition.DamagedLog); errors.As(err, &damage) {
		return c.unreadable(volume, damage.Dir)
	}
	if err != nil {
		return Stand{}, false, err
	}
	all, err := c.cfg.Asks.Attempts()
	if err != nil {
		return Stand{}, false, err
	}
	var old record.Hash
	if ok {
		h, err := c.cfg.Attempts.Header(ctx, id)
		if err != nil {
			return Stand{}, false, err
		}
		old = h.Predecessors[0]
	} else {
		i := lastReserved(all, volume)
		done := i < 0
		if !done { // one that finished left the volume to its successor authority, and nothing stopped is left of it
			done, err = c.cfg.Attempts.Finished(ctx, all[i].Attempt)
		}
		if damage := new(transition.DamagedLog); errors.As(err, &damage) {
			return c.unreadable(volume, damage.Dir)
		}
		switch {
		case err != nil || done && !c.unsure:
			return Stand{}, false, err
		case done: // both logs of an attempt can be gone, also of one after that which finished, and whom it stopped stays stopped
			s := Stand{Hold: transition.NeedsOperator, Reason: reasonUnknownAttempt, Over: true}
			return c.complete(s, all, func(f participant.AskFound) bool { return slices.Contains(f.Members, volume) }), true, nil
		}
		id, old = all[i].Attempt, all[i].Found.Predecessors[0]
	}
	s, err := c.standAt(ctx, id, all)
	if err != nil {
		return Stand{}, false, err
	}
	return c.complete(s, all, under(old)), true, nil
}

// standAt is where attempt id stands, by this process or by what its logs have.
func (c *Controller) standAt(ctx context.Context, id record.UUID, all []participant.AskedAttempt) (s Stand, err error) {
	s = Stand{Attempt: id, Hold: transition.NeedsOperator, Reason: reasonRestarted, Over: true}
	i := slices.IndexFunc(all, func(a participant.AskedAttempt) bool { return a.Attempt == id })
	switch {
	case c.current != nil && c.current.id == id:
		return c.current.stand()
	case i >= 0 && all[i].End != nil:
		s = standOf(id, *all[i].End)
		if began, _, err := c.cfg.Attempts.Reached(ctx, id, codeI4); err == nil && began && !s.Superseded {
			s.Step = "I4" // an end of a build that wrote it there
		}
	case i >= 0 && !all[i].Restarted:
		s.Reason = reasonGivenUp // for a later command of this launch, which did not begin
	default:
		return c.committed(ctx, s)
	}
	return s, nil
}

// committed is s of an attempt of an earlier launch, unless that began I4: then it is no attempt to give up as any other.
func (c *Controller) committed(ctx context.Context, s Stand) (Stand, error) {
	began, done, err := c.cfg.Attempts.Reached(ctx, s.Attempt, codeI4)
	switch {
	case errors.As(err, new(*transition.DamagedLog)):
		return s, nil // the next command reads it too and names the directory, and etcd says whether there is a successor
	case done:
		held, bad := c.cfg.Attempts.LastHold(ctx, s.Attempt)
		if s.Step, s.Reason, err = "I4", reasonNotServed, bad; held == serveNotBuilt {
			s.Step, s.Hold, s.Reason = "V1", transition.Waiting, serveNotBuilt
		}
	case began:
		s.Step, s.Reason = "I4", reasonMaybeActivated
	}
	return s, err
}

// lastReserved is the attempt that etcd has for a volume that no attempt here has, below zero if there is none. A process that
// ended while a command took the volume from one attempt for the next leaves it so, and what was stopped stays stopped.
func lastReserved(all []participant.AskedAttempt, volume record.UUID) int {
	last := -1
	for i, a := range all {
		if a.Reserved != nil && slices.Contains(a.Found.Members, volume) && (last < 0 || a.Reserved.Epoch > all[last].Reserved.Epoch) {
			last = i
		}
	}
	return last
}

// unreadable is what is left to say if the log is damaged that says which attempt has the volume. The
// nodes are those of every attempt over it, as nobody knows under which authority it began.
func (c *Controller) unreadable(volume record.UUID, dir string) (Stand, bool, error) {
	all, err := c.cfg.Asks.Attempts()
	if err != nil {
		return Stand{}, false, err
	}
	s := Stand{Hold: transition.NeedsOperator, Reason: reasonDamaged, Dir: dir, Over: true}
	return c.complete(s, all, func(f participant.AskFound) bool { return slices.Contains(f.Members, volume) }), true, nil
}

// End gives an attempt of this node up, at the word of a person: nobody is asked for it any more, and its end is in the
// log of the asks. It needs no etcd, opens no gate, and leaves the volume with the attempt, so a later command has to
// name it. One that is over already keeps the end that it has.
func (c *Controller) End(ctx context.Context, volume, attempt record.UUID) (Stand, error) {
	if !c.mu.TryLock() {
		return Stand{}, ErrRuns
	}
	defer c.mu.Unlock()
	if err := c.renewForACommand(ctx); err != nil {
		return Stand{}, err
	}
	c.beside(ctx, volume)
	a := c.current
	if a == nil || a.id != attempt || a.cmd.Volume != volume {
		return c.endEarlier(ctx, volume, attempt)
	}
	s, err := a.stand()
	if err != nil {
		return Stand{}, err
	}
	if !s.Over {
		if err := a.end(ctx, participant.AskNeedsOperator, reasonEnded); err != nil {
			c.asker = nil // the log is read again first, whoever comes next
			return Stand{}, err
		}
		s = *a.over
	}
	a.note()
	return c.complete(s, a.asked, under(a.cmd.Authority)), nil
}

// endEarlier is about an attempt that is not the current one. That of an earlier launch is over by that alone.
func (c *Controller) endEarlier(ctx context.Context, volume, attempt record.UUID) (Stand, error) {
	was, ok, err := c.asked(attempt)
	if err != nil {
		return Stand{}, err
	}
	if ok && slices.Contains(was.Found.Members, volume) && !was.Restarted && was.End == nil {
		if err := c.cfg.Asks.End(ctx, attempt, participant.AskNeedsOperator, reasonEnded); err != nil {
			c.asker = nil
			return Stand{}, err
		}
	}
	last, there, err := c.last(ctx, volume)
	if err != nil || there && last.Attempt == attempt {
		return last, err
	}
	return c.replaced(ctx, volume, attempt, last)
}

// replaced is where an attempt stands that does not have the volume any more, or never had it. last is what Last says.
func (c *Controller) replaced(ctx context.Context, volume, attempt record.UUID, last Stand) (Stand, error) {
	was, ok, err := c.asked(attempt)
	if err != nil {
		return Stand{}, err
	}
	s := Stand{Attempt: attempt, Hold: transition.NeedsOperator, Reason: reasonGivenUp, Over: true}
	if ok {
		if was.End != nil {
			s = standOf(attempt, *was.End)
		} else if was.Restarted {
			s.Reason = reasonRestarted
		}
	} else {
		h, err := c.cfg.Attempts.Header(ctx, attempt)
		if errors.Is(err, fs.ErrNotExist) {
			return Stand{}, ErrNoAttempt
		} else if err != nil {
			return Stand{}, err
		}
		was.Found = participant.AskFound{Members: h.Members, Predecessors: h.Predecessors}
	}
	if !slices.Contains(was.Found.Members, volume) {
		return Stand{}, ErrNoAttempt
	}
	all, err := c.cfg.Asks.Attempts()
	if err != nil {
		return Stand{}, err
	}
	s.Owner, s.Dir = last.Attempt, last.Dir
	return c.complete(s, all, under(was.Found.Predecessors[0])), nil
}

// asked is what the log of the asks has of an attempt.
func (c *Controller) asked(id record.UUID) (participant.AskedAttempt, bool, error) {
	all, err := c.cfg.Asks.Attempts()
	i := slices.IndexFunc(all, func(a participant.AskedAttempt) bool { return a.Attempt == id })
	if err != nil || i < 0 {
		return participant.AskedAttempt{}, false, err
	}
	return all[i], true, nil
}

// Attempt is one attempt of this launch. No other one goes on with it.
type Attempt struct {
	c          *Controller
	id         record.UUID
	cmd        Command
	supersedes []record.UUID
	pair       [2]record.Launch // of the look of Start, as the ATTEMPT record has it

	// The rest is only for who holds c.mu.
	log      *transition.Log
	steps    *transition.Controller // nil: the log has to be read again first
	seen     *seen                  // of D1
	reserved *coord.AttemptRecord   // of D2, read back
	survey   surveyed
	choice   chosen
	asksPast bool                 // the log was read again, and etcd has to say whether it is past I4 (looksPast)
	past     bool                 // etcd had the activation of this attempt then
	active   *record.ReportActive // what the look of I4 found, without the activation (looked)
	sends    bool                 // its log has a promise, and an INTENT may name it
	over     *Stand
	detail   string                     // of the wait that the last step came to
	looks    Looks                      // of the step now
	busyAt   record.UUID                // the node that the last line of a busy one named, zero once it gave another answer
	now      string                     // the step that is made, for what runs within it: the lock of steps is taken then
	told     string                     // the step of the last wait that Progress heard of, empty after any other word
	asked    []participant.AskedAttempt // as the log had it last, for a Stand while it cannot be read
}

// isCurrent is false once a later command took the place of the attempt, whatever became of that one.
func (a *Attempt) isCurrent() bool {
	a.c.mu.Lock()
	defer a.c.mu.Unlock()
	return a.c.current == a
}

// ID is what a later command has to name.
func (a *Attempt) ID() record.UUID { return a.id }

// Run goes on until the attempt can go no further, and says why; then every later call says the same.
// The end of ctx only interrupts it. After an error Run may be called again: it reads both logs
// from the disk first.
func (a *Attempt) Run(ctx context.Context) (Stand, error) {
	c := a.c
	if !c.mu.TryLock() {
		return Stand{}, ErrRuns
	}
	defer c.mu.Unlock()
	if c.current != a {
		return Stand{}, ErrNotCurrent
	}
	if a.over == nil {
		done, err := c.useEtcd()
		if err != nil {
			a.note()
			return c.complete(Stand{Attempt: a.id}, a.asked, under(a.cmd.Authority)), err
		}
		defer done()
	}
	pause := firstPause
	for {
		s, moved, err := a.once(ctx)
		a.note()
		if s.Hold == transition.Waiting && !s.Over {
			s.Detail = a.detail
		}
		s = c.complete(s, a.asked, under(a.cmd.Authority))
		if err == nil {
			a.tell(s)
		}
		if err != nil {
			// The disk may not have what was to be written, or have it without our knowing.
			a.steps, a.log, c.asker = nil, nil, nil
			return s, err
		}
		if s.Over {
			return s, nil
		}
		if moved {
			pause = firstPause
			continue
		}
		if err := c.wait(ctx, pause); err != nil {
			return s, err
		}
		pause = min(2*pause, mostPause)
	}
}

// tell gives s to Progress, with the nodes that may have stopped.
func (a *Attempt) tell(s Stand) {
	if a.told = ""; s.Hold == transition.Waiting && !s.Over {
		a.told = s.Step
	}
	if a.c.cfg.Progress != nil {
		a.c.cfg.Progress(a.c.complete(s, a.asked, under(a.cmd.Authority)))
	}
}

// asking is AskConfig.Waiting. A round of asks can go on for a minute, and only this says meanwhile what a node said.
// The asker calls it from within Run, which has c.mu.
func (c *Controller) asking(k transition.Key, n participant.AskNote) {
	a := c.current
	if a == nil || a.id != k.Attempt {
		return
	}
	a.note()
	a.detail = "it did not answer: " + n.Problem
	if n.Refusal != nil {
		a.detail = "it answered " + n.Refusal.Name() + ": " + n.Refusal.Detail
	}
	s := Stand{Attempt: a.id, Hold: transition.Waiting, Reason: noAnswerOf + k.Instance.String(), Detail: a.detail}
	if st, ok := transition.StepByCode(k.Code); ok {
		s.Step = st.ID
	}
	a.tell(s)
}

// note keeps what the asks say now. A Stand needs it also while their log has failed.
func (a *Attempt) note() {
	if all, err := a.c.cfg.Asks.Attempts(); err == nil {
		a.asked = all
	}
}

// once makes one step of the attempt, unless it is over. moved is false if it has to wait.
func (a *Attempt) once(ctx context.Context) (s Stand, moved bool, err error) {
	if err := a.ready(ctx); err != nil {
		return Stand{Attempt: a.id}, false, err
	}
	if s, err := a.stand(); err != nil || s.Over {
		return s, false, err
	}
	now := a.steps.Status().Transition
	step := ""
	if now != nil {
		step = now.Step
	}
	if step != a.now {
		a.now, a.looks = step, Looks{} // no question goes from one step to the next
	}
	if now != nil && now.Step != a.told { // a wait stays as it is until the step is done
		a.tell(Stand{Attempt: a.id, Step: now.Step})
	}
	a.detail = ""
	st := a.steps.Status()
	if err = a.looksPast(ctx); err == nil {
		st, err = a.steps.Step(ctx)
	}
	s = Stand{Attempt: a.id}
	if st.Transition != nil {
		s.Step = st.Transition.Step
	}
	var pass *passing
	switch {
	case ctx.Err() == nil && errors.As(err, &pass):
		s.Hold, s.Reason, a.detail = transition.Waiting, pass.reason, pass.Error()
		return s, false, nil
	case err != nil:
		return s, false, err
	case !st.OperatorNeeded && a.steps.Result() == transition.Active && st.Transition.Hold != "":
		s.Hold, s.Reason = transition.Waiting, st.WaitReason
		return s, false, nil
	case !st.OperatorNeeded && a.steps.Result() == transition.Active:
		return s, true, nil
	}
	if s, err := a.stand(); err != nil || s.Over {
		return s, true, err
	}
	if a.steps.Result() == transition.Finished {
		a.over = &Stand{Attempt: a.id, Step: "V1", Finished: true, Over: true}
		return *a.over, true, nil
	}
	return a.ruled(ctx, s, st.WaitReason)
}

// ruled: the step rule itself ended it, for example evidence that is not there any more.
func (a *Attempt) ruled(ctx context.Context, s Stand, why string) (Stand, bool, error) {
	action := participant.AskNeedsOperator
	if rest, ok := strings.CutPrefix(why, "quarantined:"); ok {
		action, why = participant.AskQuarantined, rest
	} else if a.steps.Result() == transition.Superseded {
		action = participant.AskSuperseded
	}
	if err := a.end(ctx, action, why); err != nil {
		return s, false, err
	}
	return *a.over, true, nil
}

func (a *Attempt) ready(ctx context.Context) error {
	if a.over != nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := a.c.renew(ctx); a.sends && errors.Is(err, participant.ErrCorrupt) {
		// The bytes of the promise are not there for sure, and they are never built again. Neither log can take this end.
		a.over = &Stand{Attempt: a.id, Hold: transition.Quarantined, Reason: reasonAsksDamaged, Over: true}
		return nil
	} else if err != nil {
		return err
	}
	err := a.reopen(ctx)
	if damage := new(transition.DamagedLog); errors.As(err, &damage) {
		if err := a.end(ctx, participant.AskNeedsOperator, reasonDamaged); err != nil {
			return err
		}
		a.over.Dir = damage.Dir
		return nil
	}
	return err
}

// end is an end that no reply to an ask made. Before D1 left its record nobody but this process
// knows the attempt, and nothing of it is anywhere but in its own log.
func (a *Attempt) end(ctx context.Context, action participant.AskAction, problem string) error {
	problem = reasonText(problem)
	_, ok, err := a.c.asked(a.id)
	open, unread := a.committing(ctx)
	if open = open && action != participant.AskSuperseded; unread != nil {
		return unread
	}
	if err == nil && ok && !open {
		err = a.c.cfg.Asks.End(ctx, a.id, action, problem)
	}
	if err != nil {
		return err
	}
	s := standOf(a.id, participant.AskEnd{Action: action, Problem: problem})
	if open {
		s.Step = a.behind()
	}
	a.over = &s
	return nil
}

// behind is the step from I4 on that the attempt is at. The step rule can be at work, so only the log is asked.
func (a *Attempt) behind() string {
	step := "I4"
	if a.log == nil {
		return step
	}
	for _, r := range a.log.Records() {
		if r.Type == transition.TypeIntent && r.Step > codeI4 {
			if st, ok := transition.StepByCode(r.Step); ok {
				step = st.ID
			}
		}
	}
	return step
}

// committing: the attempt began I4, so etcd may have its activation, whatever ends it now. Such an end is kept in this process alone:
// in the log it would stand before what the next process has to say, which is that nobody knows (finding F4 of the review of T12).
func (a *Attempt) committing(ctx context.Context) (bool, error) {
	began, _, err := a.c.cfg.Attempts.Reached(ctx, a.id, codeI4)
	if errors.As(err, new(*transition.DamagedLog)) {
		return false, nil // that is an end of its own
	}
	return began, err
}

// stand is the end of the attempt, if it has one. That both logs do not say the same is no
// contradiction: they are written one after the other, and the end is right.
func (a *Attempt) stand() (Stand, error) {
	if a.over != nil {
		return *a.over, nil
	}
	asked, ok, err := a.c.asked(a.id)
	if err != nil {
		return Stand{Attempt: a.id}, err
	}
	s := Stand{Attempt: a.id}
	if ok && asked.End != nil {
		s = standOf(a.id, *asked.End)
	} else if a.log != nil {
		if step, reason := a.notBuilt(); step != "" {
			s.Step, s.Hold, s.Reason, s.Over = step, transition.Waiting, reason, true
		}
	}
	if s.Over {
		a.over = &s
	}
	return s, nil
}

// reopen reads the log of the attempt from the disk, if this process may not know what is in it.
func (a *Attempt) reopen(ctx context.Context) (err error) {
	if a.steps != nil {
		return nil
	}
	if a.log == nil {
		if a.log, err = a.c.cfg.Attempts.Load(ctx, a.id, a.c.self()); err != nil {
			return err
		}
	}
	var closes transition.Closer = unbuilt{}
	var surveys transition.Surveyor = unbuilt{}
	var selects transition.Selector = unbuilt{}
	var materializes transition.Materializer = unbuilt{}
	var installs transition.Installer = unbuilt{}
	if a.c.cfg.Close != nil {
		closes = closer{discoverer{a}}
		if a.c.cfg.Close.Survey != nil {
			surveys, a.survey, a.looks = surveyor{discoverer{a}}, surveyed{}, Looks{}
			selects, materializes, a.choice = chooser{discoverer{a}}, chooser{discoverer{a}}, chosen{}
			installs, a.asksPast, a.past = installer{discoverer{a}}, true, false
		}
	}
	a.steps, err = transition.New(transition.Config{Log: a.log, Discoverer: discoverer{a}, Closer: closes, Surveyor: surveys, Selector: selects,
		Materializer: materializes, Installer: installs, Clock: a.c.cfg.Clock, Backoff: transition.Backoff{Initial: firstPause, Max: mostPause}})
	return err
}

func (c *Controller) wait(ctx context.Context, d time.Duration) error {
	t := c.cfg.Clock.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C():
		return nil
	}
}

var errNotBuilt = errors.New("takeover: this step is not built")

// unbuilt stands for every phase that nobody built. Run ends before one of them is asked.
type unbuilt struct{}

func (unbuilt) Participants(context.Context, transition.Request) ([]record.UUID, error) {
	return nil, errNotBuilt
}

func (unbuilt) Perform(context.Context, transition.Request) (transition.Outcome, error) {
	return transition.Outcome{}, errNotBuilt
}

func (unbuilt) Verify(context.Context, transition.Request, []transition.Evidence) (bool, error) {
	return false, errNotBuilt
}
