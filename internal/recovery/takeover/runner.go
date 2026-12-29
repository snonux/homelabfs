package takeover

// The controller in a daemon (task ad5, T9, slice 9e; docs/spec/Takeover/18-building-the-controller.md, "9e"): one
// command at a time, one goroutine that calls Run again, and what a status says meanwhile.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

// lastWords is how long a command that heard the end of its time has to say what became of it.
const lastWords = time.Second

var (
	// ErrHangs: something of the controller does not return, most likely at a disk that hangs. Nothing that it may
	// use is to be closed.
	ErrHangs = errors.New("takeover: it does not return, most likely as the disk of this node hangs")
	// ErrEnds: the daemon ends, and takes no command.
	ErrEnds = errors.New("takeover: the daemon ends")
)

// RunnerConfig is what a Runner works with. All of it has to live until Stop has returned nil.
type RunnerConfig struct {
	// Open gives the one Controller of the launch, which has Rights as its etcd and progress as its Progress. It
	// opens the logs, so it can fail, and then the next command calls it again. No call comes after one that gave it.
	// Without Open and Rights there is no controller: the Runner only gives turns (Do) and has nothing to show.
	Open   func(ctx context.Context, progress func(Stand)) (*Controller, error)
	Rights *Rights
	// Volume is the one of this node, whose last attempt is shown after a start.
	Volume record.UUID
	Clock  transport.Clock
	// Patience is how long a command waits for a Run that it ended.
	Patience time.Duration
}

// Runner has the Controller of a daemon and runs its attempt.
type Runner struct {
	cfg  RunnerConfig
	life context.Context
	end  context.CancelFunc
	work sync.WaitGroup // the command and the attempt that are at work

	// Only for who has the turn.
	ctl *Controller

	mu    sync.Mutex // held over no call to a disk, to etcd or to the Controller
	ended bool
	aside bool // an Aside is at work
	job   *job // the attempt that has not ended for good
	at    At
}

// job is an attempt of this launch and the goroutine that calls its Run.
type job struct {
	attempt *Attempt
	release func() error // gives the rights back
	stop    context.CancelFunc
	done    chan struct{} // closed once Run is not called any more
	givenUp bool          // a command was to end it, so nobody runs it again
}

// At is what a status shows. It waits for nobody.
type At struct {
	Open    error // why there is no Controller, or why its logs could not be read at the start
	Stand   Stand // zero without an attempt over the volume of this node
	Since   time.Time
	Runs    bool // the Runner goes on with it
	LastErr error
	Fails   bool // LastErr is of the last call. False once the controller said anything after it: then it is over
	ErrAt   time.Time
	Command string // that is at work since Begun, or empty
	Begun   time.Time
}

// NewRunner opens the logs and looks for the last attempt. An error of that is no error of the daemon: At has it.
func NewRunner(ctx context.Context, cfg RunnerConfig) (*Runner, error) {
	if (cfg.Open == nil) != (cfg.Rights == nil) || cfg.Clock == nil || cfg.Patience <= 0 {
		return nil, errors.New("takeover: incomplete configuration of the runner")
	}
	r := &Runner{cfg: cfg}
	r.life, r.end = context.WithCancel(context.WithoutCancel(ctx))
	if cfg.Open == nil {
		return r, nil
	}
	if _, err := r.controller(ctx); err == nil {
		r.lookBack(ctx)
	}
	return r, nil
}

// At is where the attempt is, and why there is no controller if so.
func (r *Runner) At() At {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.at
}

// progress is Config.Progress of the Controller. A wait for the same reason has the same begin.
func (r *Runner) progress(s Stand) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stands(s)
}

// stands notes where the attempt is. The caller holds r.mu.
func (r *Runner) stands(s Stand) {
	was := r.at.Stand
	if r.at.Since.IsZero() || was.Attempt != s.Attempt || was.Step != s.Step || was.Name() != s.Name() || was.Over != s.Over {
		r.at.Since = r.cfg.Clock.Now()
	}
	if was.Attempt != s.Attempt {
		r.at.LastErr, r.at.ErrAt = nil, time.Time{}
	}
	r.at.Stand, r.at.Fails = s, false
}

