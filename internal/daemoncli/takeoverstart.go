package daemoncli

// all_origin_takeover (task ad5, T6 step 3; docs/spec/Takeover/12-participant-messages.md):
// what a daemon with the key does while it may not install its authority. Off by default.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
)

// startupPauseTicks is the pause between two grant reads of a held node, in ticks of the dial
// loop: 5 s by default.
const startupPauseTicks = 5

// openingWait is how long a read waits for the client that it opens, which is three small files.
// It only serves to tell the error; the opening goes on, and the next read has the client.
const openingWait = 2 * time.Second

// grantClient is what reopeningGrants needs of a coord.Client.
type grantClient interface {
	promise.GrantReader
	participant.Attempts
	Close() error
}

// reopeningGrants takes a new client after each read that etcd did not answer. The library
// waits up to two minutes before it connects again, and a connection whose other end is gone
// can hang for longer: with either, an etcd that is back would be missed. A new client reads
// the certificate files again and knows only the refusals of its own time, so that an old one
// does not count beside a new one.
//
// The startup floor, the status and the askers share it, and nobody waits for the read of
// another (docs/spec/Takeover/16-the-steps-at-a-serving-node.md, "An ask and its time").
type reopeningGrants struct {
	open func() (grantClient, error)

	mu      sync.Mutex // never held over a read, an opening or a Close
	client  grantClient
	reads   map[grantClient]int // the reads that run on each client
	since   time.Time           // when the last opening began
	opening bool                // one opening at a time
	ended   bool
}

// openTakeoverGrants is openGrants with the key. The client is quiet: the reads are repeated
// without end and the daemon tells their errors itself, and only a quiet one notes refusals.
func openTakeoverGrants(ctx context.Context, c Config, cluster fsapi.UUID, opts serveOptions) (*reopeningGrants, error) {
	// A killed daemon leaves its admin socket, and admin.Listen refuses the next start until
	// a person removes it. The answer store lists the same directory before that and would
	// refuse too, in words that nobody understands.
	if _, err := os.Lstat(filepath.Join(c.ControlDir, serveAdminSocket)); err == nil {
		return nil, fmt.Errorf("existing admin socket path preserved: %s", serveAdminSocket)
	}
	config := etcdConfig(c, cluster, opts.etcdTimeout)
	config.Quiet = true
	g := &reopeningGrants{open: func() (grantClient, error) { return coord.NewEtcd(ctx, config) }}
	var err error
	if g.client, err = g.open(); err != nil {
		return nil, fmt.Errorf("all_origin_etcd: %w", err)
	}
	return g, nil
}

// GetGrant implements promise.GrantReader.
func (g *reopeningGrants) GetGrant(ctx context.Context, volume fsapi.UUID) (coord.Allocation, error) {
	return readReopening(ctx, g, func(c grantClient) (coord.Allocation, error) { return c.GetGrant(ctx, volume) })
}

// GetActivation uses the same lifetime and reopening rules as GetGrant.
// Only an ordered restart asks, once for each installed member.
func (g *reopeningGrants) GetActivation(ctx context.Context, volume fsapi.UUID) (coord.ActivationRecord, error) {
	return readReopening(ctx, g, func(c grantClient) (coord.ActivationRecord, error) {
		reader, ok := c.(normalnode.ActivationReader)
		if !ok {
			return coord.ActivationRecord{}, coord.ErrDenied
		}
		return reader.GetActivation(ctx, volume)
	})
}

// GetAttempt and GetReservation implement participant.Attempts.
func (g *reopeningGrants) GetAttempt(ctx context.Context, attempt fsapi.UUID) (coord.AttemptRecord, error) {
	return readReopening(ctx, g, func(c grantClient) (coord.AttemptRecord, error) { return c.GetAttempt(ctx, attempt) })
}

func (g *reopeningGrants) GetReservation(ctx context.Context, volume fsapi.UUID) (coord.ReservationRecord, error) {
	return readReopening(ctx, g, func(c grantClient) (coord.ReservationRecord, error) { return c.GetReservation(ctx, volume) })
}

func readReopening[T any](ctx context.Context, g *reopeningGrants, read func(grantClient) (T, error)) (T, error) {
	client, err := g.enter()
	if err != nil {
		var none T
		return none, err
	}
	defer g.leave(client)
	a, err := read(client)
	if errors.Is(err, coord.ErrUnavailable) && ctx.Err() == nil {
		if e := g.reopen(ctx, client); e != nil {
			err = fmt.Errorf("%w; no new client: %w", err, e)
		}
	}
	return a, err
}

