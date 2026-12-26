package daemoncli

// Review of T6 slice 6i-3, C78 (865110e5): the end of a daemon that is still at its start. See REVIEW-ad5-t6-4.md, part 18.

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/vfs"
)

// atItsStart is a daemon whose start has an authority and hangs at its floor, and is told to end there.
func atItsStart(t *testing.T, key bool, timeout time.Duration) (opts serveOptions, grants *hungGrants, says *syncBuffer, done chan error, began time.Time) {
	t.Helper()
	s := newServeCluster(t)
	opts, grants = takeoverOptions(), &hungGrants{inside: make(chan struct{}, 9), let: make(chan struct{}, 9)}
	opts.timeout = timeout
	opts.assemble = func(_ Config, _ *vfs.OS, r *normalnode.ReplicationConfig) { r.Promises.Grants = grants }
	takeoverKeys(t, newEtcdPKI(t), closedEndpoint(t))(&s.configs[0])
	s.configs[0].AllOriginTakeover = key
	writeAllOrigin(t, configName(s.configs[0]), s.configs[0])
	c, err := loadConfig(t.Context(), configName(s.configs[0]))
	if err != nil {
		t.Fatal(err)
	}
	first, err := startReplicationServe(t.Context(), c, slog.New(slog.DiscardHandler), opts)
	if err != nil {
		t.Fatal(err)
	}
	s.serves[0] = first
	soloAuthority(t, s, 0)
	s.serves[0] = nil
	if err := first.closeJournal(errors.Join(first.admin.close(), first.node.Close())); err != nil {
		t.Fatal(err)
	}
	grants.hang.Store(true)
	says, done = &syncBuffer{}, make(chan error, 1)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	go func() { done <- serveUntil(ctx, c, slog.New(slog.NewTextHandler(says, nil)), opts) }()
	<-grants.inside
	cancel()
	return opts, grants, says, done, time.Now()
}

// The start hangs for most of the limit and then comes back. It ends there: no loop begins that would try
// again and have a limit of its own, nothing is said of a disk, and the next start finds all closed.
func TestReviewT66i3AStartThatComesBackInTime(t *testing.T) {
	// The limit is two thirds of the timeout: a loaded machine has 5 s to come back within it. With a
	// timeout of 2 s it had a third of a second.
	opts, grants, says, done, began := atItsStart(t, true, 30*time.Second)
	time.Sleep(time.Until(began.Add(opts.timeout / 2)))
	grants.let <- struct{}{}
	select {
	case <-grants.inside:
		t.Error("it tries again after its end")
		grants.hang.Store(false)
		grants.let <- struct{}{}
	case err := <-done:
		if !errors.Is(err, context.Canceled) || errors.Is(err, normalnode.ErrOwnWork) || strings.Contains(says.String(), endsAsItIs) {
			t.Fatalf("%v: %s", err, says.String())
		}
	case <-time.After(time.Minute):
		t.Fatal("neither a try nor an end")
	}
}

// Without the key the end waits for the start as long as that takes, as before C78, and says nothing of a disk.
func TestReviewT66i3AStartWithoutTheKeyHasNoLimit(t *testing.T) {
	opts, grants, says, done, began := atItsStart(t, false, 2*time.Second)
	select {
	case err := <-done:
		t.Fatalf("it ended after %v: %v", time.Since(began), err)
	case <-time.After(opts.timeout):
	}
	grants.hang.Store(false)
	grants.let <- struct{}{}
	select {
	case err := <-done:
		if errors.Is(err, normalnode.ErrOwnWork) || strings.Contains(says.String(), endsAsItIs) {
			t.Fatalf("%v: %s", err, says.String())
		}
		t.Logf("it ended with %v", err)
	case <-time.After(time.Minute):
		t.Fatal("no end")
	}
}
