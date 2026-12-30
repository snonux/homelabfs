package takeover

import (
	"context"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

const patience = 7 * time.Second

// beat is the clock of a Runner: its pauses are over at once and are written down, and the patience is over if hangs.
type beat struct {
	clock
	mu      sync.Mutex
	pauses  []time.Duration
	hangs   bool
	onPause func(n int)
}

func (b *beat) NewTimer(d time.Duration) transport.Timer {
	b.mu.Lock()
	defer b.mu.Unlock()
	t := make(timer, 1)
	if d != patience {
		b.pauses = append(b.pauses, d)
		if b.onPause != nil {
			b.onPause(len(b.pauses))
		}
	}
	if d != patience || b.hangs {
		t <- time.Now()
	}
	return t
}

// loses makes the patience of every command run out at once.
func (b *beat) loses(yes bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.hangs = yes
}

// stall is a disk that does not return from a new directory or file as long as block is there.
type stall struct {
	*vfstest.Cut
	mu    sync.Mutex
	skip  int // calls that return before one hangs
	block chan struct{}
	stuck chan struct{} // closed once somebody hangs
}

func (s *stall) hang(skip int) (end func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.skip = skip
	block := make(chan struct{})
	s.block, s.stuck = block, make(chan struct{})
	return sync.OnceFunc(func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.block = nil
		close(block)
	})
}

func (s *stall) wait() {
	s.mu.Lock()
	block := s.block
	if s.skip--; s.skip >= 0 {
		block = nil
	}
	if block != nil {
		select {
		case <-s.stuck:
		default:
			close(s.stuck)
		}
	}
	s.mu.Unlock()
	if block != nil {
		<-block
	}
}

func (s *stall) Mkdir(ctx context.Context, name string, mode fs.FileMode) error {
	s.wait()
	return s.Cut.Mkdir(ctx, name, mode)
}

func (s *stall) Rename(ctx context.Context, from, to string) error {
	s.wait()
	return s.Cut.Rename(ctx, from, to)
}

// SyncDir hangs behind the sync, so whoever waits for it may be gone and have what they wanted.
func (s *stall) SyncDir(ctx context.Context, name string) error {
	err := s.Cut.SyncDir(ctx, name)
	s.wait()
	return err
}

// runs is a daemon as far as a Runner sees one.
type runs struct {
	*Runner
	t     *testing.T
	w     *world
	l     *lease
	disk  *stall
	beat  *beat
	seat  *seat // the last one that was opened
	opens int
}

func (w *world) runner(self record.Launch, disk *vfstest.Cut) *runs {
	w.t.Helper()
	x := &runs{t: w.t, w: w, l: w.withRights(), disk: &stall{Cut: disk}, beat: &beat{}}
	var err error
	x.Runner, err = NewRunner(w.t.Context(), RunnerConfig{Rights: x.l.Rights, Volume: id(volume), Clock: x.beat, Patience: patience,
		Open: func(ctx context.Context, progress func(Stand)) (*Controller, error) {
			x.opens++
			s, err := w.open(ctx, self, disk, x.disk, progress)
			if err != nil {
				return nil, err
			}
			x.seat = s
			return s.Controller, nil
		}})
	if err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() { _ = x.Stop(time.Minute) })
	return x
}

func (w *world) runnerAtC() *runs {
	return w.runner(launch(nodeC, lifeC), newDisk(w.t, 2, vfs.Lose, vfs.Lose))
}

func (x *runs) give(cmd Command) (record.UUID, error) {
	return Do(x.t.Context(), x.Runner, "takeover-start", func(ctx context.Context, t Turn) (record.UUID, error) { return t.Start(ctx, cmd) })
}

func (x *runs) giveUp(attempt record.UUID) (Stand, error) {
	return Do(x.t.Context(), x.Runner, "takeover-end", func(ctx context.Context, t Turn) (Stand, error) { return t.End(ctx, id(volume), attempt) })
}

func (x *runs) begins(cmd Command) record.UUID {
	x.t.Helper()
	a, err := x.give(cmd)
	if err != nil {
		x.t.Fatal(err)
	}
	return a
}

// until waits for what the status shows. It is polled, as a person does.
func (x *runs) until(what string, ok func(At) bool) At {
	x.t.Helper()
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(time.Millisecond) {
		at := x.At()
		if ok(at) {
			return at
		}
		if time.Now().After(end) {
			x.t.Fatalf("never %s: %+v", what, at)
		}
	}
}

