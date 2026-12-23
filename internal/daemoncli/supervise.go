package daemoncli

// The export supervisor (task ta5, docs/spec/CSI-supervisor.md): a hard mount
// waits without end when no server answers, so while a stage record exists
// something must answer on the export's address and port. `nfs-supervise` runs
// `nfs-serve` as its child and, once that is gone, answers NFS3ERR_IO itself. It is
// a command of its own; no other command runs anything here.
//
// Why there are never two servers, and never two daemons on one volume:
//
//   - only the holder of dir/supervisor.lock is a supervisor;
//   - every daemon under nfs_csi holds the lock on dir as long as it lives. The
//     supervisor holds the same lock whenever it answers itself, and takes it only
//     after its child was reaped. It gives it up only to start the child, after
//     its own listener is closed. Nobody can stage a volume meanwhile either, so a
//     look at the records under the lock is final. If the nfs_csi file or its
//     directory cannot be used, that lock is unknown: the supervisor may then
//     refuse, but never start a daemon;
//   - it does not answer while another process has the volume's lifecycle lock;
//   - the kernel gives an address and port to one listener.
//
// It never decides that a daemon which still runs is dead, not even after SIGKILL: it
// waits until the kernel has reaped it. In doubt it answers NFS3ERR_IO.
//
// A supervisor that refuses starts the daemon only on SIGHUP. That is not durable: a
// new supervisor process starts the daemon, whatever the last one did. So nothing may
// restart the supervisor by itself. The kernel also sends SIGHUP when the terminal of a
// supervisor started by hand is lost; give it a session of its own.
//
// Nothing here waits for a disk without a bound (within) or for the reader of its
// output (outbox) while a guest may wait for an answer.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/vfs"
	"golang.org/x/sys/unix"
)

// superviseLock is the supervisor's own lock file in the nfs_csi directory. The
// lock on the directory itself is the daemon's.
const superviseLock = "supervisor.lock"

// Tests replace these.
var (
	superviseRetry = time.Second // between two tries to lock or to listen
	// superviseReadyTimeout bounds a start: nobody answers until the daemon does.
	// nfs_ready_timeout_ms replaces it.
	superviseReadyTimeout = 2 * time.Minute
	// superviseCheck bounds each look at a disk.
	superviseCheck = 10 * time.Second
	// superviseGrace is the time between SIGTERM, SIGQUIT and SIGKILL.
	superviseGrace = 30 * time.Second
	// superviseReminder repeats the log line while the export is not served.
	superviseReminder = time.Minute
	superviseChild    = func(config string) (*exec.Cmd, error) {
		self, err := os.Executable()
		if err != nil {
			return nil, err
		}
		return exec.Command(self, "nfs-serve", "--config", config, "--disposable-validation"), nil
	}
)

