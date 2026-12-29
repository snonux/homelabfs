package daemoncli

// The watch on etcd (task ad5, slice T1; docs/spec/Replication-protocol-W1-config.md,
// "Etcd watch"), off by default: all_origin_etcd_watch turns it on. It reports
// and does nothing else: no gate, no write and no other goroutine reads what it
// finds, except replication-lag.

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// The states of admin.EtcdWatch.
const (
	etcdUnknown    = "UNKNOWN" // of the authority too
	etcdAnswers    = "ANSWERS"
	etcdNoAnswer   = "NO_ANSWER"
	etcdNoQuorum   = "NO_QUORUM"
	etcdUnreadable = "UNREADABLE"

	authorityNotInstalled = "NOT_INSTALLED"
	authorityNone         = "NONE"
	authoritySame         = "SAME"
	authorityOther        = "OTHER"
	authorityAllocation   = "ALLOCATION"
)

// etcdReader is what the watch needs of a coord.Client. Each call ends by
// itself after the client's request timeout.
type etcdReader interface {
	Observe(context.Context, fsapi.UUID) (coord.Observation, error)
	AnswersLocally(context.Context, fsapi.UUID) error
	Close() error
}

// namedMembers reads each time from one member that it names, where a client of all
// members leaves the choice to the library: that sends a call to any member it is
// connected to, and soon after an open that may be one alone, so both reads of a
// round went to one that hangs while the others would have answered. Here a read
// that fails moves on to the next member, so no member is asked twice in a round by
// look's reads with a quorum, nor by its reads without one, and one that answers is
// asked again in the next round. It makes as many calls as look asks for, each
// within the client's time; a member that is not connected yet has that time to be.
// The watch's goroutine alone calls it.
type namedMembers struct {
	members []etcdReader
	at      int // the member of the next read
}

// memberReaders is the reader over members; one member is its own.
func memberReaders(members []etcdReader) etcdReader {
	if len(members) == 1 {
		return members[0]
	}
	return &namedMembers{members: members}
}

func (e *namedMembers) Observe(ctx context.Context, volume fsapi.UUID) (coord.Observation, error) {
	found, err := e.members[e.at].Observe(ctx, volume)
	if err != nil {
		e.at = (e.at + 1) % len(e.members)
	}
	return found, err
}

// AnswersLocally asks the members in turn and stays where one answers.
func (e *namedMembers) AnswersLocally(ctx context.Context, volume fsapi.UUID) error {
	err := e.members[e.at].AnswersLocally(ctx, volume)
	if err != nil && !errors.Is(err, coord.ErrDenied) {
		e.at = (e.at + 1) % len(e.members)
	}
	return err
}

func (e *namedMembers) Close() error {
	var err error
	for _, m := range e.members {
		err = errors.Join(err, m.Close())
	}
	return err
}

// installedHash is the installed authority, or none.
type installedHash struct {
	hash record.Hash
	ok   bool
}

type etcdWatch struct {
	volume    fsapi.UUID
	endpoints int
	pause     time.Duration
	log       *slog.Logger
	open      func(context.Context) (etcdReader, error)
	reopened  func(error) // the result of each open after the first
	installed func() (record.NormalVolume, record.Hash, bool)
	client    etcdReader // run's alone, and close's once run has ended

	// Of the rounds, so run's alone.
	compared installedHash // what authority was said of
	refused  string        // the refused TLS that this outage's log has
	stores   []uint64      // the etcd clusters that have answered, the first ones

	mu     sync.Mutex
	status admin.EtcdWatch
}

// openEtcdWatch returns nil without the key. The watch has a client of its own,
// so that nothing it does touches the connections of the promise floor's reads.
func (s *replicationServe) openEtcdWatch(ctx context.Context, c Config) (*etcdWatch, error) {
	if !c.AllOriginEtcdWatch {
		return nil, nil
	}
	volume, err := fsapi.ParseUUID(c.VolumeID)
	if err != nil {
		return nil, err
	}
	config := etcdConfig(c, s.registry.Cluster(), s.opts.etcdTimeout)
	config.Quiet = true
	w := newEtcdWatch(volume, len(config.Endpoints), s.opts.etcdWatch, s.log)
	w.open = func(ctx context.Context) (etcdReader, error) {
		if len(config.Endpoints) == 1 {
			return coord.NewEtcd(ctx, config)
		}
		clients, err := coord.NewEtcdMembers(ctx, config)
		if err != nil {
			return nil, err
		}
		members := make([]etcdReader, len(clients))
		for i, c := range clients {
			members[i] = c
		}
		return memberReaders(members), nil
	}
	w.reopened = func(err error) { s.report("etcd watch client", fsapi.UUID{}, err) }
	w.installed = func() (record.NormalVolume, record.Hash, bool) {
		return s.node.Replication().InstalledVolume(volume)
	}
	if w.client, err = w.open(ctx); err != nil {
		return nil, fmt.Errorf("all_origin_etcd_watch: %w", err)
	}
	return w, nil
}