func (x *runs) idle() At {
	x.t.Helper()
	return x.until("at rest", func(a At) bool { return !a.Runs && a.Command == "" })
}

// closed is whether no client of etcd is left open. One that was opened for a command that had left is closed a moment later.
func (x *runs) closed() bool {
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		x.l.mu.Lock()
		left := slices.ContainsFunc(x.l.opened, func(c *client) bool { _, err := c.GetPolicy(x.t.Context()); return err == nil })
		x.l.mu.Unlock()
		if !left || time.Now().After(end) {
			return !left
		}
	}
}

// mute lets node n give no answer until the end is called.
func (w *world) mute(n byte) (end func()) {
	set := func(f func(participant.Request) any) {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.nodes[id(n)].reply = f
	}
	set(func(participant.Request) any { return errors.New("cut") })
	return func() { set(nil) }
}

func inAWait(a At) bool { return a.Runs && a.Stand.Hold == transition.Waiting }

// A command returns with the attempt, and the Runner brings it to D5 and gives the rights back.
func TestTheRunnerGoesOn(t *testing.T) {
	x := newWorld(t).runnerAtC()
	if at := x.At(); at.Runs || at.Open != nil || at.Stand.Attempt.Valid() || at.Command != "" {
		t.Fatalf("%+v", at)
	}
	a := x.begins(x.w.command())
	at := x.idle()
	if at.Stand.Attempt != a || at.Stand.Name() != atD5 || !at.Stand.Over || len(at.Stand.Stopped) != 2 || at.Since.IsZero() || at.LastErr != nil || !x.closed() {
		t.Fatalf("%+v", at)
	}
	if len(x.beat.pauses) != 0 || x.opens != 1 {
		t.Fatal(x.beat.pauses, x.opens)
	}
}

// After an error Run is called again, after 1 s and then twice as long, up to 30 s. The status has the error.
func TestRunIsCalledAgainAfterAnError(t *testing.T) {
	w := newWorld(t)
	x := w.runnerAtC()
	const fails = 7
	x.beat.onPause = func(n int) {
		if at := x.At(); at.LastErr == nil || at.ErrAt.IsZero() || !at.Runs {
			t.Errorf("pause %d: %+v", n, at)
		}
		if n == fails {
			x.disk.Left = -1
		}
	}
	once := sync.OnceFunc(func() { x.disk.Left = 0 })
	w.nodes[id(nodeB)].onAsk = func(participant.Request) { once() }
	a := x.begins(w.command())
	if at := x.idle(); at.Stand.Name() != atD5 || at.Stand.Attempt != a {
		t.Fatalf("%+v", at)
	}
	if s := time.Second; !slices.Equal(x.beat.pauses, []time.Duration{s, 2 * s, 4 * s, 8 * s, 16 * s, 30 * s, 30 * s}) {
		t.Fatal(x.beat.pauses)
	}
}

// A wait has its step, who is waited for and why, and one begin, however often it is tried.
func TestTheStatusOfAWait(t *testing.T) {
	w := newWorld(t)
	x := w.runnerAtC()
	speak := w.mute(nodeB)
	a := x.begins(w.command())
	first := x.until("waiting", inAWait)
	if s := first.Stand; s.Attempt != a || s.Step != "D3" || s.Reason != "no-answer:"+id(nodeB).String() || !strings.Contains(s.Detail, "did not answer") || !slices.Contains(s.Stopped, id(nodeB)) || s.Over || s.Person {
		t.Fatalf("%+v", s)
	}
	asked := func() int { w.mu.Lock(); defer w.mu.Unlock(); return len(w.asked) }
	for n := asked(); asked() == n; {
		time.Sleep(time.Millisecond)
	}
	if at := x.At(); !inAWait(at) || !at.Since.Equal(first.Since) || at.Stand.Step != "D3" {
		t.Fatalf("%+v, before it was %+v", at, first)
	}
	speak()
	if at := x.idle(); at.Stand.Name() != atD5 || !at.Since.After(first.Since) {
		t.Fatalf("%+v", at)
	}
}

