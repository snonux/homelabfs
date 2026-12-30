package takeover

// The controller's rights in etcd (slice 9d; docs/spec/Takeover/18-building-the-controller.md, "9d, the
// rights"). A daemon has them only while a command needs them.

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// ErrNoRights: no command has a client with the controller's rights now. Nothing was asked and nothing
// was written. It is no wait: nobody brings the client but the next command.
var ErrNoRights = errors.New("takeover: no command has the controller's rights in etcd")

// BlockNoClient is the refusal of a command whose certificate gives no connection to etcd.
const BlockNoClient = "NO_CONTROLLER_CLIENT"

// BlockDaemonWrites is the refusal of a command while etcd gives the certificate of the daemon itself a right of the
// controller.
const BlockDaemonWrites = "DAEMON_MAY_WRITE_ETCD"

// openingTime is how long a command waits for its client, which is a few small files.
const openingTime = 10 * time.Second

// RightsClient is a client with the certificate of the controller (coord.Client).
type RightsClient interface {
	EtcdClient
	// CheckController writes nothing. It is an error unless etcd lets the certificate write as a controller, and
	// coord.ErrMayWrite if it lets that of the daemon do so.
	CheckController(ctx context.Context, volume record.UUID) error
	Close() error
}

// Rights is the etcd of the one Controller of a launch. A command puts the client in and takes it out;
// the Controller stays, since only it knows which attempt is the current one. New takes it once.
type Rights struct {
	open func(context.Context) (RightsClient, error)
	wait time.Duration // openingTime, less in a test

	mu     sync.Mutex // never held over an opening, a call or a Close
	client RightsClient
	begins bool // a Begin is at work
	used   int  // Start and Run that are at work
	owned  bool // by its Controller
	// opens is when an opening began that still runs, zero for none. Its command can have left it.
	opens time.Time
}

var _ EtcdClient = (*Rights)(nil)

// NewRights opens nothing. Each Begin calls open, so that a certificate that a person replaced is read
// again without a restart. What open gives must not end with the context: see Begin.
func NewRights(open func(context.Context) (RightsClient, error)) *Rights {
	return &Rights{open: open, wait: openingTime}
}

// Begin opens the client for a command over volume and asks etcd whether it has the rights. An error
// has written nothing, and a *Refused says what a person can do. The end of ctx does not end the
// client, as an attempt outlives the command that began it. The caller calls end when the Run of
// the attempt has ended for good, or if Start gave none; before that a second Begin is ErrRuns.
func (r *Rights) Begin(ctx context.Context, volume record.UUID) (end func() error, err error) {
	return r.begin(ctx, volume, false)
}

// Replace is Begin for a command over an attempt whose client is still there, and whose Run has returned. Only a new
// client that etcd gives the rights to takes the place of the old one, which is closed then; an error leaves the old one.
// The end of the old Begin does nothing any more.
func (r *Rights) Replace(ctx context.Context, volume record.UUID) (end func() error, err error) {
	return r.begin(ctx, volume, true)
}

func (r *Rights) begin(ctx context.Context, volume record.UUID, replace bool) (end func() error, err error) {
	r.mu.Lock()
	if r.begins || r.client != nil && !replace || r.used > 0 {
		r.mu.Unlock()
		return nil, ErrRuns
	}
	r.begins = true
	r.mu.Unlock()
	client, err := r.checked(ctx, volume)
	unused, err := r.put(client, err)
	if unused != nil {
		_ = unused.Close() // nothing is under way on it
	}
	if err != nil {
		return nil, err
	}
	return func() error { return r.end(client) }, nil
}

// put is the end of begin: client is the one of the launch now, unless somebody is at work with the old one after all.
func (r *Rights) put(client RightsClient, err error) (unused RightsClient, _ error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.begins = false
	switch {
	case err != nil:
		return nil, err
	case r.used > 0:
		return client, ErrRuns
	}
	unused, r.client = r.client, client
	return unused, nil
}