// failed notes an error. The stand stays, as nothing says that the attempt is anywhere else.
func (r *Runner) failed(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.fails(err)
}

// fails is failed for who holds r.mu.
func (r *Runner) fails(err error) {
	r.at.LastErr, r.at.ErrAt, r.at.Fails = err, r.cfg.Clock.Now(), true
}

// controller opens the logs, unless they are open. The caller has the turn.
func (r *Runner) controller(ctx context.Context) (*Controller, error) {
	if r.ctl != nil {
		return r.ctl, nil
	}
	if r.cfg.Open == nil {
		return nil, errors.New("takeover: this daemon has no controller")
	}
	ctl, err := r.cfg.Open(ctx, r.progress)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.at.Open = err; err != nil {
		return nil, fmt.Errorf("takeover: the logs of the controller cannot be read: %w", err)
	}
	r.ctl = ctl
	return ctl, nil
}

// lookBack shows the last attempt of the log, if none is at work, also for a command whose time is over. The caller
// has the turn.
func (r *Runner) lookBack(ctx context.Context) {
	s, ok, err := r.ctl.Last(context.WithoutCancel(ctx), r.cfg.Volume)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.at.Open = err; ok && err == nil {
		r.stands(s)
	}
}

// Turn is the right to give a command. There is one at a time.
type Turn struct{ r *Runner }

// Do gives f the turn. It returns at the end of ctx or of the daemon also if f does not, with ErrHangs: then f may
// still do something, and what it said is lost. Until f has returned nobody else gets a turn.
func Do[T any](ctx context.Context, r *Runner, command string, f func(context.Context, Turn) (T, error)) (T, error) {
	var none T
	if err := r.take(command); err != nil {
		return none, err
	}
	got, back, err := leave(ctx, r, r.giveBack, func(ctx context.Context) (T, error) { return f(ctx, Turn{r}) })
	if !back {
		err = fmt.Errorf("%w: the command %s is still at work, and nobody knows what it did or will do; the status shows it", ErrHangs, command)
	}
	return got, err
}

// leave runs f, which r.work counts already, and does not wait for it past the end of ctx or of the daemon: then back is
// false. after is called once f has returned.
func leave[T any](ctx context.Context, r *Runner, after func(), f func(context.Context) (T, error)) (got T, back bool, err error) {
	ctx, cancel := context.WithCancelCause(ctx)
	stop := context.AfterFunc(r.life, func() { cancel(ErrEnds) })
	type said struct {
		got T
		err error
	}
	came := make(chan said, 1)
	go func() {
		defer r.work.Done()
		defer cancel(nil)
		defer stop()
		got, err := f(ctx)
		after()
		came <- said{got, err}
	}()
	select {
	case x := <-came:
		return x.got, true, x.err
	case <-ctx.Done():
	}
	select {
	case x := <-came:
		return x.got, true, x.err
	case <-time.After(lastWords):
		return got, false, nil
	}
}

// Aside runs f beside the command that has the turn, and leaves it as Do does. There is one at a time, or a disk that hangs
// would keep one for each caller. Stop waits for it too.
func (r *Runner) Aside(ctx context.Context, f func(context.Context) error) error {
	r.mu.Lock()
	switch {
	case r.ended:
		r.mu.Unlock()
		return ErrEnds
	case r.aside:
		r.mu.Unlock()
		return ErrRuns
	}
	r.aside = true
	r.work.Add(1)
	r.mu.Unlock()
	over := func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.aside = false
	}
	_, back, err := leave(ctx, r, over, func(ctx context.Context) (struct{}, error) { return struct{}{}, f(ctx) })
	if !back {
		err = ErrHangs
	}
	return err
}