func newEtcdWatch(volume fsapi.UUID, endpoints int, pause time.Duration, log *slog.Logger) *etcdWatch {
	now := stamp()
	return &etcdWatch{volume: volume, endpoints: endpoints, pause: pause, log: log,
		status: admin.EtcdWatch{State: etcdUnknown, Since: now, Authority: etcdUnknown, AuthoritySince: now}}
}

func stamp() string { return time.Now().UTC().Format(time.RFC3339) }

func (w *etcdWatch) close() error {
	if w == nil || w.client == nil {
		return nil
	}
	return w.client.Close()
}

// run runs one round after another until ctx ends. It is the only goroutine of
// the watch, so a call that hangs delays the next round and nothing else.
func (w *etcdWatch) run(ctx context.Context) {
	if w == nil {
		return
	}
	pause := time.NewTimer(0)
	defer pause.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-pause.C:
		}
		w.round(ctx)
		pause.Reset(w.pause)
	}
}

// round looks once and tells what changed. What was installed is read before
// etcd: read after it, an authority installed in between would be held against
// an etcd that names the one before.
func (w *etcdWatch) round(ctx context.Context) {
	volume, hash, installed := w.installed()
	found, state, err := w.look(ctx)
	if ctx.Err() != nil {
		return // the daemon ends; that says nothing about etcd
	}
	w.setState(state, err)
	now := installedHash{hash, installed}
	if state == etcdAnswers {
		w.sawStore(found.Store)
		w.setAuthority(compareAuthority(found, volume, hash, installed))
		w.compared = now
	} else if w.compared != now {
		// What etcd named was held against an authority that is not installed any more.
		w.forgetAuthority()
	}
	switch state {
	case etcdNoAnswer, etcdNoQuorum:
		w.reopen(ctx)
	}
}

// look asks for a read with a quorum from as many members as make a majority, as
// the client library turns to another connected member with each call: a minority
// that hangs is no loss. Then any member may answer without a quorum.
func (w *etcdWatch) look(ctx context.Context) (coord.Observation, string, error) {
	var lost error
	for range w.endpoints/2 + 1 {
		found, err := w.client.Observe(ctx, w.volume)
		if err == nil {
			return found, etcdAnswers, nil
		}
		if ctx.Err() != nil {
			return found, etcdUnknown, err
		}
		if !errors.Is(err, coord.ErrUnavailable) {
			return found, etcdUnreadable, err
		}
		lost = err
	}
	for range w.endpoints {
		err := w.client.AnswersLocally(ctx, w.volume)
		if err == nil || errors.Is(err, coord.ErrDenied) {
			return coord.Observation{}, etcdNoQuorum, lost
		}
		if ctx.Err() != nil {
			break
		}
	}
	return coord.Observation{}, etcdNoAnswer, lost
}

// reopen replaces the client after a failed round. The library waits up to two
// minutes before it connects again, and a connection whose other end is gone can
// hang for longer: with either, an etcd that is back would be missed.
func (w *etcdWatch) reopen(ctx context.Context) {
	client, err := w.open(ctx)
	if ctx.Err() == nil {
		w.reopened(err)
	}
	if err == nil {
		_ = w.client.Close() // its calls have ended, and its last error is reported
		w.client = client
	}
}

// etcdNames is what etcd has for the volume, against what is installed here.
type etcdNames struct {
	authority, named string
	epoch            uint64
}

// compareAuthority never calls an allocation an authority: it proves no
// activation. One that is not the installed configuration is told all the same,
// as somebody has prepared a change or this node is behind it.
func compareAuthority(found coord.Observation, volume record.NormalVolume, hash record.Hash, installed bool) (n etcdNames) {
	var configuration fsapi.UUID
	if found.Grant != nil {
		configuration, n.epoch = found.Grant.Grant.History.Configuration, found.Grant.Grant.History.Epoch
	}
	switch {
	case !installed:
		n.authority = authorityNotInstalled
	case found.Activation != nil && found.Activation.Activation.Authority != hexHash(hash):
		n.authority, n.named = authorityOther, found.Activation.Activation.Authority
	case found.Grant != nil && (configuration != volume.Configuration || n.epoch != volume.Epoch):
		n.authority, n.named = authorityAllocation, configuration.String()
	case found.Activation != nil:
		n.authority = authoritySame
	default:
		n.authority = authorityNone
	}
	return n
}

