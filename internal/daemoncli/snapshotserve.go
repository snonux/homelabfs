package daemoncli

// The snapshot barrier on the replication serve path (task 9b5;
// docs/spec/Backup-policy/03-stale-clients-restore-sn09-sn10.md), off by default:
// all_origin_snapshot_holder turns it on. One goroutine keeps one
// barrier.Service per install of an authority that names this node A:
//
//   - every install closes admission (normalnode.snapshotGate) until the
//     service of that install holds the pins of every set in the log;
//   - a changed install ends the running barrier with ABORTED(transition),
//     and only once that record is durable is the service replaced;
//   - a failed step keeps admission closed and is retried;
//   - a node that is not A installs the pins of its log and runs nothing.

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/retention"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
	"git.buetow.org/homelabfs/internal/vfs"
)

// snapshotLogName is the barrier log in control_dir.
const snapshotLogName = "snapshot-barrier.log"

// supersedeTimeout bounds one wait for a running step to end; the abort is
// then retried.
const supersedeTimeout = 5 * time.Second

func validHolder(s string) bool {
	return s != "" && len(s) <= 255 && !strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r > 0x7e })
}

// snapshotServe is the admin server's SnapshotService: it routes every call
// to the service of the current install.
type snapshotServe struct {
	node    *normalnode.Node
	repl    *normalnode.Replication
	holder  string
	capture func(*normalnode.Replication, uint64) barrier.Capturer
	retry   time.Duration
	report  func(string, error)
	disk    *vfs.OS
	log     *barrier.Log
	table   barrier.MemPins
	cancel  context.CancelFunc
	done    chan struct{}

	mu         sync.Mutex // guards the fields below; never held across a call
	service    *barrier.Service
	generation uint64 // of service
	pinned     bool   // every set of the log has its pins in table
}

// startSnapshotServe opens the log and starts the goroutine; without the key
// it returns nil and touches nothing. The node closes it, before the
// replication state. A log that does not open refuses the start.
func startSnapshotServe(ctx context.Context, c Config, node *normalnode.Node, opts serveOptions, report func(string, error)) (*snapshotServe, error) {
	if c.AllOriginSnapshotHolder == "" {
		return nil, nil
	}
	volume, err := fsapi.ParseUUID(c.VolumeID)
	if err != nil {
		return nil, err
	}
	disk, err := vfs.NewOS(ctx, filepath.Clean(c.ControlDir))
	if err != nil {
		return nil, err
	}
	log, err := barrier.OpenLog(ctx, disk, snapshotLogName, snapshotLogStream(node.Identity().Cluster, node.Identity().Node, volume))
	if err != nil {
		return nil, errors.Join(err, disk.Close())
	}
	run, cancel := context.WithCancel(context.Background())
	s := &snapshotServe{node: node, repl: node.Replication(), holder: c.AllOriginSnapshotHolder, capture: opts.capture, retry: opts.tick, report: report,
		disk: disk, log: log, cancel: cancel, done: make(chan struct{})}
	go s.run(run)
	if err := node.Attach(s); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	return s, nil
}

// snapshotLogStream names the log. Its records link to each other by refs in
// this stream, so it must be the same in every lifetime and under every
// authority; no origin stream is (journal and epoch change). It names no
// journal: the volume ID stands in for the generation, configuration and
// journal IDs until the records move into A's stream (bb5).
func snapshotLogStream(cluster, node, volume record.UUID) record.OriginStream {
	return record.OriginStream{Cluster: cluster, Volume: volume, Generation: volume, Configuration: volume, Epoch: 1, Origin: node, Journal: volume}
}

func (s *snapshotServe) run(ctx context.Context) {
	defer close(s.done)
	for {
		var again <-chan time.Time
		if err := s.reconcile(ctx); err != nil {
			s.report("snapshot barrier", err)
			again = time.After(s.retry)
		}
		select {
		case <-ctx.Done():
			return
		case <-s.repl.SnapshotChanged():
		case <-again:
		}
	}
}

// reconcile brings the service in line with the installed authority. After
// an error nothing was admitted for the new install, and it runs again.
func (s *snapshotServe) reconcile(ctx context.Context) error {
	in, ok := s.repl.SnapshotInstalled()
	old, generation := s.current()
	if old != nil {
		if ok && generation == in.Generation {
			return nil
		}
		wait, cancel := context.WithTimeout(ctx, supersedeTimeout)
		defer cancel()
		if err := old.Supersede(wait); err != nil {
			return err
		}
		s.set(nil, 0)
		old.Close()
	}
	id := s.node.Identity()
	self := record.Launch{Node: id.Node, Incarnation: id.Incarnation}
	if !ok || in.Authority.Sequencer != self {
		return s.pinOnly()
	}
	service, err := barrier.NewService(ctx, s.log, s.config(in, self), func(err error) { s.report("snapshot barrier", err) })
	if err != nil {
		return err
	}
	s.set(service, in.Generation)
	s.repl.AdmitSnapshots(in.Generation)
	return nil
}

