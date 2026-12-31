package daemoncli

// The snapshot barrier on the replication serve path (tasks 9b5 and bb5;
// docs/spec/Backup-policy/03-stale-clients-restore-sn09-sn10.md), off by default:
// all_origin_snapshot_holder turns it on. One goroutine keeps one
// barrier.Service per install of an authority that names this node A:
//
//   - every install closes admission (normalnode.snapshotGate) until the
//     service of that install holds the pins of every set A or B knows;
//   - a changed install closes the service, which writes nothing more. The
//     service of the next install, on whichever node is A, ends an open set;
//   - a failed step keeps admission closed and is retried;
//   - every node with the key answers A's asks as B (snapshot/book).

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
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
	"git.buetow.org/homelabfs/internal/snapshot/book"
	"git.buetow.org/homelabfs/internal/vfs"
)

// snapshotBookName is the record book in control_dir. snapshotOldLogName is
// what 9b5 kept instead; its records are in no stream and are not carried
// over.
const (
	snapshotBookName   = "snapshot-records.log"
	snapshotOldLogName = "snapshot-barrier.log"
)

func validHolder(s string) bool {
	return s != "" && len(s) <= 255 && !strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r > 0x7e })
}

// snapshotSigner decodes all_origin_snapshot_signer, nil when it is no key.
func snapshotSigner(s string) ed25519.PublicKey {
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != ed25519.PublicKeySize || hex.EncodeToString(b) != s {
		return nil
	}
	return b
}

// snapshotServe is the admin server's SnapshotService: it routes every call
// to the service of the current install.
type snapshotServe struct {
	node    *normalnode.Node
	repl    *normalnode.Replication
	holder  string
	signer  ed25519.PublicKey // nil without all_origin_snapshot_signer
	capture func(*normalnode.Replication, uint64) barrier.Capturer
	retry   time.Duration
	// report takes the result of every try of an operation, success (nil)
	// included, and logs what is new (faultLog).
	report    func(op string, err error)
	disk      *vfs.OS
	book      *book.Book
	admits    func(record.UUID) // runs once a service has ended what an earlier sequencer left, before a write is admitted; only tests set it
	checkPins func() error      // local loss check when tracking pin history
	cancel    context.CancelFunc
	done      chan struct{}
	served    bool // a service was opened in this lifetime; run's goroutine only

	mu         sync.Mutex // guards the fields below; never held across a call
	service    *barrier.Service
	generation uint64           // of service
	table      *barrier.MemPins // of service
}

