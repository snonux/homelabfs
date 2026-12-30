package takeover

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
)

// lease is what opens the client of a seat, with the client that it opened last.
type lease struct {
	*Rights
	mu     sync.Mutex // an opening can go on behind the command that began it
	opened []*client
	err    error
	as     coord.Capability
	check  func() error // instead of what etcd says
}

type leased struct {
	*client
	l *lease
}

func (c leased) CheckController(ctx context.Context, v record.UUID) error {
	if c.l.check != nil {
		return c.l.check()
	}
	return c.client.CheckController(ctx, v)
}

// withRights gives every seat of w a client only while a command has one.
func (w *world) withRights() *lease {
	l := &lease{as: coord.Controller}
	l.Rights = NewRights(func(ctx context.Context) (RightsClient, error) {
		if ctx.Done() != nil {
			w.t.Error("the end of the command would end the client of its attempt")
		}
		if l.err != nil {
			return nil, l.err
		}
		c := &client{MemoryClient: w.connect(l.as)}
		l.mu.Lock()
		defer l.mu.Unlock()
		l.opened = append(l.opened, c)
		return leased{c, l}, nil
	})
	w.rights = func(*seat) EtcdClient { return l.Rights }
	return l
}

func (l *lease) begin(t *testing.T) (end func() error) {
	t.Helper()
	end, err := l.Begin(t.Context(), id(volume))
	if err != nil {
		t.Fatal(err)
	}
	return end
}