// takeover-end gives a waiting attempt up. It stays over, the volume stays with it, and the next command has to name it.
func TestAWaitingAttemptIsEnded(t *testing.T) {
	w := newWorld(t)
	x := w.runnerAtC()
	speak := w.mute(nodeB)
	a := x.begins(w.command())
	x.until("waiting", inAWait)
	if _, err := x.giveUp(id(77)); !errors.Is(err, ErrNoAttempt) || !x.At().Runs {
		t.Fatalf("another attempt: %v", err)
	}
	s, err := x.giveUp(a)
	if err != nil || !s.Over || s.Reason != "ended-by-a-command" || !slices.Contains(s.Stopped, id(nodeB)) || !s.Person {
		t.Fatalf("%+v, %v", s, err)
	}
	if at := x.At(); at.Runs || at.Stand.Name() != s.Name() || !at.Stand.Over || !x.closed() {
		t.Fatalf("%+v", at)
	}
	speak()
	if again, err := x.giveUp(a); err != nil || again.Name() != s.Name() {
		t.Fatalf("a second time: %+v, %v", again, err)
	}
	if _, err := x.give(w.command()); !slices.Equal(names(err), []string{BlockAttempt}) || !x.closed() {
		t.Fatal(err)
	}
	b := x.begins(naming(w, nil, a))
	if at := x.idle(); at.Stand.Attempt != b || at.Stand.Name() != atD5 {
		t.Fatalf("%+v", at)
	}
}

// A command over an attempt that waits has to name it. If it is refused the attempt goes on, with its rights.
func TestAWaitingAttemptIsReplaced(t *testing.T) {
	w := newWorld(t)
	x := w.runnerAtC()
	speak := w.mute(nodeB)
	a := x.begins(w.command())
	x.until("waiting", inAWait)
	if _, err := x.give(w.command()); !slices.Equal(names(err), []string{BlockAttempt}) || !x.At().Runs {
		t.Fatal(err)
	}
	wrong := naming(w, nil, a)
	wrong.Authority[0]++
	if _, err := x.give(wrong); len(names(err)) == 0 {
		t.Fatal(err)
	}
	x.l.err = errors.New("no such file")
	if _, err := x.give(naming(w, nil, a)); !slices.Equal(names(err), []string{BlockNoClient}) {
		t.Fatal(err)
	}
	x.l.err = nil
	if at := x.until("waiting again", inAWait); at.Stand.Attempt != a {
		t.Fatalf("%+v", at)
	}
	b := x.begins(naming(w, nil, a))
	speak()
	if at := x.idle(); at.Stand.Attempt != b || at.Stand.Name() != atD5 || !x.closed() {
		t.Fatalf("%+v", at)
	}
	if by, _ := w.reservedBy(); by != b || len(w.steps(b)) != 4 {
		t.Fatal(by, w.steps(b))
	}
}

// The attempt that a refused command left goes on to D5 itself.
func TestARefusedCommandLeavesTheAttempt(t *testing.T) {
	w := newWorld(t)
	x := w.runnerAtC()
	speak := w.mute(nodeB)
	a := x.begins(w.command())
	x.until("waiting", inAWait)
	wrong := naming(w, nil, a)
	wrong.Authority[0]++
	if _, err := x.give(wrong); len(names(err)) == 0 {
		t.Fatal(err)
	}
	speak()
	if at := x.idle(); at.Stand.Attempt != a || at.Stand.Name() != atD5 || !x.closed() {
		t.Fatalf("%+v", at)
	}
}

// The disk hangs under a Run. A command says so and begins nothing, the status still answers, and the end of the daemon
// comes back with the word that nothing may be closed. Once the disk is back the same command works.
func TestTheDiskHangsUnderAnAttempt(t *testing.T) {
	w := newWorld(t)
	x := w.runnerAtC()
	ends := make(chan func(), 1)
	once := sync.OnceFunc(func() { ends <- x.disk.hang(0) })
	w.nodes[id(nodeB)].onAsk = func(participant.Request) { once() }
	a := x.begins(w.command())
	end := <-ends
	defer end()
	<-x.disk.stuck
	x.beat.loses(true)
	if _, err := x.giveUp(a); !errors.Is(err, ErrHangs) {
		t.Fatal(err)
	}
	if _, err := x.give(naming(w, nil, a)); !errors.Is(err, ErrHangs) {
		t.Fatal(err)
	}
	if at := x.At(); at.Stand.Attempt != a || at.Command != "" {
		t.Fatalf("%+v", at)
	}
	x.beat.loses(false)
	end()
	if s, err := x.giveUp(a); err != nil || s.Reason != "ended-by-a-command" || !x.closed() {
		t.Fatalf("%+v, %v", s, err)
	}
}