// startSnapshotServe opens the book, adds what this node's earlier streams on
// journals hold, and starts the goroutine; without the key it returns nil and
// touches nothing. The node closes it, before the replication state. A book
// or a stream that cannot be read refuses the start.
func startSnapshotServe(ctx context.Context, c Config, node *normalnode.Node, journals *vfs.OS, journal record.UUID, opts serveOptions, report func(string, error)) (*snapshotServe, error) {
	if c.AllOriginSnapshotHolder == "" {
		return nil, nil
	}
	volume, err := fsapi.ParseUUID(c.VolumeID)
	if err != nil {
		return nil, err
	}
	dir := filepath.Clean(c.ControlDir)
	if st, err := os.Lstat(filepath.Join(dir, snapshotOldLogName)); err == nil && st.Size() > 0 {
		return nil, fmt.Errorf("%s holds snapshot barrier records that no journal has; this version does not read them", snapshotOldLogName)
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	disk, records, err := openSnapshotBook(ctx, dir, node, volume, journals, journal, opts.trackSnapshotPins)
	if err != nil {
		return nil, err
	}
	if err := records.NoteFault(); err != nil {
		report("snapshot records let go", err)
	}
	run, cancel := context.WithCancel(context.Background())
	s := &snapshotServe{node: node, repl: node.Replication(), holder: c.AllOriginSnapshotHolder, signer: snapshotSigner(c.AllOriginSnapshotSigner), capture: opts.capture, retry: opts.tick, report: report,
		disk: disk, book: records, cancel: cancel, done: make(chan struct{})}
	if opts.trackSnapshotPins {
		s.checkPins = records.LocalPinHistoryError
	}
	s.repl.AnswerSnapshots(s.answer)
	go s.run(run)
	if err := node.Attach(s); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	return s, nil
}

func openSnapshotBook(ctx context.Context, dir string, node *normalnode.Node, volume record.UUID, journals *vfs.OS, journal record.UUID, trackPins bool) (*vfs.OS, *book.Book, error) {
	disk, err := vfs.NewOS(ctx, dir)
	if err != nil {
		return nil, nil, err
	}
	id := node.Identity()
	records, err := book.Open(ctx, disk, snapshotBookName, record.Launch{Node: id.Node, Incarnation: id.Incarnation}, id.Cluster, volume)
	if err != nil {
		return nil, nil, errors.Join(err, disk.Close())
	}
	scan := records.Scan
	if trackPins {
		scan = records.ScanWithPinHistory
	}
	if err := scan(ctx, journals, journal); err != nil {
		return nil, nil, errors.Join(err, records.Close(), disk.Close())
	}
	return disk, records, nil
}

func (s *snapshotServe) run(ctx context.Context) {
	defer close(s.done)
	for {
		var again <-chan time.Time
		if err := s.reconcile(ctx); err != nil {
			s.report(reportOpen, err) // until a service opens: A retries for as long as B is away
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

// reportOpen is the operation that opens the service of an install. Those of
// the open service follow it (barrier.ReportStep, barrier.ReportPins).
const reportOpen = "snapshot barrier"

// reportAnswer names the operation of an ask that this node answers as B.
func reportAnswer(op uint8) string {
	name := "unknown"
	switch op {
	case record.SnapshotFetch:
		name = "fetch"
	case record.SnapshotStore:
		name = "store"
	case record.SnapshotDecide:
		name = "decide"
	case record.SnapshotDecideRelease:
		name = "decide release"
	}
	return "snapshot records, as the owner partner (" + name + ")"
}

// answer is B's store. A hears only BUSY or LOST when it fails, and may keep admission
// closed for that, so this node's operator is told why. A success of another
// operation ends nothing, because a retry of A fetches before it stores.
func (s *snapshotServe) answer(ctx context.Context, ask record.SnapshotAsk, authority func() (record.NormalAuthority, error)) (record.SnapshotAnswer, error) {
	a, err := s.book.Answer(ctx, ask, authority)
	s.report(reportAnswer(ask.Op), err)
	return a, err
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
		s.set(nil, 0, nil)
		old.Close()
	}
	if !ok || in.Authority.Sequencer != s.self() {
		return nil
	}
	records, err := s.book.Join(ctx, s.repl.SnapshotLink(in), in.Authority)
	if err != nil {
		return err
	}
	table := &barrier.MemPins{}
	service, err := barrier.NewService(ctx, records, s.config(in, table), func(op string, err error) { s.report(reportOpen+" "+op, err) })
	if err != nil {
		return err
	}
	s.report(reportOpen, nil)
	s.served = true
	s.set(service, in.Generation, table)
	if s.admits != nil {
		s.admits(s.self().Node)
	}
	s.repl.AdmitSnapshots(in.Generation)
	return nil
}

// self is this launch.
func (s *snapshotServe) self() record.Launch {
	id := s.node.Identity()
	return record.Launch{Node: id.Node, Incarnation: id.Incarnation}
}

func (s *snapshotServe) config(in normalnode.SnapshotInstall, table *barrier.MemPins) barrier.Config {
	start := time.Now()
	c := barrier.Config{Authority: in.Authority, Creator: s.self(), Holder: s.holder, Gate: s.repl.SnapshotGate(in.Generation), Pins: table, Replaced: s.served, Signer: s.signer,
		Now: func() time.Duration { return time.Since(start) }, Conflict: s.node.SnapshotConflict,
		Current: func() error { return s.node.SnapshotCurrent(in) }}
	if s.capture != nil {
		c.Capture = s.capture(s.repl, in.Generation)
	} else if p := s.node.CheckpointCapturer(in.Generation); p != nil {
		c.Capture = p
	} else {
		c.Capture, c.Conflict = noCapture{}, func() error { return errNoCapture }
	}
	return c
}

// snapshotCheckpoints gives the producer of all_origin_snapshot_checkpoints its
// disk and its log, as clientCheckpoints does for the one beside clients.
func (s *replicationServe) snapshotCheckpoints(o *normalnode.CheckpointOptions) {
	o.Backend, o.Space, o.Report = s.store, s.store.Space, s.checkpointReport()
	if s.opts.snapshotCheckpoints != nil {
		s.opts.snapshotCheckpoints(o)
	}
}

// errNoCapture refuses every barrier of a daemon without all_origin_snapshot_checkpoints
// or all_origin_checkpoints: it could close admission but never capture.
var errNoCapture = errors.New("this daemon has no checkpoint producer to capture the closure with")

type noCapture struct{}

func (noCapture) Capture(context.Context, record.UUID) (barrier.Capture, error) {
	return barrier.Capture{}, errNoCapture
}

func (s *snapshotServe) current() (*barrier.Service, uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.service, s.generation
}

func (s *snapshotServe) set(service *barrier.Service, generation uint64, table *barrier.MemPins) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.service, s.generation, s.table = service, generation, table
}

// Pins returns every pin the sets this node knows of hold, for the retention
// lease holder (fb5). It fails while they are not known: on A until its
// service is open and while an install failed, elsewhere while records are
// missing. With pin history enabled any local doubt also refuses the read.
// Retention must then report SNAPSHOT as unsurveyed and release nothing.
func (s *snapshotServe) Pins() ([]retention.Pin, error) {
	if s.checkPins == nil {
		return s.knownPins()
	}
	if err := s.checkPins(); err != nil {
		return nil, err
	}
	pins, err := s.knownPins()
	// Reconciliation can mark the book while we read the pins.
	if doubt := s.checkPins(); doubt != nil {
		return nil, errors.Join(doubt, err)
	}
	return pins, err
}

func (s *snapshotServe) knownPins() ([]retention.Pin, error) {
	s.mu.Lock()
	service, table := s.service, s.table
	s.mu.Unlock()
	if service != nil {
		return service.Pins(table.Pins)
	}
	if s.isSequencer() {
		return nil, errors.New("snapshot barrier: the pins of the pair's sets are not installed yet")
	}
	entries, err := s.book.Entries(context.Background())
	if err != nil {
		return nil, err
	}
	table = &barrier.MemPins{}
	if err := barrier.ReinstallPins(entries, table); err != nil {
		return nil, err
	}
	return table.Pins(), nil
}

func (s *snapshotServe) isSequencer() bool {
	in, ok := s.repl.SnapshotInstalled()
	return ok && in.Authority.Sequencer == s.self()
}

// Close stops the goroutine and the service, then closes the book. It writes
// no record: the next sequencer ends a running barrier.
func (s *snapshotServe) Close() error {
	s.cancel()
	<-s.done
	if service, _ := s.current(); service != nil {
		service.Close()
	}
	s.repl.AnswerSnapshots(nil)
	s.repl.StopSnapshots()
	return errors.Join(s.book.Close(), s.disk.Close())
}

// route returns the current service or a named refusal.
func (s *snapshotServe) route() (*barrier.Service, error) {
	if service, _ := s.current(); service != nil {
		return service, nil
	}
	if s.isSequencer() {
		return nil, &barrier.Refusal{Reason: barrier.RefuseStepRunning, Detail: "the barrier service of the installed authority is not ready; retry"}
	}
	return nil, &barrier.Refusal{Reason: barrier.RefuseNotSequencer, Detail: fmt.Sprintf("node %s is not the sequencer of an installed authority", s.self().Node)}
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

// BackupRelease implements admin.BackupReleaser (ab5). RETIRE is refused in
// this daemon: it has no survey of restore, catch-up and transfer pins
// (barrier.Config.Referenced).
func (s *snapshotServe) BackupRelease(ctx context.Context, in admin.BackupReleaseInput) (admin.BackupReleaseResult, error) {
	service, err := s.route()
	if err != nil {
		return admin.BackupReleaseResult{}, err
	}
	return service.BackupRelease(ctx, in)
}
