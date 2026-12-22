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
//     look at the records under the lock is final;
//   - the kernel gives an address and port to one listener.
//
// It never decides that a daemon which still runs is dead. In doubt it answers
// NFS3ERR_IO, and only an operator (SIGHUP) brings the daemon back.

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
	"syscall"
	"time"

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
	superviseReadyTimeout = 2 * time.Minute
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
	// Supervisor is serving (the daemon answers), refusing (this process answers
	// NFS3ERR_IO), waiting (another daemon has the records) or unanswered (the
	// refuse-all server cannot listen).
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
	file   csiFile
	dir    *os.File // stays open: the lock on it must need no disk
	sigs   <-chan os.Signal
	output io.Writer
	stderr io.Writer
	logger *slog.Logger

	start    bool   // run the daemon next; otherwise refuse
	reason   string // why not
	stopping bool   // a stop was accepted; decide again once the daemon is gone
}

// runNFSSupervise runs until a stop is accepted. ctx ends with the first SIGTERM,
// which may be refused, so only its state before the start counts.
func runNFSSupervise(ctx context.Context, config string, c Config, output, stderr io.Writer, logger *slog.Logger) error {
	n, err := nfsSettingsOf(c)
	if err != nil {
		return err
	}
	if n == nil || c.NFSCSI == "" {
		return errors.New("nfs-supervise requires the nfs keys with nfs_csi (off by default)")
	}
	file, _, err := loadCSI(c)
	if err != nil {
		return err
	}
	if err := privateDir(file.Dir); err != nil {
		return fmt.Errorf("nfs_csi: %w (nfs-csi-init creates it; if mounts of the export exist, restore it and run nfs-serve --refuse-all meanwhile)", err)
	}
	lock, err := os.OpenFile(filepath.Join(file.Dir, superviseLock), os.O_RDWR|os.O_CREATE|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return fmt.Errorf("another supervisor uses %s: %w", file.Dir, err)
	}
	dir, err := os.Open(file.Dir)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	// SIGPIPE too: a lost log reader must not end the last server of a hard mount.
	sigs := make(chan os.Signal, 16)
	signal.Notify(sigs, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP, syscall.SIGUSR1, syscall.SIGUSR2, syscall.SIGPIPE)
	defer signal.Stop(sigs)
	if err := ctx.Err(); err != nil {
		return err
	}
	s := &supervisor{config: config, c: c, n: n, file: file, dir: dir, sigs: sigs, output: output, stderr: stderr, logger: logger, start: true}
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
			if err := s.prepare(ctx); err != nil {
				s.start, s.reason = false, err.Error()
			}
		}
		if !s.start && s.refuse(ctx) {
			return
		}
		if err := unix.Flock(int(s.dir.Fd()), unix.LOCK_UN); err != nil {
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
	tick := time.NewTicker(superviseRetry)
	defer tick.Stop()
	var last time.Time
	for {
		err := unix.Flock(int(s.dir.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			if !last.IsZero() {
				s.start, s.reason = false, "the other daemon has ended"
			}
			return false
		}
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if last.IsZero() {
			s.tell("waiting", "another daemon uses "+s.file.Dir, 0)
		}
		if time.Since(last) >= superviseReminder {
			last = time.Now()
			s.logger.Error("another daemon has the CSI records; the supervisor starts nothing and takes over when it ends", "dir", s.file.Dir, "error", err)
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
	fs, err := vfs.NewOS(ctx, filepath.Join(s.file.Dir, "records"))
	if err != nil {
		return nil, err
	}
	stages, err := csirecord.ReadStages(ctx, fs)
	return stages, errors.Join(err, fs.Close())
}

// prepare makes a start of the daemon possible, or says why there is none. The
// caller holds the records' lock.
func (s *supervisor) prepare(ctx context.Context) error {
	c, err := loadConfig(ctx, s.config)
	if err != nil {
		return err
	}
	file, _, err := loadCSI(c)
	if err != nil {
		return err
	}
	// What names the export or a lock must be what it was; the rest may be repaired.
	export := func(c Config, f csiFile) [10]string {
		return [10]string{c.NFSListen, c.NFSClient, c.NodeID, c.VolumeID, c.VolumeDir, c.ControlDir, f.Dir, f.ClusterID, f.Worker, f.View}
	}
	if export(c, file) != export(s.c, s.file) {
		return errors.New("the configuration names another export than the one supervised")
	}
	held, err := s.dir.Stat()
	if err != nil {
		return err
	}
	if now, err := os.Lstat(file.Dir); err != nil || !os.SameFile(held, now) {
		return errors.Join(fmt.Errorf("%s was replaced", file.Dir), err)
	}
	return removeStaleSocket(c)
}

// removeStaleSocket removes the admin socket that a killed daemon left, which would
// refuse the next start (NFS6-F1). Every process that makes this socket holds the
// volume's lifecycle lock until it has closed it. So with that lock in hand it has no
// owner; that nothing listens on it is checked too. Anything else stays.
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

// checkReady accepts only a daemon under nfs_csi on exactly this export: the
// configuration may have changed after prepare read it.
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
	return nil
}

// serve runs the daemon until it was reaped, so that nothing of it is left: no
// listener, no lock. It sets what comes next: the daemon again only if it was
// asked to end and did so cleanly.
func (s *supervisor) serve(ctx context.Context) {
	s.start = false
	cmd, err := superviseChild(s.config)
	if err != nil {
		s.reason = fmt.Sprintf("the daemon was not started: %v", err)
		return
	}
	first := newFirstLine()
	cmd.Stdout, cmd.Stderr = first, s.stderr
	cmd.WaitDelay = superviseGrace
	// Its own group: a signal to the supervisor's group must not stop the daemon.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		s.reason = fmt.Sprintf("the daemon was not started: %v", err)
		return
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	timer := time.NewTimer(superviseReadyTimeout)
	defer timer.Stop()
	var next []os.Signal // what follows if the daemon does not end in time
	end := func(sigs ...os.Signal) {
		_ = cmd.Process.Signal(sigs[0]) // an error means that it has ended
		next = sigs[1:]
		timer.Reset(superviseGrace)
	}
	var ready, ending, restart bool
	why := "" // why the supervisor ends it unasked
	for {
		select {
		case line := <-first.ready:
			if ending {
				continue
			}
			if err := s.checkReady(line); err != nil {
				why, ending = err.Error(), true
				end(syscall.SIGTERM, syscall.SIGQUIT, syscall.SIGKILL)
				continue
			}
			ready = true
			timer.Stop()
			s.tell("serving", "", cmd.Process.Pid)
			s.logger.Info("the daemon serves the export under supervision", "pid", cmd.Process.Pid)
		case <-timer.C:
			switch {
			case !ending:
				// SIGQUIT leaves a goroutine dump in the log.
				why, ending = fmt.Sprintf("the daemon was not ready within %s", superviseReadyTimeout), true
				end(syscall.SIGQUIT, syscall.SIGKILL)
			case len(next) > 0:
				s.logger.Error("the daemon does not end", "pid", cmd.Process.Pid, "signal", next[0].String())
				end(next...)
			}
		case sig := <-s.sigs:
			switch {
			case isStop(sig):
				if s.stopping || !s.mayStop(ctx) {
					continue
				}
				s.stopping = true
				if !ending {
					ending = true
					end(syscall.SIGTERM, syscall.SIGQUIT, syscall.SIGKILL)
				}
			case !ready || ending:
				s.logger.Warn("signal ignored: the daemon is starting or ending", "signal", sig.String())
			case sig == syscall.SIGHUP:
				s.logger.Info("restarting the daemon")
				restart, ending = true, true
				end(syscall.SIGTERM, syscall.SIGQUIT, syscall.SIGKILL)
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

// refuse answers every volume call with NFS3ERR_IO, from this process, until a stop
// is accepted (true) or an operator asks for the daemon with SIGHUP and it can be
// started (false). It returns only after its listener is closed. The caller holds
// the records' lock all the time.
//
// The server starts before anything is written or logged: a disk or a log reader
// that hangs may block this loop, but not the answers.
func (s *supervisor) refuse(ctx context.Context) (stopped bool) {
	var first *firstLine
	var done chan error // nil while no server runs
	cancel := context.CancelFunc(func() {})
	listen := func() {
		var run context.Context
		run, cancel = context.WithCancel(ctx)
		first, done = newFirstLine(), make(chan error, 1)
		go func(out io.Writer, done chan<- error) { done <- runNFSRefuseAll(run, s.c, out, s.logger) }(first, done)
	}
	quit := func() {
		cancel()
		if done != nil {
			<-done
		}
	}
	listen()
	tick := time.NewTicker(superviseRetry)
	defer tick.Stop()
	failed := ""
	reminded := time.Now()
	for {
		select {
		case <-first.ready:
			failed = ""
			s.tell("refusing", s.reason, 0)
			s.logger.Error("the export is not served: every volume call answers NFS3ERR_IO until an operator repairs the cause and sends SIGHUP", "reason", s.reason)
			// This server counts as one that did not stop cleanly, whatever ends it.
			if readStop(s.file.Dir) != csihostapi.StopKilled {
				if err := writeStop(s.file.Dir, csihostapi.StopKilled); err != nil {
					s.logger.Error("the stop file was not written", "error", err)
				}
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
				listen()
			}
			if time.Since(reminded) >= superviseReminder {
				reminded = time.Now()
				s.logger.Error("the export is still not served", "reason", s.reason, "not_listening", failed)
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
				if err := s.prepare(ctx); err != nil {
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
