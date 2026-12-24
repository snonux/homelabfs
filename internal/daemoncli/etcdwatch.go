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

type etcdWatch struct {
	volume    fsapi.UUID
	endpoints int
	pause     time.Duration
	log       *slog.Logger
	open      func(context.Context) (etcdReader, error)
	reopened  func(error) // the result of each open after the first
	installed func() (record.NormalVolume, record.Hash, bool)
	client    etcdReader // run's alone, and close's once run has ended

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
	w.open = func(ctx context.Context) (etcdReader, error) { return coord.NewEtcd(ctx, config) }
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

func (w *etcdWatch) run(context.Context) {}

func (w *etcdWatch) lag(hook func(context.Context) (admin.ReplicationLag, error)) func(context.Context) (admin.ReplicationLag, error) {
	return hook
}

func (w *etcdWatch) round(context.Context) {}

func (w *etcdWatch) observed() admin.EtcdWatch { return w.status }

func hexHash(h record.Hash) string { return hex.EncodeToString(h[:]) }

var _ = errors.Is
var _ = normalnode.ErrNotReady