// checked is a new client that etcd gives the rights to.
func (r *Rights) checked(ctx context.Context, volume record.UUID) (RightsClient, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	const needs = "see to the certificate and the key of the controller, or to that of etcd if the reason names it; every command reads the files anew. " + RestartCost
	var l lines
	client, err := r.opened(ctx)
	if ctx.Err() != nil && err != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		l.add(BlockNoClient, needs, "%v", err)
		return nil, &Refused{Lines: l}
	}
	if err = client.CheckController(ctx, volume); err == nil {
		return client, nil
	}
	_ = client.Close() // nothing was written over it
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if refused := coord.RefusedTLS(""); errors.As(err, &refused) {
		l.add(BlockNoClient, needs, "%v", err)
	} else if errors.Is(err, coord.ErrMayWrite) {
		l.add(BlockDaemonWrites, "a person: take every right to write from the etcd user of all_origin_etcd_cert, and see that the access control of etcd is on; every command asks again. "+RestartCost, "the certificate of this daemon: %v", err)
	} else {
		l.unread(fmt.Errorf("the controller's certificate: %w", err))
	}
	return nil, &Refused{Lines: l}
}

// opened calls open beside itself, as that reads files: at a disk that hangs it does not return, and a command must. One
// opening runs at a time. What comes after its command left is closed.
func (r *Rights) opened(ctx context.Context) (RightsClient, error) {
	r.mu.Lock()
	if since := r.opens; !since.IsZero() {
		r.mu.Unlock()
		return nil, fmt.Errorf("an earlier command began to read the files of the certificate %v ago, and that has not ended", time.Since(since).Round(time.Second))
	}
	r.opens = time.Now()
	r.mu.Unlock()
	var client RightsClient
	var err error
	done, left := make(chan struct{}), false // both, and what open gave, under r.mu
	go func() {
		c, e := r.open(context.WithoutCancel(ctx))
		r.mu.Lock()
		client, err, r.opens = c, e, time.Time{}
		unused := left && e == nil
		close(done)
		r.mu.Unlock()
		if unused {
			_ = c.Close()
		}
	}()
	late := time.NewTimer(r.wait)
	defer late.Stop()
	select {
	case <-done:
	case <-ctx.Done():
	case <-late.C:
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	select {
	case <-done:
		return client, err
	default:
	}
	left = true
	return nil, fmt.Errorf("the files of the certificate were not read in %v, and the read still runs", r.wait)
}

// end takes the client out and closes it. While Start or Run is at work it is ErrRuns and takes nothing
// out: a transaction could be under way. A second call does nothing.
func (r *Rights) end(client RightsClient) error {
	r.mu.Lock()
	if r.client != client {
		r.mu.Unlock()
		return nil
	}
	if r.used > 0 {
		r.mu.Unlock()
		return ErrRuns
	}
	r.client = nil
	r.mu.Unlock()
	return client.Close()
}

// use keeps the client in until done.
func (r *Rights) use() (done func(), err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.client == nil {
		return nil, ErrNoRights
	}
	r.used++
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.used--
	}, nil
}

// own is false for a second Controller. It would not know that the attempt of the first one was replaced.
func (r *Rights) own() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	first := !r.owned
	r.owned = true
	return first
}

func with[T any](r *Rights, call func(RightsClient) (T, error)) (T, error) {
	r.mu.Lock()
	client := r.client
	r.mu.Unlock()
	if client == nil {
		var none T
		return none, ErrNoRights
	}
	return call(client)
}

// GetPolicy and what follows is EtcdClient.
func (r *Rights) GetPolicy(ctx context.Context) (coord.Snapshot, error) {
	return with(r, func(c RightsClient) (coord.Snapshot, error) { return c.GetPolicy(ctx) })
}

func (r *Rights) Observe(ctx context.Context, volume record.UUID) (coord.Observation, error) {
	return with(r, func(c RightsClient) (coord.Observation, error) { return c.Observe(ctx, volume) })
}

func (r *Rights) GetReservation(ctx context.Context, volume record.UUID) (coord.ReservationRecord, error) {
	return with(r, func(c RightsClient) (coord.ReservationRecord, error) { return c.GetReservation(ctx, volume) })
}

func (r *Rights) GetAttempt(ctx context.Context, attempt record.UUID) (coord.AttemptRecord, error) {
	return with(r, func(c RightsClient) (coord.AttemptRecord, error) { return c.GetAttempt(ctx, attempt) })
}

func (r *Rights) Reserve(ctx context.Context, q coord.ReserveRequest) (coord.AttemptRecord, error) {
	return with(r, func(c RightsClient) (coord.AttemptRecord, error) { return c.Reserve(ctx, q) })
}

func (r *Rights) Activate(ctx context.Context, q coord.ActivateRequest) (coord.ActivatedClosure, error) {
	return with(r, func(c RightsClient) (coord.ActivatedClosure, error) { return c.Activate(ctx, q) })
}
