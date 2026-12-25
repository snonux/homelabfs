package daemoncli

// Review of T6 slice 6i-2b (936f3379): the end of the daemon, and C76. "Shows" in a name: it passes while
// its finding is open. See REVIEW-ad5-t6-4.md, part 17.

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/vfs"
)

// C76 from many readers: while an opening hangs, each read that fails says so once it took openingWait, also
// one on a client that came in between. Reads that are answered say nothing. Once the opening has ended,
// with a client or without, nobody speaks of it any more; and the next one counts from its own begin.
func TestReviewT66i2bAnOpeningIsToldAsLongAsItLasts(t *testing.T) {
	for _, works := range []bool{false, true} {
		var since time.Time // the begin of the opening, or a little later
		begun, let := make(chan struct{}, 9), make(chan struct{}, 9)
		away := &scriptedGrants{t: t, err: coord.ErrUnavailable}
		g := &reopeningGrants{client: away, open: func() (grantClient, error) {
			begun <- struct{}{}
			<-let
			if works {
				return &scriptedGrants{t: t, err: coord.ErrUnavailable}, nil
			}
			return nil, errors.New("no certificate")
		}}
		round := func(what string, want bool) {
			t.Helper()
			var wg sync.WaitGroup
			for range 5 {
				wg.Go(func() {
					_, err := g.GetGrant(t.Context(), uuidN(7))
					if !want && time.Since(since) > openingWait*3/4 {
						return // a machine under load: nothing can be said
					}
					if !errors.Is(err, coord.ErrUnavailable) || strings.Contains(err.Error(), "has not ended in") != want {
						t.Errorf("works %v, %s: %v", works, what, err)
					}
				})
			}
			wg.Wait()
		}
		first := make(chan error, 1)
		go func() { _, err := g.GetGrant(t.Context(), uuidN(7)); first <- err }()
		<-begun
		since = time.Now()
		round("at once", false)
		if err := <-first; !strings.Contains(err.Error(), "takes longer than this read") {
			t.Fatal(err)
		}
		round("late", true)
		round("later", true)
		if _, err := (&reopeningGrants{client: &scriptedGrants{t: t}, opening: true}).GetGrant(t.Context(), uuidN(7)); err != nil {
			t.Fatalf("a read that is answered: %v", err)
		}
		let <- struct{}{}
		for by := time.Now().Add(20 * time.Second); ; time.Sleep(time.Millisecond) {
			g.mu.Lock()
			opening := g.opening
			g.mu.Unlock()
			if !opening {
				break
			}
			if time.Now().After(by) {
				t.Fatal("the opening does not end")
			}
		}
		go func() { _, err := g.GetGrant(t.Context(), uuidN(7)); first <- err }() // it begins the next one
		<-begun
		since = time.Now()
		round("a new opening", false)
		if err := g.Close(); err != nil {
			t.Fatal(err)
		}
		let <- struct{}{}
		if err := <-first; err == nil {
			t.Fatal("an answer of an etcd that is away")
		}
		if _, err := g.GetGrant(t.Context(), uuidN(7)); !strings.Contains(err.Error(), "this daemon ends") || strings.Contains(err.Error(), "opening") {
			t.Fatalf("after the end: %v", err)
		}
	}
}

// Finding 76. The end of the daemon is bounded beside a step at a disk that hangs, but not beside the write
// of the startup floor or an install at that very disk: those are the dial loop's, no step runs, and the end
// waits for that loop without a limit. A read of etcd without an end stands for that write here.
func TestReviewT66i2bShowsAnEndThatWaitsForTheDialLoop(t *testing.T) {
	s := newServeCluster(t)
	opts, grants := takeoverOptions(), &hungGrants{inside: make(chan struct{}, 1), let: make(chan struct{})}
	opts.assemble = func(_ Config, _ *vfs.OS, r *normalnode.ReplicationConfig) { r.Promises.Grants = grants }
	takeoverKeys(t, newEtcdPKI(t), closedEndpoint(t))(&s.configs[0])
	writeAllOrigin(t, configName(s.configs[0]), s.configs[0])
	c, err := loadConfig(t.Context(), configName(s.configs[0]))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	serve, err := startReplicationServe(ctx, c, slog.New(slog.DiscardHandler), opts)
	if err != nil {
		t.Fatal(err)
	}
	s.serves[0] = serve
	grants.hang.Store(true)
	soloAuthority(t, s, 0)
	done := make(chan error, 1)
	go func() { done <- serve.run(ctx) }()
	<-grants.inside
	cancel()
	ask := opts.timeout * 2 / 3
	select {
	case err := <-done:
		t.Fatalf("CURED? the daemon ended: %v; turn this test round", err)
	case <-time.After(2 * ask):
	}
	grants.hang.Store(false)
	close(grants.let)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Minute):
		t.Fatal("the daemon does not end")
	}
}