func (r *Runner) take(command string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case r.ended:
		return ErrEnds
	case r.at.Command != "":
		return fmt.Errorf("%w: %s, since %s", ErrRuns, r.at.Command, r.at.Begun.UTC().Format(time.RFC3339))
	}
	r.at.Command, r.at.Begun = command, r.cfg.Clock.Now()
	r.work.Add(1)
	return nil
}

func (r *Runner) giveBack() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.at.Command, r.at.Begun = "", time.Time{}
}

// Start begins an attempt and leaves it to the Runner. If one is at work here, cmd has to name it: its Run is ended first,
// and if cmd is refused then, it goes on. A *Refused has written nothing.
func (t Turn) Start(ctx context.Context, cmd Command) (record.UUID, error) {
	r := t.r
	ctl, err := r.controller(ctx)
	if err != nil {
		return record.UUID{}, err
	}
	old, err := r.interrupt(ctx, func(j *job) error {
		if !slices.Contains(cmd.Supersedes, j.attempt.ID()) {
			var l lines
			l.add(BlockAttempt, "let that attempt go on, or name it to give it up", "attempt %s is at work at this node", j.attempt.ID())
			return &Refused{Lines: l}
		}
		return nil
	})
	if err != nil {
		return record.UUID{}, err
	}
	a, release, err := r.begin(ctx, ctl, cmd, old)
	if err != nil {
		r.goesOn(old)
		return record.UUID{}, err
	}
	r.launch(&job{attempt: a, release: release})
	return a.ID(), nil
}

// Reread opens the logs, unless they are open, and shows what they say now, as a command does that finds no attempt at work. It
// is for one that is refused before: a person may have moved what was damaged. What fails is in At.
func (t Turn) Reread(ctx context.Context) {
	r := t.r
	r.mu.Lock()
	works := r.job != nil
	r.mu.Unlock()
	if works || r.cfg.Open == nil {
		return
	}
	if _, err := r.controller(ctx); err == nil {
		r.lookBack(ctx)
	}
}

// begin is Start with the rights for it. After an error the attempt before, if it is still the current one, has the rights.
func (r *Runner) begin(ctx context.Context, ctl *Controller, cmd Command, old *job) (*Attempt, func() error, error) {
	release, err := r.cfg.Rights.Replace(ctx, cmd.Volume)
	if err != nil {
		if old == nil {
			r.lookBack(ctx)
		}
		return nil, nil, err
	}
	a, err := ctl.Start(ctx, cmd)
	if err == nil && ctx.Err() != nil { // whoever gave the command was told that it is unknown: then nobody is asked for it
		err = fmt.Errorf("takeover: attempt %v began too late, and nobody runs it: %w", a.ID(), context.Cause(ctx))
	}
	if err == nil {
		return a, release, nil
	}
	if old != nil && old.attempt.isCurrent() {
		old.release = release
		return nil, nil, err
	}
	refused := errors.As(err, new(*Refused))
	if !refused {
		r.forget(old)
	}
	r.lookBack(ctx) // also behind a refusal: the first look at the logs can have failed
	if !refused {
		r.failed(err)
	}
	return nil, nil, errors.Join(err, release())
}

// forget is for an attempt that another one took the place of.
func (r *Runner) forget(j *job) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if j != nil && r.job == j {
		r.job, r.at.Runs = nil, false
	}
}

// End gives the attempt up, and says where it stands. The Runner ends its Run first.
func (t Turn) End(ctx context.Context, volume, attempt record.UUID) (Stand, error) {
	r := t.r
	ctl, err := r.controller(ctx)
	if err != nil {
		return Stand{}, err
	}
	old, err := r.interrupt(ctx, func(j *job) error {
		if j.attempt.ID() != attempt {
			return fmt.Errorf("%w: attempt %s is at work here", ErrNoAttempt, j.attempt.ID())
		}
		j.givenUp = true
		return nil
	})
	if err != nil {
		return Stand{}, err
	}
	s, err := ctl.End(ctx, volume, attempt)
	if err != nil {
		if old != nil { // nobody runs it, though the log does not have its end
			r.failed(err)
		}
		return s, err
	}
	if old != nil {
		r.forget(old)
		err = old.release()
	}
	r.lookBack(ctx)
	return s, err
}

