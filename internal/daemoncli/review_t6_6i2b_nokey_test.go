package daemoncli

// Review of T6 slice 6i-2b (936f3379): the end of a daemon without all_origin_takeover, whose dial loop has a
// goroutine of its own now. The file stands alone, so that it also runs on the main of before. See
// REVIEW-ad5-t6-4.md, part 17.

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/vfs"
)

type stuckGrants struct {
	hang        atomic.Bool
	inside, let chan struct{}
}

func (g *stuckGrants) GetGrant(context.Context, fsapi.UUID) (coord.Allocation, error) {
	if g.hang.Load() {
		g.inside <- struct{}{}
		<-g.let
	}
	return coord.Allocation{}, coord.ErrUnavailable
}

type orderedClose func() error

func (c orderedClose) Close() error { return c() }

// The end comes while the dial loop is in an install. Nothing is closed under it; once it is through the
// admin socket goes first, then the node, then the journals. The same with an idle dial loop.
func TestReviewT66i2bTheOrderOfTheEndWithoutTheKey(t *testing.T) {
	for _, busy := range []bool{true, false} {
		s := newServeCluster(t)
		opts, grants := takeoverOptions(), &stuckGrants{inside: make(chan struct{}, 1), let: make(chan struct{})}
		opts.assemble = func(_ Config, _ *vfs.OS, r *normalnode.ReplicationConfig) {
			if r.Takeover != nil {
				t.Error("the key is on")
			}
			r.Promises.Grants = grants
		}
		takeoverKeys(t, newEtcdPKI(t), closedEndpoint(t))(&s.configs[0])
		s.configs[0].AllOriginTakeover = false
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
		status := func() error {
			_, err := admin.Call(context.Background(), filepath.Join(c.ControlDir, serveAdminSocket), admin.Request{Version: 1, Operation: "replication-lag"})
			if err != nil && strings.Contains(err.Error(), "replication lag unavailable") {
				return nil // the socket answers: no authority yet
			}
			return err
		}
		journals := func() error { _, err := serve.journal.Space(context.Background()); return err }
		var closed []string
		if err := serve.node.Attach(orderedClose(func() error {
			if status() == nil {
				closed = append(closed, "node before socket")
			}
			if journals() != nil {
				closed = append(closed, "node after journals")
			}
			closed = append(closed, "node")
			return nil
		})); err != nil {
			t.Fatal(err)
		}
		if busy {
			grants.hang.Store(true)
			soloAuthority(t, s, 0)
		}
		done := make(chan error, 1)
		go func() { done <- serve.run(ctx) }()
		if busy {
			<-grants.inside
			cancel()
			select {
			case err := <-done:
				t.Fatalf("the end does not wait for the install: %v", err)
			case <-time.After(300 * time.Millisecond):
			}
			if err := errors.Join(status(), journals()); err != nil {
				t.Fatalf("closed under an install: %v", err)
			}
			grants.hang.Store(false)
			close(grants.let)
		} else {
			time.Sleep(3 * opts.tick)
			cancel()
		}
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(time.Minute):
			t.Fatal("the daemon does not end")
		}
		if !slices.Equal(closed, []string{"node"}) || status() == nil || journals() == nil {
			t.Fatalf("busy %v: %v, socket %v, journals %v", busy, closed, status(), journals())
		}
	}
}