// enter gives the client that is there, which stays open until leave.
func (g *reopeningGrants) enter() (grantClient, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.ended {
		return nil, fmt.Errorf("%w: this daemon ends", coord.ErrUnavailable)
	}
	if g.reads == nil {
		g.reads = map[grantClient]int{}
	}
	g.reads[g.client]++
	return g.client, nil
}

// leave ends a read. The last one on a client that nobody will be given again closes it.
func (g *reopeningGrants) leave(client grantClient) {
	g.mu.Lock()
	g.reads[client]--
	last := g.reads[client] == 0
	if last {
		delete(g.reads, client)
	}
	gone := g.ended || client != g.client
	g.mu.Unlock()
	if last && gone {
		_ = client.Close() // the reads on it have told their errors
	}
}

// reopen replaces old, which its caller still reads on, unless another read did it or does it
// now. If that fails, old stays in use. An opening reads files, so a disk that hangs can hold it:
// it runs by itself, and the caller waits for it no longer than its own time and openingWait.
func (g *reopeningGrants) reopen(ctx context.Context, old grantClient) error {
	g.mu.Lock()
	if g.client != old || g.opening || g.ended {
		since := g.since
		hangs := g.opening && !g.ended && time.Since(since) >= openingWait
		g.mu.Unlock()
		if hangs { // each read tells it, as long as it lasts (C76)
			return fmt.Errorf("opening one has not ended in %v", time.Since(since).Round(time.Second))
		}
		return nil
	}
	g.opening, g.since = true, time.Now()
	g.mu.Unlock()
	opened := make(chan error, 1)
	go func() { opened <- g.replace(old) }()
	ctx, cancel := context.WithTimeout(ctx, openingWait)
	defer cancel()
	select {
	case err := <-opened:
		return err
	case <-ctx.Done():
		return errors.New("opening one takes longer than this read")
	}
}

func (g *reopeningGrants) replace(old grantClient) error {
	client, err := g.open()
	g.mu.Lock()
	g.opening = false
	unused := client
	if err == nil && !g.ended {
		unused, g.client = nil, client
		if g.reads[old] == 0 {
			unused = old // whoever wanted the new one has gone already
		}
	}
	g.mu.Unlock()
	if err == nil && unused != nil {
		_ = unused.Close()
	}
	return err
}

// Close waits for no read and no opening. A client that one still uses is closed by the last of
// them, and one that is opened too late by whoever opened it.
func (g *reopeningGrants) Close() error {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	idle := !g.ended && g.reads[g.client] == 0
	g.ended = true
	g.mu.Unlock()
	if !idle {
		return nil
	}
	return g.client.Close()
}

type lagHook = func(context.Context) (admin.ReplicationLag, error)

// notInstalledLag adds to replication-lag why this node runs without an authority, and what it knows of takeovers. Before one
// is installed the hook has nothing else to say and fails.
func notInstalledLag(node *normalnode.Node, takeover *takeoverControl, hook lagHook) lagHook {
	return func(ctx context.Context) (admin.ReplicationLag, error) {
		lag, err := orNoAuthority(hook(ctx))
		if err == nil {
			lag.NotInstalled, lag.Takeover = node.AdminNotInstalled(), node.AdminTakeover()
			if lag.Takeover != nil {
				lag.Takeover.Controller = takeover.status()
			}
			normalnode.FitLag(&lag) // the hook made it fit without this
		}
		return lag, err
	}
}

// orNoAuthority turns the refusal of a node without an authority into a status that says so.
func orNoAuthority(lag admin.ReplicationLag, err error) (admin.ReplicationLag, error) {
	if errors.Is(err, normalnode.ErrNotReady) {
		return admin.ReplicationLag{Stopped: "no authority is installed", Disconnected: []string{}, Entries: []admin.LagEntry{}}, nil
	}
	return lag, err
}

// logBlockedAttempts tells once per start which takeover attempts this node answers no more.
func (s *replicationServe) logBlockedAttempts() {
	for attempt, err := range s.node.BlockedAttempts() {
		s.log.Warn("takeover: an answer of this node cannot be read, so it answers this attempt no more", "attempt", attempt.String(), "error", cutError(err))
	}
}
