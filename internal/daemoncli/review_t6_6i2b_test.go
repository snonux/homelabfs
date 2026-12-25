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

// Finding 76, cured (C78). The end of the daemon is bounded beside a write of its own at a disk that hangs too:
// that of the startup floor or an install, which are the dial loop's, or of the start. No step runs then. It
// closes nothing, and the log names what hangs. A read of etcd without an end stands for that write here.
func TestReviewT66i2bAnEndThatDoesNotWaitForTheDialLoop(t *testing.T) {
	for _, atStart := range []bool{false, true} {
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
		var serve *replicationServe
		start := func() {
			if serve, err = startReplicationServe(t.Context(), c, slog.New(slog.DiscardHandler), opts); err != nil {
				t.Fatal(err)
			}
			s.serves[0] = serve
		}
		if start(); atStart { // the next start finds the authority, and hangs before there is a node
			soloAuthority(t, s, 0)
			if err := serve.closeJournal(errors.Join(serve.admin.close(), serve.node.Close())); err != nil {
				t.Fatal(err)
			}
			s.serves[0] = nil
		}
		grants.hang.Store(true)
		var says syncBuffer
		log := slog.New(slog.NewTextHandler(&says, nil))
		done, names := make(chan error, 1), "the startup floor of authority"
		if atStart {
			names = "the start"
			go func() { done <- serveUntil(ctx, c, log, opts) }()
		} else {
			serve.log = log
			soloAuthority(t, s, 0)
			go func() { done <- serve.run(ctx) }()
		}
		<-grants.inside
		began := time.Now()
		cancel()
		select {
		case err = <-done:
		case <-time.After(time.Minute):
			t.Fatal("the daemon does not end")
		}
		if took := time.Since(began); !errors.Is(err, normalnode.ErrOwnWork) || took < opts.timeout*2/3 {
			t.Fatalf("after %v: %v", took, err)
		}
		if log := says.String(); !strings.Contains(log, names) || !strings.Contains(log, "without closing anything") {
			t.Fatalf("%q is not named: %s", names, log)
		}
		if atStart {
			if _, err := startReplicationServe(t.Context(), c, slog.New(slog.DiscardHandler), opts); err == nil {
				t.Fatal("something was closed under the start")
			}
		} else if _, err := serve.journal.Space(t.Context()); err != nil || notInstalled(t, s.configs[0]) == nil {
			t.Fatalf("the journals or the socket are closed: %v", err)
		}
		grants.hang.Store(false)
		close(grants.let)
		if !atStart {
			if err := serve.closeJournal(errors.Join(serve.admin.close(), serve.node.Close())); err != nil {
				t.Fatal(err)
			}
		}
	}
}