// The disk hangs under a command. Whoever gave it is told so when their time is over, and nobody else gets a turn before
// it returns. What it began too late is run by nobody.
func TestTheDiskHangsUnderACommand(t *testing.T) {
	w := newWorld(t)
	x := w.runnerAtC()
	end := x.disk.hang(0)
	defer end()
	ctx, leave := context.WithCancel(t.Context())
	go func() { <-x.disk.stuck; leave() }()
	_, err := Do(ctx, x.Runner, "takeover-start", func(ctx context.Context, t Turn) (record.UUID, error) { return t.Start(ctx, w.command()) })
	if !errors.Is(err, ErrHangs) {
		t.Fatal(err)
	}
	if at := x.At(); at.Command != "takeover-start" || at.Begun.IsZero() {
		t.Fatalf("%+v", at)
	}
	if _, err := x.give(w.command()); !errors.Is(err, ErrRuns) || !strings.Contains(err.Error(), "takeover-start") {
		t.Fatal(err)
	}
	if err := x.Stop(time.Millisecond); !errors.Is(err, ErrHangs) {
		t.Fatalf("the daemon may close what the command uses: %v", err)
	}
	end()
	if at := x.idle(); at.LastErr == nil || len(w.asked) != 0 || !x.closed() {
		t.Fatalf("%+v, %v", at, w.asked)
	}
	if err := x.Stop(time.Minute); err != nil {
		t.Fatal(err)
	}
}

// The same at each call of the disk that a command makes, also the last one: the attempt is whole on the disk then, and the
// one who gave the command is gone.
func TestNobodyRunsWhatBeganTooLate(t *testing.T) {
	for skip := 0; ; skip++ {
		w := newWorld(t)
		x := w.runnerAtC()
		end := x.disk.hang(skip)
		ctx, leave := context.WithCancel(t.Context())
		came := make(chan error, 1)
		go func() {
			_, err := Do(ctx, x.Runner, "takeover-start", func(ctx context.Context, t Turn) (record.UUID, error) {
				return t.Start(ctx, w.command())
			})
			came <- err
		}()
		select {
		case <-x.disk.stuck:
			ran := x.At().Runs
			leave()
			end()
			if err := <-came; err == nil && !ran || ran && skip < 5 {
				t.Fatal(skip, err)
			} else if ran {
				return // it was the disk of the attempt
			}
			if at := x.idle(); len(w.asked) != 0 || !x.closed() || at.Runs {
				t.Fatalf("call %d: %+v, %v", skip, at, w.asked)
			}
			if skip > 50 {
				t.Fatal("it hangs without end")
			}
		case err := <-came:
			end()
			leave()
			if err != nil || skip < 5 {
				t.Fatal(skip, err)
			}
			return
		}
	}
}

// The end of the daemon interrupts a Run in a wait and in a pause, and gives the rights back. No command comes after it. The
// next launch shows the attempt, runs nothing, and a command that names it comes to D5.
func TestTheDaemonEndsUnderAnAttempt(t *testing.T) {
	w := newWorld(t)
	disk := newDisk(t, 2, vfs.Lose, vfs.Lose)
	x := w.runner(launch(nodeC, lifeC), disk)
	speak := w.mute(nodeB)
	a := x.begins(w.command())
	x.until("waiting", inAWait)
	if err := x.Stop(time.Minute); err != nil || !x.closed() {
		t.Fatal(err)
	}
	if at := x.At(); at.Runs || at.Stand.Over || at.Stand.Attempt != a {
		t.Fatalf("%+v", at)
	}
	if _, err := x.give(naming(w, nil, a)); !errors.Is(err, ErrEnds) {
		t.Fatal(err)
	}
	if err := x.seat.asks.Close(); err != nil {
		t.Fatal(err)
	}
	disk.Crash()
	speak()
	w.nodes[id(nodeC)].facts.By = launch(nodeC, 90)
	asked := len(w.asked)
	next := w.runner(launch(nodeC, 90), disk)
	at := next.At()
	if at.Runs || !at.Stand.Over || at.Stand.Attempt != a || at.Stand.Name() != "NEEDS_OPERATOR(controller-restarted)" || !slices.Contains(at.Stand.Stopped, id(nodeB)) || len(w.asked) != asked {
		t.Fatalf("%+v", at)
	}
	b := next.begins(naming(w, nil, a))
	if at := next.idle(); at.Stand.Attempt != b || at.Stand.Name() != atD5 {
		t.Fatalf("%+v", at)
	}
}