// Without a client every call is an error that nobody waits for: a command writes nothing, and an attempt
// does not end by it.
func TestWithoutRightsNothingWaits(t *testing.T) {
	w := newWorld(t)
	l := w.withRights()
	s := w.atC()
	s.disk.Left = 1000
	if a, err := s.Start(t.Context(), w.command()); a != nil || !errors.Is(err, ErrNoRights) || s.disk.Left != 1000 {
		t.Fatalf("a command: %v, %v, %d writes", a, err, 1000-s.disk.Left)
	}
	for name, call := range map[string]func() error{
		"GetPolicy":      func() error { _, err := l.GetPolicy(t.Context()); return err },
		"Observe":        func() error { _, err := l.Observe(t.Context(), id(volume)); return err },
		"GetReservation": func() error { _, err := l.GetReservation(t.Context(), id(volume)); return err },
		"GetAttempt":     func() error { _, err := l.GetAttempt(t.Context(), id(9)); return err },
		"Reserve":        func() error { _, err := l.Reserve(t.Context(), coord.ReserveRequest{}); return err },
	} {
		if err := call(); !errors.Is(err, ErrNoRights) || noAnswer(err) || errors.Is(err, coord.ErrNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
	s.disk.Left = -1
	end := l.begin(t)
	a := s.start(w.command())
	if err := end(); err != nil {
		t.Fatal(err)
	}
	if at, err := a.Run(t.Context()); !errors.Is(err, ErrNoRights) || at.Over || s.clock.waits != 0 || len(w.asked) != 0 {
		t.Fatalf("%+v, %v, %d waits", at, err, s.clock.waits)
	}
	l.begin(t)
	if got := s.run(a); got != atD5 {
		t.Fatal(got)
	}
}

// One Controller for a launch: a second command gets another client in the same one, so the attempt that it
// replaced is not the current one any more.
func TestEachCommandHasItsClient(t *testing.T) {
	w := newWorld(t)
	l := w.withRights()
	s := w.atC()
	end := l.begin(t)
	first := s.start(w.command())
	tried := 0
	l.opened[0].before = func(string) {
		tried++
		if err := end(); !errors.Is(err, ErrRuns) {
			t.Errorf("the client was taken from an attempt at work: %v", err)
		}
		if _, err := l.Begin(t.Context(), id(volume)); !errors.Is(err, ErrRuns) {
			t.Errorf("a second command has a client: %v", err)
		}
	}
	if got := s.run(first); got != atD5 || tried == 0 {
		t.Fatal(got, tried)
	}
	l.opened[0].before = nil
	for range 2 {
		if err := end(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := l.opened[0].GetPolicy(t.Context()); !errors.Is(err, coord.ErrUnavailable) {
		t.Fatalf("the client is open: %v", err)
	}
	if got := s.run(first); got != atD5 {
		t.Fatalf("an end needs no client: %s", got)
	}
	l.begin(t)
	cmd := w.command()
	cmd.Supersedes = []record.UUID{first.ID()}
	second := s.start(cmd)
	if err := end(); err != nil { // that of the first command again
		t.Fatal(err)
	}
	if _, err := first.Run(t.Context()); !errors.Is(err, ErrNotCurrent) {
		t.Fatal(err)
	}
	if got := s.run(second); got != atD5 || len(l.opened) != 2 || len(w.steps(first.ID())) != 4 {
		t.Fatalf("%s, %d clients, %v", got, len(l.opened), w.asked)
	}
	if _, err := New(s.cfg); err == nil {
		t.Fatal("a second controller has the same rights")
	}
}

// A certificate that gives no rights is refused by name, before the look. Nothing is written, the client is closed, and
// the next command tries again.
func TestRightsAreAskedForFirst(t *testing.T) {
	const tls = coord.RefusedTLS("etcd refuses this node's certificate: expired")
	for what, c := range map[string]struct {
		set  func(*lease)
		want string
	}{
		"no file":              {func(l *lease) { l.err = errors.New("no such file") }, BlockNoClient},
		"no right":             {func(l *lease) { l.as = coord.Daemon }, BlockEtcdDenied},
		"no TLS":               {func(l *lease) { l.check = func() error { return fmt.Errorf("%w: %w", coord.ErrUnavailable, tls) } }, BlockNoClient},
		"a daemon with rights": {func(l *lease) { l.check = func() error { return fmt.Errorf("x: %w", coord.ErrMayWrite) } }, BlockDaemonWrites},
		"no answer":            {func(l *lease) { l.check = func() error { return coord.ErrUnavailable } }, BlockEtcdAnswer},
		"not to be read":       {func(l *lease) { l.check = func() error { return errors.New("bytes") } }, BlockEtcdRead},
	} {
		w := newWorld(t)
		l := w.withRights()
		s := w.atC()
		s.disk.Left = 1000
		before := w.etcd.SaveRevision().Revision()
		c.set(l)
		end, err := l.Begin(t.Context(), id(volume))
		if end != nil || !slices.Equal(names(err), []string{c.want}) {
			t.Errorf("%s: %v", what, err)
		}
		safeAdvice(t, err)
		if _, err := s.Start(t.Context(), w.command()); !errors.Is(err, ErrNoRights) {
			t.Errorf("%s: a command has a client: %v", what, err)
		}
		if s.disk.Left != 1000 || w.etcd.SaveRevision().Revision() != before {
			t.Errorf("%s: something was written", what)
		}
		for _, o := range l.opened {
			if _, err := o.GetPolicy(t.Context()); !errors.Is(err, coord.ErrUnavailable) {
				t.Errorf("%s: the client stays open: %v", what, err)
			}
		}
		s.disk.Left, l.err, l.check, l.as = -1, nil, nil, coord.Controller
		l.begin(t)
		if got := s.run(s.start(w.command())); got != atD5 {
			t.Errorf("%s: afterwards %s", what, got)
		}
	}
}

// A caller that leaves is no refusal, and leaves no client behind.
func TestACallerLeavesWhileRightsAreAskedFor(t *testing.T) {
	w := newWorld(t)
	l := w.withRights()
	ctx, cancel := context.WithCancel(t.Context())
	l.check = func() error { cancel(); return coord.ErrUnavailable }
	for range 2 { // while it asks, and before
		if end, err := l.Begin(ctx, id(volume)); end != nil || !errors.Is(err, context.Canceled) || names(err) != nil {
			t.Fatal(err)
		}
	}
	if len(l.opened) != 1 {
		t.Fatalf("%d clients", len(l.opened))
	}
	l.check = nil
	l.begin(t)
}

// While one command opens its client, which reads files, another one is told so and does not wait.
func TestTwoCommandsBeginAtOnce(t *testing.T) {
	w := newWorld(t)
	l := w.withRights()
	in, out := make(chan struct{}), make(chan struct{})
	l.check = func() error { close(in); <-out; return nil }
	done := make(chan error)
	go func() { _, err := l.Begin(context.Background(), id(volume)); done <- err }()
	<-in
	if _, err := l.Begin(t.Context(), id(volume)); !errors.Is(err, ErrRuns) {
		t.Error(err)
	}
	if _, err := l.GetPolicy(t.Context()); !errors.Is(err, ErrNoRights) {
		t.Errorf("a client that was not checked is in use: %v", err)
	}
	close(out)
	if err := <-done; err != nil || len(l.opened) != 1 {
		t.Fatal(err, len(l.opened))
	}
}

var _ participant.Attempts = (*Rights)(nil)

// Replace is for a command over an attempt that has a client: only a new one with the rights takes its place, and none while
// the attempt is at work.
func TestAClientIsReplacedOnlyByOneWithRights(t *testing.T) {
	w := newWorld(t)
	l := w.withRights()
	old := l.begin(t)
	l.as = coord.Daemon
	if _, err := l.Replace(t.Context(), id(volume)); !slices.Equal(names(err), []string{BlockEtcdDenied}) {
		t.Fatal(err)
	}
	if _, err := l.GetPolicy(t.Context()); err != nil {
		t.Fatalf("the old client is gone: %v", err)
	}
	l.as = coord.Controller
	done, err := l.use()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Replace(t.Context(), id(volume)); !errors.Is(err, ErrRuns) || len(l.opened) != 2 {
		t.Fatal(err)
	}
	done()
	end, err := l.Replace(t.Context(), id(volume))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.opened[0].GetPolicy(t.Context()); !errors.Is(err, coord.ErrUnavailable) {
		t.Fatalf("the old client is open: %v", err)
	}
	if err := old(); err != nil {
		t.Fatal(err)
	}
	if _, err := l.GetPolicy(t.Context()); err != nil {
		t.Fatalf("the end of the old command took the new client: %v", err)
	}
	if err := end(); err != nil {
		t.Fatal(err)
	}
}