// superviseState is the line on standard output for every change of state.
type superviseState struct {
	// Supervisor is starting or ending (the daemon does, and may not answer),
	// serving (it answers), refusing (this process answers NFS3ERR_IO), waiting
	// (another process has the records or the volume) or unanswered (the
	// refuse-all server cannot listen, or the daemon survives SIGKILL).
	Supervisor string `json:"supervisor"`
	Listen     string `json:"listen"`
	Client     string `json:"client"`
	VolumeID   string `json:"volume_id"`
	PID        int    `json:"pid,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

type supervisor struct {
	config string
	c      Config
	n      *nfsSettings
	rec    *csiDir // nil while the nfs_csi file or its directory cannot be used
	sigs   <-chan os.Signal
	output io.Writer
	stderr io.Writer // the daemon's; this process logs through logger
	logger *slog.Logger

	// One look at a time: at the configuration and the volume, and at the records.
	volume, records slot
	ready           time.Duration // for the next start

	start     bool   // run the daemon next; otherwise refuse
	started   bool   // this process has started a daemon before
	reason    string // why not
	stopping  bool   // a stop was accepted; decide again once the daemon is gone
	elsewhere bool   // the last daemon that got ready used other records than rec
}

// csiDir is the nfs_csi file and its directory, with this supervisor's own lock.
type csiDir struct {
	file      csiFile
	lock, dir *os.File // dir stays open: the daemon's lock on it must need no disk
	id        csiDirID // dir's
}

func (d *csiDir) close() {
	for _, f := range []*os.File{d.dir, d.lock} {
		if f != nil {
			_ = f.Close()
		}
	}
}

var errSupervised = errors.New("another supervisor")

func openCSIDir(c Config) (_ *csiDir, err error) {
	d := &csiDir{}
	if d.file, _, err = loadCSI(c); err != nil {
		return nil, fmt.Errorf("%s: %w", c.NFSCSI, err)
	}
	if err := privateDir(d.file.Dir); err != nil {
		return nil, fmt.Errorf("nfs_csi: %w (if it was lost, restore it; nfs-csi-init makes a new one, only if no guest has a mount)", err)
	}
	defer func() {
		if err != nil {
			d.close()
		}
	}()
	if d.lock, err = os.OpenFile(filepath.Join(d.file.Dir, superviseLock), os.O_RDWR|os.O_CREATE|unix.O_NOFOLLOW, 0o600); err != nil {
		return nil, err
	}
	if err := unix.Flock(int(d.lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return nil, fmt.Errorf("%w uses %s: %w", errSupervised, d.file.Dir, err)
	}
	if d.dir, err = os.Open(d.file.Dir); err != nil {
		return nil, err
	}
	d.id, err = dirID(d.dir)
	return d, err
}

// slot admits one piece of work at a time.
type slot struct{ busy atomic.Bool }

// within runs f, which may hang on a disk, for at most superviseCheck. The slot stays
// taken until f has really ended; what it then returns goes to drop, if there is one.
func within[T any](s *slot, what string, f func() (T, error), drop func(T)) (v T, err error) {
	if !s.busy.CompareAndSwap(false, true) {
		return v, fmt.Errorf("%s: an earlier look at the disk still hangs", what)
	}
	ended, abandoned := make(chan struct{}), make(chan struct{})
	var got T
	var failed error
	go func() {
		got, failed = f()
		select {
		case ended <- struct{}{}:
		case <-abandoned:
			if failed == nil && drop != nil {
				drop(got)
			}
			s.busy.Store(false)
		}
	}()
	timer := time.NewTimer(superviseCheck)
	defer timer.Stop()
	select {
	case <-ended:
		s.busy.Store(false)
		return got, failed
	case <-timer.C:
		close(abandoned)
		return v, fmt.Errorf("%s did not finish within %s; a disk may hang", what, superviseCheck)
	}
}

// outbox writes from a goroutine of its own, so that a log reader or a disk that hangs
// never delays an answer. Once 1024 writes wait, further ones are lost.
type outbox struct{ queue chan outboxItem }

type outboxItem struct {
	raw     []byte
	written chan struct{} // if set, closed when everything before was written
}

func newOutbox(w io.Writer) *outbox {
	o := &outbox{make(chan outboxItem, 1024)}
	go func() {
		for x := range o.queue {
			if x.written != nil {
				close(x.written)
				continue
			}
			_, _ = w.Write(x.raw)
		}
	}()
	return o
}

func (o *outbox) Write(p []byte) (int, error) {
	select {
	case o.queue <- outboxItem{raw: bytes.Clone(p)}:
	default:
	}
	return len(p), nil
}

// flush waits at most a second.
func (o *outbox) flush() {
	x := outboxItem{written: make(chan struct{})}
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	select {
	case o.queue <- x:
	case <-timer.C:
		return
	}
	select {
	case <-x.written:
	case <-timer.C:
	}
}

// superviseSignals delivers every signal, however many others come while nobody looks:
// each has a place of its own, and only a repetition may be lost. SIGPIPE loses its
// default effect, since a lost log reader must not end the last server of a hard mount.
// It is not delivered: a log line about it would raise the next one.
func superviseSignals() (<-chan os.Signal, func()) {
	sigs, done := make(chan os.Signal), make(chan struct{})
	pipe := make(chan os.Signal, 1) // never read
	signal.Notify(pipe, syscall.SIGPIPE)
	all := []chan os.Signal{pipe}
	for _, sig := range []os.Signal{syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP, syscall.SIGUSR1, syscall.SIGUSR2} {
		in := make(chan os.Signal, 1)
		signal.Notify(in, sig)
		all = append(all, in)
		go func() {
			for {
				select {
				case <-in:
				case <-done:
					return
				}
				select {
				case sigs <- sig:
				case <-done:
					return
				}
			}
		}()
	}
	return sigs, func() {
		for _, in := range all {
			signal.Stop(in)
		}
		close(done)
	}
}

// runNFSSupervise runs until a stop is accepted. ctx ends with the first SIGTERM,
// which may be refused, so only its state before the start counts. Only a main file
// that does not name the export, or another supervisor, ends it with an error.
func runNFSSupervise(ctx context.Context, config string, output, stderr io.Writer) error {
	out, log := newOutbox(output), newOutbox(stderr)
	defer out.flush()
	defer log.flush()
	sigs, stopSignals := superviseSignals()
	defer stopSignals()
	s := &supervisor{config: config, sigs: sigs, output: out, stderr: stderr, logger: slog.New(slog.NewJSONHandler(log, nil)), ready: superviseReadyTimeout}
	c, err := within(&s.records, "reading the configuration", func() (Config, error) { return loadExportConfig(ctx, config) }, nil)
	if err != nil {
		return err
	}
	s.c = c
	if s.n, err = nfsSettingsOf(c); err != nil {
		return err
	}
	if s.n == nil || c.NFSCSI == "" {
		return errors.New("nfs-supervise requires the nfs keys with nfs_csi (off by default)")
	}
	s.rec, err = within(&s.records, "reading nfs_csi", func() (*csiDir, error) { return openCSIDir(c) }, (*csiDir).close)
	if errors.Is(err, errSupervised) {
		return err
	}
	if s.start = err == nil; !s.start {
		s.rec, s.reason = nil, err.Error()
	}
	defer func() {
		if s.rec != nil {
			s.rec.close()
		}
	}()
	if err := ctx.Err(); err != nil {
		return err
	}
	s.run(context.WithoutCancel(ctx))
	return nil
}

// run returns once a stop was accepted.
func (s *supervisor) run(ctx context.Context) {
	for {
		if s.takeRecords(ctx) {
			return
		}
		// No daemon runs on these records now, and none can start.
		if s.stopping {
			s.stopping = false
			if s.mayStop(ctx) {
				s.logger.Info("export supervisor stopped; no stage is recorded and nothing answers now")
				return
			}
		}
		if s.start {
			s.tell("starting", "", 0)
			err := s.prepare(ctx)
			if err == nil && !s.started {
				// The supervisor before this one may have refused and been killed
				// without a usable nfs_csi file, so "clean" proves nothing. After an
				// accepted stop no stage exists that needs it.
				err = s.markKilled()
			}
			if err != nil {
				s.start, s.reason = false, err.Error()
			}
		}
		if !s.start && s.refuse(ctx) {
			return
		}
		if err := unix.Flock(int(s.rec.dir.Fd()), unix.LOCK_UN); err != nil {
			s.logger.Error("the records' lock was not given up", "error", err) // the daemon will refuse to start
		}
		s.serve(ctx)
	}
}

func (s *supervisor) tell(state, reason string, pid int) {
	_ = json.NewEncoder(s.output).Encode(superviseState{Supervisor: state, Listen: s.n.listen.String(), Client: s.n.client.String(), VolumeID: s.c.VolumeID, PID: pid, Reason: reason})
}

// takeRecords takes the lock that every daemon under nfs_csi holds. While another
// process has it, a daemon may be answering: this one starts nothing and waits.
// It returns true if the supervisor was told to stop meanwhile.
func (s *supervisor) takeRecords(ctx context.Context) (stopped bool) {
	if s.rec == nil {
		return false // nothing to take; no daemon is started without it
	}
	tick := time.NewTicker(superviseRetry)
	defer tick.Stop()
	var last time.Time
	for {
		err := unix.Flock(int(s.rec.dir.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			if !last.IsZero() {
				s.start, s.reason = false, "the other daemon has ended"
			}
			return false
		}
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if last.IsZero() || time.Since(last) >= superviseReminder {
			pid := s.otherPID(ctx)
			if last.IsZero() {
				s.tell("waiting", "another daemon uses "+s.rec.file.Dir, pid)
			}
			last = time.Now()
			s.logger.Error("another daemon has the CSI records; the supervisor starts nothing and takes over when it ends (pid 0: unknown)", "dir", s.rec.file.Dir, "pid", pid, "error", err)
		}
		if s.stopping {
			s.stopping = false
			if s.mayStop(ctx) {
				return true
			}
		}
		select {
		case <-tick.C:
		case sig := <-s.sigs:
			if s.stopping = isStop(sig); !s.stopping {
				s.logger.Warn("signal ignored: the running daemon is not this supervisor's", "signal", sig.String())
			}
		}
	}
}

// otherPID is the process that listens on the volume's admin socket, or 0. A daemon
// has that socket from shortly before it listens until shortly before it ends.
func (s *supervisor) otherPID(ctx context.Context) int {
	pid, _ := within(&s.volume, "the look at the admin socket", func() (int, error) {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		return admin.ServerPID(ctx, socketPath(s.c))
	}, nil)
	return pid
}

func isStop(sig os.Signal) bool { return sig == syscall.SIGTERM || sig == syscall.SIGINT }

// mayStop refuses a stop while a stage is recorded, in whatever state, or while the
// records cannot be read. Only under the records' lock is a yes final.
func (s *supervisor) mayStop(ctx context.Context) bool {
	stages, err := s.stages(ctx)
	if err != nil {
		s.logger.Error("stop refused: the CSI records cannot be read, so a guest may have the export mounted", "error", err)
		return false
	}
	for _, x := range stages {
		s.logger.Error("stop refused: a stage is recorded, so a guest may have the export mounted; unstage it first", "volume", x.Volume.String(), "view", x.View, "stage", x.Generation, "state", string(x.State))
	}
	return len(stages) == 0
}

func (s *supervisor) stages(ctx context.Context) ([]csirecord.Stage, error) {
	if s.rec == nil {
		return nil, errors.New("the nfs_csi file or its directory could not be used")
	}
	if s.elsewhere {
		return nil, errors.New("a daemon used another records directory, and a stage may be recorded there; repair the configuration and send SIGHUP")
	}
	dir := s.rec.file.Dir
	return within(&s.records, "reading the records", func() ([]csirecord.Stage, error) { return readStages(ctx, dir) }, nil)
}

func readStages(ctx context.Context, dir string) ([]csirecord.Stage, error) {
	fs, err := vfs.NewOS(ctx, filepath.Join(dir, "records"))
	if err != nil {
		return nil, err
	}
	stages, err := csirecord.ReadStages(ctx, fs)
	return stages, errors.Join(err, fs.Close())
}

// attach makes up for an nfs_csi file or directory that could not be used at the start.
// Then this supervisor holds both locks.
func (s *supervisor) attach(ctx context.Context) error {
	rec, err := within(&s.records, "reading nfs_csi", func() (*csiDir, error) {
		c, err := loadExportConfig(ctx, s.config)
		if err != nil {
			return nil, err
		}
		if mainExport(c) != mainExport(s.c) {
			return nil, errOtherExport
		}
		return openCSIDir(c)
	}, (*csiDir).close)
	if err != nil {
		return err
	}
	if err := unix.Flock(int(rec.dir.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		rec.close()
		return fmt.Errorf("another daemon uses %s: %w", rec.file.Dir, err)
	}
	s.rec = rec
	return s.markKilled() // it could not when refuse-all began
}

var errOtherExport = errors.New("the configuration names another export than the one supervised")

// What names the export or a lock must be what it was; the rest may be repaired.
func mainExport(c Config) [6]string {
	return [6]string{c.NFSListen, c.NFSClient, c.NodeID, c.VolumeID, c.VolumeDir, c.ControlDir}
}

func csiExport(f csiFile) [4]string { return [4]string{f.Dir, f.ClusterID, f.Worker, f.View} }

// check reads what would refuse a start of the daemon: the configuration, the keys, the
// node's identity, the volume's record and the stages. It changes nothing and takes no
// lock, so it also runs beside a daemon that serves. Still unknown after it: whether the
// volume's journal can be recovered; whether the records belong to this cluster and
// worker; whether the disk takes writes; whether the ports, the admin socket and the
// volume's lock will be free; and whatever changes after the look. The daemon finds
// those itself, and then the export refuses.
func (s *supervisor) check(ctx context.Context) (Config, error) {
	c, err := loadConfig(ctx, s.config)
	if err != nil {
		return c, err
	}
	h := &csiHost{}
	if h.file, h.cluster, err = loadCSI(c); err != nil {
		return c, err
	}
	if mainExport(c) != mainExport(s.c) || csiExport(h.file) != csiExport(s.rec.file) {
		return c, errOtherExport
	}
	if _, err := h.file.observer(c); err != nil {
		return c, err
	}
	held, err := s.rec.dir.Stat()
	if err != nil {
		return c, err
	}
	if now, err := os.Lstat(h.file.Dir); err != nil || !os.SameFile(held, now) {
		return c, errors.Join(fmt.Errorf("%s was replaced", h.file.Dir), err)
	}
	if err := h.file.checkFiles(); err != nil {
		return c, err
	}
	if _, err := inspectVolume(c); err != nil {
		return c, fmt.Errorf("the volume at %s cannot be opened: %w", c.VolumeDir, err)
	}
	for _, dir := range []string{h.file.Dir, filepath.Join(h.file.Dir, "records")} {
		if err := privateDir(dir); err != nil {
			return c, fmt.Errorf("nfs_csi: %w", err)
		}
	}
	if _, err := readStages(ctx, h.file.Dir); err != nil {
		return c, fmt.Errorf("the CSI records: %w", err)
	}
	n, err := nfsSettingsOf(c)
	if err != nil {
		return c, err
	}
	volume, err := fsapi.ParseUUID(c.VolumeID)
	if err != nil {
		return c, err
	}
	api, _, err := h.apiConfig(n, volume, s.logger)
	if err != nil {
		return c, err
	}
	api.Backend = struct{ csihostapi.Backend }{} // never called: this server never listens
	if _, err := csihostapi.New(api); err != nil {
		return c, err
	}
	_, closeClaims, err := openCSIClaims(ctx, h.file, h.cluster) // reads the files; needs no answer
	if err != nil {
		return c, err
	}
	return c, closeClaims()
}

// prepare makes a start of the daemon possible, or says why there is none. The
// caller holds the records' lock, unless there is none yet.
func (s *supervisor) prepare(ctx context.Context) error {
	if s.rec == nil {
		if err := s.attach(ctx); err != nil {
			return err
		}
	}
	c, err := within(&s.volume, "the check of the configuration and the volume", func() (Config, error) {
		c, err := s.check(ctx)
		if err != nil {
			return c, err
		}
		if volumeHeld(c) {
			return c, errVolumeHeld
		}
		return c, removeStaleSocket(c)
	}, nil)
	if err != nil {
		return err
	}
	s.ready = superviseReadyTimeout
	if c.NFSReadyTimeoutMS != 0 {
		s.ready = time.Duration(c.NFSReadyTimeoutMS) * time.Millisecond
	}
	return nil
}

var errVolumeHeld = errors.New("another process has the volume open")

// volumeHeld tells whether a process has the volume's lifecycle lock. A volume that
// cannot be opened is not held by a daemon that could still be starting.
func volumeHeld(c Config) bool {
	fd, err := unix.Open(filepath.Join(c.VolumeDir, "volume.json"), unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return false
	}
	defer func() { _ = unix.Close(fd) }()
	return errors.Is(unix.Flock(fd, unix.LOCK_SH|unix.LOCK_NB), unix.EWOULDBLOCK)
}

// markKilled records that the refusing server did not stop cleanly, whatever ends it.
func (s *supervisor) markKilled() error {
	if s.rec == nil {
		return nil
	}
	dir := s.rec.file.Dir
	_, err := within(&s.records, "writing the stop file", func() (struct{}, error) {
		if readStop(dir) == csihostapi.StopKilled {
			return struct{}{}, nil
		}
		return struct{}{}, writeStop(dir, csihostapi.StopKilled)
	}, nil)
	return err
}

// removeStaleSocket removes the admin socket that a killed daemon left, which would
// refuse the next start (NFS6-F1). Every process that makes this socket holds the
// volume's lifecycle lock until it has closed it. So with that lock in hand it has no
// owner; that nothing listens on it is checked too. Anything else stays. Only a copy of
// the volume with the same control_dir has another lock for the same socket.
func removeStaleSocket(c Config) (err error) {
	name := socketPath(c)
	if _, err := os.Lstat(name); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if _, err := inspectVolume(c); err != nil {
		return fmt.Errorf("the volume at %s cannot be opened: %w", c.VolumeDir, err)
	}
	fd, err := unix.Open(filepath.Join(c.VolumeDir, "volume.json"), unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unix.Close(fd)) }()
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return fmt.Errorf("admin socket preserved: the volume is in use: %w", err)
	}
	var st unix.Stat_t
	if err := unix.Lstat(name, &st); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFSOCK || st.Uid != uint32(os.Geteuid()) {
		return fmt.Errorf("%s preserved: not a socket of the daemon uid", name)
	}
	conn, err := net.DialTimeout("unix", name, 2*time.Second)
	if err == nil {
		return errors.Join(fmt.Errorf("%s preserved: a process answers there", name), conn.Close())
	}
	if !errors.Is(err, unix.ECONNREFUSED) {
		return fmt.Errorf("%s preserved: %w", name, err)
	}
	if err := os.Remove(name); err != nil {
		return err
	}
	return syncDir(c.ControlDir)
}

// firstLine hands the first line written to it to ready. It never blocks its writer.
type firstLine struct {
	ready chan []byte
	raw   []byte
	done  bool
}

func newFirstLine() *firstLine { return &firstLine{ready: make(chan []byte, 1)} }

func (f *firstLine) Write(p []byte) (int, error) {
	if !f.done {
		f.raw = append(f.raw, p...)
		if i := bytes.IndexByte(f.raw, '\n'); i >= 0 || len(f.raw) > 64<<10 {
			f.done = true
			f.ready <- f.raw[:max(i, 0)]
		}
	}
	return len(p), nil
}

// checkReady accepts only a daemon under nfs_csi on exactly this export, with the
// records whose lock this process knows: the configuration may have changed after
// prepare read it, and a stage in another directory would be unknown here.
func (s *supervisor) checkReady(line []byte) error {
	var r csiReady
	if err := json.Unmarshal(line, &r); err != nil {
		return fmt.Errorf("the daemon's ready line: %w", err)
	}
	listen, lerr := netip.ParseAddrPort(r.Listen)
	client, cerr := netip.ParseAddr(r.Client)
	volume, verr := fsapi.ParseUUID(r.VolumeID)
	want, werr := fsapi.ParseUUID(s.c.VolumeID)
	if err := errors.Join(lerr, cerr, verr, werr); err != nil || listen != s.n.listen || client != s.n.client || volume != want || r.CSIListen == "" || r.RefuseAll {
		return errors.Join(errors.New("the daemon serves another export than the one supervised"), err)
	}
	if s.elsewhere = r.CSIDir != s.rec.id; s.elsewhere {
		return fmt.Errorf("the daemon uses another records directory than %s", s.rec.file.Dir)
	}
	return nil
}

// serve runs the daemon until it was reaped, so that nothing of it is left: no
// listener, no lock. It sets what comes next: the daemon again only if it was
// asked to end and did so cleanly.
func (s *supervisor) serve(ctx context.Context) {
	s.start = false
	cmd, first, err := s.launch()
	if err != nil {
		s.reason = fmt.Sprintf("the daemon was not started: %v", err)
		return
	}
	s.started = true
	pid := cmd.Process.Pid
	s.tell("starting", "", pid)
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	timer := time.NewTimer(s.ready)
	defer timer.Stop()
	remind := time.NewTicker(superviseReminder)
	defer remind.Stop()
	var ready, ending, restart, survived bool
	var next []os.Signal // what follows if the daemon does not end in time
	kill := func(sigs ...os.Signal) {
		_ = cmd.Process.Signal(sigs[0]) // an error means that it has ended
		next = sigs[1:]
		timer.Reset(superviseGrace)
	}
	end := func(reason string, sigs ...os.Signal) {
		ending = true
		kill(sigs...)
		s.tell("ending", reason, pid)
	}
	why := "" // why the supervisor ends it unasked
	for {
		select {
		case line := <-first.ready:
			if ending {
				continue
			}
			if err := s.checkReady(line); err != nil {
				why = err.Error()
				end(why, syscall.SIGTERM, syscall.SIGQUIT, syscall.SIGKILL)
				continue
			}
			ready = true
			timer.Stop()
			s.tell("serving", "", pid)
			s.logger.Info("the daemon serves the export under supervision", "pid", pid)
		case <-timer.C:
			switch {
			case !ending:
				// SIGQUIT leaves a goroutine dump in the log.
				why = fmt.Sprintf("the daemon was not ready within %s", s.ready)
				end(why, syscall.SIGQUIT, syscall.SIGKILL)
			case len(next) > 0:
				s.logger.Error("the daemon does not end", "pid", pid, "signal", next[0].String())
				kill(next...)
			default:
				// It is blocked in the kernel and still has its locks and maybe the
				// port. Whatever answered now would be a second server.
				survived = true
				s.tell("unanswered", "the daemon survives SIGKILL", pid)
				s.logger.Error(survives, "pid", pid)
			}
		case <-remind.C:
			switch {
			case survived:
				s.logger.Error(survives, "pid", pid)
			case ending || !ready:
				s.logger.Error("nothing may answer the export: the daemon is starting or ending", "pid", pid, "ending", ending, "reason", why)
			}
		case sig := <-s.sigs:
			switch {
			case isStop(sig):
				if s.stopping || !s.mayStop(ctx) {
					continue
				}
				s.stopping = true
				if !ending {
					end("stop", syscall.SIGTERM, syscall.SIGQUIT, syscall.SIGKILL)
				}
			case !ready || ending:
				s.logger.Warn("signal ignored: the daemon is starting or ending", "signal", sig.String())
			case sig == syscall.SIGHUP:
				if _, err := within(&s.volume, "the check of the configuration", func() (Config, error) { return s.check(ctx) }, nil); err != nil {
					s.logger.Error("not restarted: the daemon goes on serving, but could not be started again", "pid", pid, "error", err)
					continue
				}
				s.logger.Info("restarting the daemon")
				restart = true
				end("restart", syscall.SIGTERM, syscall.SIGQUIT, syscall.SIGKILL)
			case sig == syscall.SIGUSR1: // fail for good (task 865)
				_ = cmd.Process.Signal(sig)
			}
		case err := <-done:
			if err == nil && (restart || s.stopping) {
				s.start = true
				return
			}
			s.reason = "the daemon exited: exit status 0"
			if err != nil {
				s.reason = fmt.Sprintf("the daemon exited: %v", err)
			}
			if why != "" {
				s.reason = why + "; " + s.reason
			}
			return
		}
	}
}

const survives = "NOTHING ANSWERS the export: the daemon survives SIGKILL, so it still has the volume; no second server is started until it has ended"

// launch starts the daemon in a process group of its own, so that a signal to the
// supervisor's group does not stop it. The daemon also has the reading end of its
// standard output: should the supervisor die first, the ready line does not kill it.
func (s *supervisor) launch() (*exec.Cmd, *firstLine, error) {
	cmd, err := superviseChild(s.config)
	if err != nil {
		return nil, nil, err
	}
	r, w, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	cmd.Stdout, cmd.Stderr, cmd.ExtraFiles = w, s.stderr, []*os.File{r}
	cmd.WaitDelay = superviseGrace
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	err = cmd.Start()
	_ = w.Close()
	if err != nil {
		_ = r.Close()
		return nil, nil, err
	}
	first := newFirstLine()
	go func() {
		_, _ = io.Copy(first, r) // until the daemon has ended
		_ = r.Close()
	}()
	return cmd, first, nil
}

// refuse answers every volume call with NFS3ERR_IO, from this process, until a stop
// is accepted (true) or an operator asks for the daemon with SIGHUP and it can be
// started (false). It returns only after its listener is closed. The caller holds
// the records' lock all the time, or has none; then only prepare can get it.
//
// The server starts before the stop file is written: a disk that hangs may delay this
// loop, but not the answers.
func (s *supervisor) refuse(ctx context.Context) (stopped bool) {
	var ready <-chan []byte
	var done chan error // nil while no server runs
	cancel := context.CancelFunc(func() {})
	failed := "" // why this process does not answer
	try := func() {
		// If the look itself fails or hangs, a daemon of these records is still
		// excluded by their lock, and any other server by the port.
		held, err := within(&s.volume, "the look at the volume's lock", func() (bool, error) { return volumeHeld(s.c), nil }, nil)
		if err != nil && failed == "" {
			s.logger.Warn("the volume's lock is unknown", "error", err)
		}
		if held {
			if text := errVolumeHeld.Error(); text != failed {
				failed = text
				pid := s.otherPID(ctx)
				s.tell("waiting", text, pid)
				s.logger.Error("another process has the volume open; the supervisor answers when it ends (pid 0: unknown)", "pid", pid, "volume_dir", s.c.VolumeDir, "reason", s.reason)
			}
			return
		}
		var run context.Context
		run, cancel = context.WithCancel(ctx)
		first := newFirstLine()
		ready, done = first.ready, make(chan error, 1)
		go func(done chan<- error) { done <- runNFSRefuseAll(run, s.c, first, s.logger) }(done)
	}
	quit := func() {
		cancel()
		if done != nil {
			<-done
		}
	}
	try()
	tick := time.NewTicker(superviseRetry)
	defer tick.Stop()
	reminded := time.Now()
	for {
		select {
		case <-ready:
			failed = ""
			s.tell("refusing", s.reason, 0)
			s.logger.Error("the export is not served: every volume call answers NFS3ERR_IO until an operator repairs the cause and sends SIGHUP", "reason", s.reason)
			if err := s.markKilled(); err != nil {
				s.logger.Error("the stop file was not written", "error", err)
			}
		case err := <-done:
			done = nil
			cancel()
			if text := fmt.Sprint(err); text != failed {
				failed = text
				s.tell("unanswered", text, 0)
				s.logger.Error("NOTHING ANSWERS the export: hard mounts wait; trying again", "error", text, "reason", s.reason)
			}
		case <-tick.C:
			if done == nil {
				try()
			}
			if time.Since(reminded) >= superviseReminder {
				reminded = time.Now()
				pid := 0
				if done == nil {
					pid = s.otherPID(ctx)
				}
				s.logger.Error("the export is still not served", "reason", s.reason, "not_answering", failed, "other_pid", pid)
			}
		case sig := <-s.sigs:
			switch {
			case isStop(sig):
				if s.mayStop(ctx) {
					quit()
					s.logger.Info("export supervisor stopped; no stage is recorded and nothing answers now")
					return true
				}
			case sig == syscall.SIGHUP:
				err := s.prepare(ctx)
				if err == nil {
					err = s.markKilled() // or the daemon might say that the last server stopped cleanly
				}
				if err != nil {
					s.logger.Error("the daemon cannot be started; the supervisor keeps refusing", "error", err)
					continue
				}
				quit()
				s.logger.Info("starting the daemon on an operator's request", "refused_because", strings.TrimSpace(s.reason))
				return false
			}
		}
	}
}