// interrupt ends the Run of the attempt that is at work, if may allows it, and waits until it has returned. Nil is none.
func (r *Runner) interrupt(ctx context.Context, may func(*job) error) (*job, error) {
	r.mu.Lock()
	j := r.job
	var err error
	if j != nil {
		err = may(j)
	}
	r.mu.Unlock()
	if j == nil || err != nil {
		return nil, err
	}
	j.stop()
	t := r.cfg.Clock.NewTimer(r.cfg.Patience)
	defer t.Stop()
	select {
	case <-j.done:
		return j, nil
	default:
	}
	select {
	case <-j.done:
		return j, nil
	case <-ctx.Done():
	case <-t.C():
	}
	return nil, fmt.Errorf("%w: attempt %s was told to stop, and nothing was begun or ended. Give the command again once the disk returns", ErrHangs, j.attempt.ID())
}

// goesOn runs an attempt again after the command that was to replace it came to nothing.
func (r *Runner) goesOn(j *job) {
	if j == nil || j.givenUp || !j.attempt.isCurrent() {
		return
	}
	r.launch(&job{attempt: j.attempt, release: j.release})
}

// launch starts the one goroutine that calls Run.
func (r *Runner) launch(j *job) {
	ctx, stop := context.WithCancel(r.life)
	j.stop, j.done = stop, make(chan struct{})
	r.mu.Lock()
	defer r.mu.Unlock()
	r.job, r.at.Runs, r.at.Open = j, true, nil
	if id := j.attempt.ID(); r.at.Stand.Attempt != id {
		r.stands(Stand{Attempt: id, Step: "D1"})
	}
	r.work.Go(func() {
		defer close(j.done)
		defer stop()
		r.run(ctx, j)
	})
}

// run calls Run again after an error, until the attempt has ended for good or ctx has. An attempt that was replaced
// is never run again, and one of an earlier launch never comes here.
func (r *Runner) run(ctx context.Context, j *job) {
	for pause := firstPause; ; pause = min(2*pause, mostPause) {
		s, err := j.attempt.Run(ctx)
		if err == nil || errors.Is(err, ErrNotCurrent) {
			r.over(j, s, err)
			return
		}
		if ctx.Err() == nil {
			r.failed(err)
			t := r.cfg.Clock.NewTimer(pause)
			select {
			case <-ctx.Done():
			case <-t.C():
			}
			t.Stop()
		}
		if ctx.Err() != nil {
			r.mu.Lock()
			r.at.Runs = false
			r.mu.Unlock()
			return
		}
	}
}

func (r *Runner) over(j *job, s Stand, err error) {
	if e := j.release(); e != nil {
		err = errors.Join(err, e)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.job == j {
		r.job = nil
	}
	r.at.Runs = false
	if s.Attempt == j.attempt.ID() {
		r.stands(s)
	}
	if err != nil {
		r.fails(err)
	}
}

// Stop is the end of the daemon: no command is taken any more, the one at work and the Run of the attempt are told to
// end, and Stop waits for them, but no longer than within. After an error, ErrHangs, nothing that they use may be closed.
func (r *Runner) Stop(within time.Duration) error {
	r.mu.Lock()
	r.ended = true
	r.mu.Unlock()
	r.end()
	done := make(chan struct{})
	go func() { defer close(done); r.work.Wait() }()
	t := time.NewTimer(within)
	defer t.Stop()
	select {
	case <-done:
	case <-t.C:
		return fmt.Errorf("%w: the controller of a takeover", ErrHangs)
	}
	r.mu.Lock()
	j := r.job
	r.mu.Unlock()
	if j != nil {
		return j.release()
	}
	return nil
}