// A damaged log of the asks at the start: there is no controller, the status names the one directory, and the first command
// after it was moved away opens the log. Before that each command is refused by the same words.
func TestADamagedLogAtTheStart(t *testing.T) {
	w := newWorld(t)
	disk := newDisk(t, 2, vfs.Lose, vfs.Lose)
	x := w.runner(launch(nodeC, lifeC), disk)
	a := x.begins(w.command())
	x.idle()
	if err := errors.Join(x.Stop(time.Minute), x.seat.asks.Close()); err != nil {
		t.Fatal(err)
	}
	dir := "asks-v1/" + id(theCluster).String() + "/" + a.String()
	damage(t, x.seat, dir+"/a00000000000000000002.hfsnask")
	w.nodes[id(nodeC)].facts.By = launch(nodeC, 90)
	next := w.runner(launch(nodeC, 90), disk)
	bad := new(participant.Damaged)
	if at := next.At(); !errors.As(at.Open, &bad) || bad.Path != dir || at.Runs {
		t.Fatalf("%+v", at)
	}
	if _, err := next.give(naming(w, nil, a)); !errors.As(err, &bad) || next.opens != 2 {
		t.Fatal(err, next.opens)
	}
	if err := errors.Join(disk.Rename(t.Context(), dir, "kept"), disk.SyncDir(t.Context(), "asks-v1/"+id(theCluster).String()), disk.SyncDir(t.Context(), ".")); err != nil {
		t.Fatal(err)
	}
	b := next.begins(naming(w, nil, a))
	if at := next.idle(); at.Open != nil || at.Stand.Attempt != b || at.Stand.Name() != atD5 {
		t.Fatalf("%+v", at)
	}
}

// The same damage under a daemon that runs, and an attempt that waits: Run keeps failing by that name. Moved away, a command
// that names the attempt comes to D5 without a restart, and takeover-end alone ends it.
func TestADamagedLogUnderAnAttempt(t *testing.T) {
	for _, only := range []bool{false, true} {
		w := newWorld(t)
		x := w.runnerAtC()
		x.beat.onPause = func(int) { x.disk.Left = -1 }
		speak := w.mute(nodeB)
		a := x.begins(w.command())
		x.until("waiting", inAWait)
		dir := "asks-v1/" + id(theCluster).String() + "/" + a.String()
		// Only a failed write lets the log be read again.
		once := sync.OnceFunc(func() { damage(t, x.seat, dir+"/a00000000000000000002.hfsnask"); x.disk.Left = 0 })
		w.mu.Lock()
		w.nodes[id(nodeB)].onAsk = func(participant.Request) { once() }
		w.mu.Unlock()
		speak()
		bad := new(participant.Damaged)
		x.until("damaged", func(at At) bool { return errors.As(at.LastErr, &bad) })
		if bad.Path != dir {
			t.Fatal(bad)
		}
		if _, err := x.give(naming(w, nil, a)); !errors.As(err, &bad) {
			t.Fatal(err)
		}
		if err := x.disk.Simulator.Rename(t.Context(), dir, "kept"); err != nil {
			t.Fatal(err)
		}
		if only {
			s, err := x.giveUp(a)
			if err != nil || !s.Over || s.Reason != "ask-log-damaged" || !x.closed() {
				t.Fatalf("%+v, %v", s, err)
			}
			continue
		}
		b := x.begins(naming(w, nil, a))
		if at := x.idle(); at.Stand.Attempt != b || at.Stand.Name() != atD5 {
			t.Fatalf("%+v", at)
		}
	}
}

// B is the worse place, so a command there has to say that it is meant. C needs no such word.
func TestTheCommandBelongsToC(t *testing.T) {
	w := newWorld(t)
	cmd := w.command()
	cmd.OnB = false
	b := w.atB()
	b.disk.Left = 1000
	_, err := b.Start(t.Context(), cmd)
	if !slices.Equal(names(err), []string{BlockOnB}) || b.disk.Left != 1000 || !strings.Contains(w.needs(err, BlockOnB), id(nodeC).String()) {
		t.Fatal(err)
	}
	b.disk.Left = -1
	if got := b.run(b.start(w.command())); got != atD5 {
		t.Fatal(got)
	}
	w = newWorld(t)
	if c := w.atC(); c.run(c.start(cmd)) != atD5 {
		t.Fatal("C refuses it")
	}
}