// sawStore warns once of each etcd cluster that was not seen before. Members that
// were set up anew, or endpoints that lead to another etcd, answer like the old
// ones. The list is short, as nobody replaces a cluster often.
func (w *etcdWatch) sawStore(id uint64) {
	const most = 8
	if id == 0 || slices.Contains(w.stores, id) || len(w.stores) == most {
		return
	}
	if w.stores = append(w.stores, id); len(w.stores) > 1 {
		w.log.Warn("etcd watch: another etcd cluster answers than before; what it says of authorities can be older, or of nothing",
			"cluster", strconv.FormatUint(id, 16), "first_cluster", strconv.FormatUint(w.stores[0], 16))
	}
}

func (w *etcdWatch) forgetAuthority() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.status.Authority != etcdUnknown {
		w.status.Authority, w.status.AuthoritySince = etcdUnknown, stamp()
		w.status.Named, w.status.Epoch = "", 0
	}
}

func (w *etcdWatch) setState(state string, err error) {
	var refused coord.RefusedTLS
	errors.As(err, &refused)
	told := w.refused != ""
	switch {
	case state == etcdAnswers:
		w.refused = ""
	case !told:
		w.refused = string(refused)
	}
	now := stamp()
	w.mu.Lock()
	before := w.status.State
	w.status.Checked = now
	if state != before {
		w.status.State, w.status.Since = state, now
	}
	w.mu.Unlock()
	switch {
	case state == before && refused != "" && !told:
		// It was away for another reason first, for example while etcd restarted.
		w.log.Warn("etcd watch: etcd still cannot be read, now for this reason", "state", state, "error", string(refused))
	case state == before || before == etcdUnknown && state == etcdAnswers:
	case state == etcdAnswers:
		w.log.Info("etcd watch: etcd answers again; this opens nothing that was closed", "state", state)
	default:
		w.log.Warn("etcd watch: etcd cannot be read; nothing on this node changes because of it", "state", state, "error", cutError(err))
	}
}

func (w *etcdWatch) setAuthority(n etcdNames) {
	now := stamp()
	w.mu.Lock()
	before := etcdNames{w.status.Authority, w.status.Named, w.status.Epoch}
	w.status.AuthorityRead = now
	if n != before {
		w.status.Authority, w.status.AuthoritySince = n.authority, now
		w.status.Named, w.status.Epoch = n.named, n.epoch
	}
	w.mu.Unlock()
	attrs := []any{"authority", n.authority, "named", n.named, "etcd_epoch", n.epoch}
	switch {
	case n == before:
	case n.authority == authorityOther:
		w.log.Warn("etcd watch: etcd names another authority for this volume than the one this node runs under; this node goes on as before", attrs...)
	case n.authority == authorityAllocation:
		w.log.Warn("etcd watch: etcd has an allocation for this volume that is not the configuration this node runs under; it proves no other authority", attrs...)
	case n.authority == authorityNone && (before.authority == authoritySame || before.authority == authorityOther):
		w.log.Warn("etcd watch: etcd named an authority for this volume and names none any more; nothing takes one away, so etcd lost data or is another one", append(attrs, "before", before.authority)...)
	case before.authority == authorityOther || before.authority == authorityAllocation:
		w.log.Info("etcd watch: etcd names no other authority for this volume any more", attrs...)
	}
}

// cutError keeps one line short: an error can quote what a member sent.
func cutError(err error) string { return cutText(err.Error()) }

func cutText(text string) string {
	const most = 300
	if len(text) > most {
		return text[:most] + "..."
	}
	return text
}

func (w *etcdWatch) observed() admin.EtcdWatch {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.status
}

// lag adds the watch to replication-lag. Before an authority is installed that
// has nothing else to say and fails; with the watch it says so and shows it, as
// an etcd that is gone is one reason why none is installed.
func (w *etcdWatch) lag(hook func(context.Context) (admin.ReplicationLag, error)) func(context.Context) (admin.ReplicationLag, error) {
	if w == nil {
		return hook
	}
	return func(ctx context.Context) (admin.ReplicationLag, error) {
		lag, err := orNoAuthority(hook(ctx))
		if err == nil {
			etcd := w.observed()
			lag.Etcd = &etcd
			normalnode.FitLag(&lag) // the hook made it fit without this
		}
		return lag, err
	}
}

func hexHash(h record.Hash) string { return hex.EncodeToString(h[:]) }