func (s *snapshotServe) config(in normalnode.SnapshotInstall, self record.Launch) barrier.Config {
	start := time.Now()
	c := barrier.Config{Authority: in.Authority, Creator: self, Holder: s.holder, Gate: s.repl.SnapshotGate(in.Generation), Pins: &s.table,
		Now: func() time.Duration { return time.Since(start) }, Conflict: s.node.SnapshotConflict,
		Current: func() error { return s.repl.SnapshotCurrent(in.Generation) }}
	if s.capture == nil {
		c.Capture, c.Conflict = noCapture{}, func() error { return errNoCapture }
	} else {
		c.Capture = s.capture(s.repl, in.Generation)
	}
	return c
}

// errNoCapture refuses every barrier of a daemon without a checkpoint
// producer: it could close admission but never capture.
var errNoCapture = errors.New("this daemon has no checkpoint producer to capture the closure with")

type noCapture struct{}

func (noCapture) Capture(context.Context, record.UUID) (barrier.Capture, error) {
	return barrier.Capture{}, errNoCapture
}

// pinOnly holds what the sets of the log pin on a node that is not A.
func (s *snapshotServe) pinOnly() error {
	s.mu.Lock()
	pinned := s.pinned
	s.mu.Unlock()
	if closure, ok := barrier.LogClosure(s.log); ok && !pinned {
		if _, err := barrier.ReinstallPins(s.log, closure, &s.table); err != nil {
			return err
		}
	}
	s.set(nil, 0)
	return nil
}

func (s *snapshotServe) current() (*barrier.Service, uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.service, s.generation
}

// set publishes the service; every caller has installed the log's pins.
func (s *snapshotServe) set(service *barrier.Service, generation uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.service, s.generation, s.pinned = service, generation, true
}

// Pins returns every pin the sets of this node's log hold, for the retention
// lease holder (fb5). Until they are known it fails: retention must then
// report the SNAPSHOT category as not surveyed and release nothing.
func (s *snapshotServe) Pins() ([]retention.Pin, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.pinned {
		return nil, errors.New("snapshot barrier: the pins of the log are not installed yet")
	}
	return s.table.Pins(), nil
}

// Close stops the goroutine and the service, then closes the log. It writes
// no record: the next start ends a running barrier with ABORTED(restart).
func (s *snapshotServe) Close() error {
	s.cancel()
	<-s.done
	if service, _ := s.current(); service != nil {
		service.Close()
	}
	s.repl.StopSnapshots()
	return errors.Join(s.log.Close(), s.disk.Close())
}

// route returns the current service or a named refusal.
func (s *snapshotServe) route() (*barrier.Service, error) {
	if service, _ := s.current(); service != nil {
		return service, nil
	}
	id := s.node.Identity()
	if in, ok := s.repl.SnapshotInstalled(); ok && in.Authority.Sequencer == (record.Launch{Node: id.Node, Incarnation: id.Incarnation}) {
		return nil, &barrier.Refusal{Reason: barrier.RefuseStepRunning, Detail: "the barrier service of the installed authority is not ready; retry"}
	}
	return nil, &barrier.Refusal{Reason: barrier.RefuseNotSequencer, Detail: fmt.Sprintf("node %s is not the sequencer of an installed authority", id.Node)}
}

func (s *snapshotServe) BarrierRequest(ctx context.Context, request, allowlist []byte) (admin.SnapshotBarrierStatus, error) {
	service, err := s.route()
	if err != nil {
		return admin.SnapshotBarrierStatus{}, err
	}
	return service.BarrierRequest(ctx, request, allowlist)
}

func (s *snapshotServe) BarrierStatus(ctx context.Context, set string) (admin.SnapshotBarrierStatus, error) {
	service, err := s.route()
	if err != nil {
		return admin.SnapshotBarrierStatus{}, err
	}
	return service.BarrierStatus(ctx, set)
}

func (s *snapshotServe) BarrierHoldAck(ctx context.Context, ack []byte) (admin.SnapshotBarrierStatus, error) {
	service, err := s.route()
	if err != nil {
		return admin.SnapshotBarrierStatus{}, err
	}
	return service.BarrierHoldAck(ctx, ack)
}

func (s *snapshotServe) BarrierRelease(ctx context.Context, set string, abort bool) (admin.SnapshotBarrierStatus, error) {
	service, err := s.route()
	if err != nil {
		return admin.SnapshotBarrierStatus{}, err
	}
	return service.BarrierRelease(ctx, set, abort)
}
