//go:build linux

package nodemount

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"git.buetow.org/homelabfs/internal/guestmount"
)

// Code classifies an Error for the caller, which maps it to its own protocol.
type Code string

// Codes, with the gRPC status of docs/spec/CSI.md where it names one.
const (
	CodeInvalid     Code = "invalid"     // the request can never work
	CodeRefused     Code = "refused"     // conflicts with a record or an unknown mount; nothing was changed
	CodeUnavailable Code = "unavailable" // UNAVAILABLE: try again later
	CodeDeadline    Code = "deadline"    // DEADLINE_EXCEEDED: something still runs; the next call joins it
	CodeInternal    Code = "internal"    // INTERNAL
)

// Error is every error of this package's calls.
type Error struct {
	Code   Code
	Reason string // stable, for example "umount-busy"
	Err    error
}

func (e *Error) Error() string {
	if e.Err == nil {
		return "nodemount: " + e.Reason
	}
	return "nodemount: " + e.Reason + ": " + e.Err.Error()
}

func (e *Error) Unwrap() error { return e.Err }

func fail(code Code, reason, format string, args ...any) error {
	return &Error{Code: code, Reason: reason, Err: fmt.Errorf(format, args...)}
}

func reasonOf(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Reason
	}
	return ""
}

// Answer is what an export answers to volume calls.
type Answer string

// Answers. Anything else, the empty value included, counts as no answer.
const (
	AnswerServing  Answer = "serving"  // served
	AnswerRefusing Answer = "refusing" // NFS3ERR_IO
	AnswerWaiting  Answer = "waiting"  // NFS3ERR_JUKEBOX: a call can block
)

// StopKind says how the server last stopped.
type StopKind string

// Stop kinds.
const (
	StopClean   StopKind = "clean"
	StopKilled  StopKind = "killed"
	StopUnknown StopKind = "unknown"
)

// ExportState is the colocated host's report on one view's export.
type ExportState struct {
	Answer Answer
	// Authority identifies the export authority: daemon incarnation,
	// front-end epoch and closure authority vector, in the caller's encoding.
	// It must differ after every daemon restart and never come back.
	Authority string
	Stop      StopKind
}

// Export asks the colocated host about the export of a view. It is asked before
// every mount and umount attempt and must return when ctx ends.
type Export interface {
	ExportState(ctx context.Context, id Identity) (ExportState, error)
}

// Config configures a Manager.
type Config struct {
	// StateDir holds the records, child locks and child output. It must
	// exist on a local filesystem, belong to root, be closed to group and
	// other writers, and survive the driver.
	StateDir string
	// Server is the only address that is ever mounted: the colocated host's
	// on the host-only network.
	Server netip.Addr
	Export Export
	// Mount and Umount are the commands; default /usr/bin/mount and
	// /usr/bin/umount.
	Mount, Umount string
	Log           *slog.Logger // default slog.Default()
	// Observe, if set, gets every wait when it ends or gives up, after it is
	// durable: the hook for the driver's metric. A wait that gave up, or
	// showed a fault while its superblock lived, is given again when it ends:
	// count by Mount, Authority and First. Open gives the faults that a driver
	// recorded and died before it could report, so it may not use the Manager.
	Observe func(Record, Wait)
}

const (
	window       = 15 * time.Second // retries on EBUSY after a server restart
	retryEvery   = time.Second
	patience     = 15 * time.Second // how long one call waits for a child, a stat or another call
	exportBudget = 5 * time.Second
)

// Manager owns the node's NFS mounts. One process at a time can have one open
// on a state directory.
type Manager struct {
	c    Config
	sys  system
	run  runner
	opts []string // mount options before the ports
	lock *os.File

	mu      sync.Mutex // guards the map and every entry's record
	entries map[string]*entry
}

// entry is what the Manager knows about one target path.
type entry struct {
	turn chan struct{} // holds one token: the right to work on the target
	rec  Record        // guarded by Manager.mu; Phase "" before the first record

	// orphan is the file of a new generation whose first record could not be
	// written for certain; guarded by Manager.mu. It must go before the caller may
	// treat that generation as unrecorded: the next driver would find a live one.
	orphan string

	// Owned by the holder of the turn.
	child *child    // the child that rec.Child names
	stat  *statCall // an identity check that may be blocked
}

type statCall struct {
	done   chan struct{}
	device string
	inode  uint64
	err    error
}

// Open loads the records and finds the children of an earlier driver process.
// It changes no mount.
func Open(c Config) (*Manager, error) {
	sys := hostSystem()
	if testOptions != nil { // PrivateNamespaceForTest: the private namespace is the point there
		sys.placement = func() error { return nil }
	}
	m, err := open(c, sys, nil)
	if err == nil && testOptions != nil {
		m.opts = testOptions
	}
	return m, err
}

func open(c Config, sys system, run runner) (_ *Manager, err error) {
	if c.Mount == "" {
		c.Mount = "/usr/bin/mount"
	}
	if c.Umount == "" {
		c.Umount = "/usr/bin/umount"
	}
	if c.Log == nil {
		c.Log = slog.Default()
	}
	if !filepath.IsAbs(c.Mount) || !filepath.IsAbs(c.Umount) || c.Export == nil || checkPath(c.StateDir) != nil ||
		!c.Server.IsValid() || c.Server.Zone() != "" || c.Server.Is4In6() || c.Server.IsUnspecified() || c.Server.IsMulticast() {
		return nil, fail(CodeInvalid, "config", "state directory, server address, export or command paths")
	}
	if err := sys.placement(); err != nil {
		return nil, &Error{Code: CodeRefused, Reason: "wrong-namespace", Err: err}
	}
	lock, err := lockStateDir(c.StateDir)
	if err != nil {
		return nil, &Error{Code: CodeRefused, Reason: "state-directory", Err: err}
	}
	defer func() {
		if err != nil {
			_ = lock.Close()
		}
	}()
	if run == nil {
		run = processes{dir: c.StateDir, boottime: sys.boottime}
	}
	m := &Manager{c: c, sys: sys, run: run, opts: guestmount.FixedOptions, lock: lock, entries: map[string]*entry{}}
	if err := m.reload(); err != nil {
		return nil, &Error{Code: CodeInternal, Reason: "records", Err: err}
	}
	return m, nil
}

// lockStateDir keeps a second driver process out for as long as it is open.
func lockStateDir(dir string) (*os.File, error) {
	d, err := os.OpenFile(dir, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	var st unix.Stat_t
	if err = unix.Fstat(int(d.Fd()), &st); err == nil {
		if st.Uid != uint32(os.Geteuid()) || st.Mode&0o022 != 0 {
			err = errors.New("another user owns it or can write to it")
		} else if err = unix.Flock(int(d.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
			err = &fs.PathError{Op: "flock (is another driver running?)", Path: dir, Err: err}
		}
	}
	if err != nil {
		_ = d.Close()
		return nil, err
	}
	return d, nil
}

// Close releases the state directory. It waits for nothing: running children go
// on, and the next Open joins them. No call may run or follow.
func (m *Manager) Close() error { return m.lock.Close() }

func (m *Manager) reload() error {
	records, err := load(m.c.StateDir)
	if err != nil {
		return err
	}
	bootID, err := m.sys.bootID()
	if err != nil || bootID == "" {
		return fmt.Errorf("boot ID: %q, %w", bootID, err)
	}
	for _, r := range records {
		changed := false
		if r.BootID != bootID && !r.Phase.retired() {
			r.Phase, r.Child = PhaseRebooted, ""
			if n := len(r.Waits); n > 0 && r.Waits[n-1].Outcome != OutcomeUnmounted {
				w := &r.Waits[n-1]
				w.unconfirm()
				w.Outcome = OutcomeRebooted
				if d := defect(*w); d != w.Defect {
					w.Defect, w.Unreported = d, true
				}
			}
			if err := save(m.c.StateDir, r); err != nil { // before it is reported
				return err
			}
		}
		for i, w := range r.Waits { // the last driver died before it could say so
			if w.Unreported {
				m.reportWait(r, w, slog.LevelError)
				r.Waits[i].Unreported, changed = false, true
			}
		}
		if changed {
			if err := save(m.c.StateDir, r); err != nil {
				return err
			}
		}
		e := m.entries[r.Target]
		switch {
		case e == nil:
			e = newEntry()
			m.entries[r.Target] = e
		case !e.rec.Phase.retired() && !r.Phase.retired():
			return fmt.Errorf("two live records for %s", r.Target)
		case !e.rec.Phase.retired() || r.Phase.retired() && r.ID.older(e.rec.ID):
			continue
		}
		e.rec = r
	}
	for _, e := range m.entries {
		if e.rec.Child == "" {
			continue
		}
		if e.child, err = m.run.adopt(e.rec.key()); err != nil {
			return err
		}
	}
	return nil
}

func newEntry() *entry {
	e := &entry{turn: make(chan struct{}, 1)}
	e.turn <- struct{}{}
	return e
}

// Records returns the newest record of every target.
func (m *Manager) Records() []Record {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Record
	for _, e := range m.entries {
		if e.rec.Phase != "" {
			out = append(out, e.rec.clone())
		}
	}
	return out
}

// Lookup returns the newest record of target.
func (m *Manager) Lookup(target string) (Record, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.entries[target]
	if e == nil || e.rec.Phase == "" {
		return Record{}, false
	}
	return e.rec.clone(), true
}

// acquire waits for the turn on target. A second call on a target thereby
// joins the first one and then finds what it left.
func (m *Manager) acquire(ctx context.Context, target string) (*entry, error) {
	m.mu.Lock()
	e := m.entries[target]
	if e == nil {
		e = newEntry()
		m.entries[target] = e
	}
	m.mu.Unlock()
	t := time.NewTimer(patience)
	defer t.Stop()
	select {
	case <-e.turn:
		return e, nil
	case <-ctx.Done():
	case <-t.C:
	}
	return nil, fail(CodeDeadline, "call-running", "another call works on %s", target)
}

func (e *entry) release() { e.turn <- struct{}{} }

// get returns the record; the caller holds the turn.
func (m *Manager) get(e *entry) Record {
	m.mu.Lock()
	defer m.mu.Unlock()
	return e.rec.clone()
}

// update changes the record durably. change sees all records under the lock, so
// a check across targets and the change are one step. If it or the write
// fails, the record in memory stays as it was.
func (m *Manager) update(e *entry, change func(*Record) error) (Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := e.rec.clone()
	if err := change(&r); err != nil {
		return e.rec.clone(), err
	}
	if err := e.settle(); err != nil {
		return e.rec.clone(), err
	}
	if err := save(m.c.StateDir, r); err != nil {
		if e.rec.Phase == "" || e.rec.key() != r.key() {
			e.orphan = filepath.Join(m.c.StateDir, r.key()+recordSuffix)
			_ = e.settle()
		}
		return e.rec.clone(), &Error{Code: CodeInternal, Reason: "record-write", Err: err}
	}
	e.rec = r
	return r.clone(), nil
}

// remove is a variable so that a test can fail it.
var remove = os.Remove

// settle removes the orphan, if there is one. The caller holds m.mu. The next
// driver of this boot sees the removal whether or not it is durable, and after a
// reboot the record would be retired.
func (e *entry) settle() error {
	if e.orphan == "" {
		return nil
	}
	if err := remove(e.orphan); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return &Error{Code: CodeInternal, Reason: "record-write", Err: err}
	}
	e.orphan = ""
	return nil
}

// start records that a child may run and then starts it. An attempt that change
// announced (Wait.Starting) is confirmed or taken back afterwards.
func (m *Manager) start(e *entry, kind string, argv []string, change func(*Record) error) (Record, error) {
	r, err := m.update(e, func(r *Record) error {
		r.Child = kind
		return change(r)
	})
	if err != nil {
		return r, err
	}
	e.child, err = m.run.start(r.key(), argv)
	if errors.Is(err, errRunning) {
		// Never double it: leave the record naming a child and join that one.
		if e.child, err = m.run.adopt(r.key()); err == nil {
			err = errRunning
		}
		r, uerr := m.announced(e, false)
		return r, &Error{Code: CodeDeadline, Reason: kind + "-running", Err: errors.Join(err, uerr)}
	}
	if err != nil {
		_, aerr := m.announced(e, false)
		r, uerr := m.update(e, func(r *Record) error { r.Child = ""; return nil })
		return r, &Error{Code: CodeInternal, Reason: kind + "-not-started", Err: errors.Join(err, aerr, uerr)}
	}
	return m.announced(e, true)
}

// announced settles the attempt that the last wait announced, if any: its child
// was started, or certainly was not.
func (m *Manager) announced(e *entry, started bool) (Record, error) {
	r := m.get(e)
	if n := len(r.Waits); n == 0 || !r.Waits[n-1].Starting {
		return r, nil
	}
	return m.update(e, func(r *Record) error {
		w := &r.Waits[len(r.Waits)-1]
		w.Starting = false
		if !started {
			w.Attempts--
		}
		return nil
	})
}

// join waits for the entry's child and takes it out of the record. A record
// that names a child nobody runs any more gives a nil child: the driver
// restarted and the child ended meanwhile.
func (m *Manager) join(ctx context.Context, e *entry) (*child, Record, error) {
	r := m.get(e)
	if r.Child == "" {
		return nil, r, nil
	}
	c := e.child
	if c != nil {
		if err := wait(ctx, c.done); err != nil {
			return nil, r, fail(CodeDeadline, r.Child+"-running", "%s of %s has not returned", r.Child, r.Target)
		}
	}
	r, err := m.update(e, func(r *Record) error {
		if n := len(r.Waits); c != nil && r.Child == "umount" && n > 0 {
			r.Waits[n-1].Starting, r.Waits[n-1].Last = false, c.finished
			r.Waits[n-1].LastWorked = c.known && c.code == 0
			r.Waits[n-1].Busy = r.Waits[n-1].Busy || c.busy()
		}
		r.Child = ""
		return nil
	})
	if err == nil {
		e.child = nil
	}
	return c, r, err
}

// wait waits for done, at most patience.
func wait(ctx context.Context, done <-chan struct{}) error {
	t := time.NewTimer(patience)
	defer t.Stop()
	select {
	case <-done:
		return nil
	default:
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return context.DeadlineExceeded
	}
}

func (m *Manager) export(ctx context.Context, id Identity) (ExportState, error) {
	ctx, cancel := context.WithTimeout(ctx, exportBudget)
	defer cancel()
	s, err := m.c.Export.ExportState(ctx, id)
	if err != nil {
		return s, &Error{Code: CodeUnavailable, Reason: "export-unknown", Err: err}
	}
	if s.Authority == "" {
		return s, fail(CodeUnavailable, "export-unknown", "the host named no export authority")
	}
	if s.Stop != StopClean && s.Stop != StopKilled {
		s.Stop = StopUnknown
	}
	return s, nil
}

// one returns the only mount at target: nil for none, an error for a stack.
func (m *Manager) one(target string) (*mountEntry, error) {
	all, err := m.sys.mounts()
	if err != nil {
		return nil, &Error{Code: CodeInternal, Reason: "mountinfo", Err: err}
	}
	switch here := at(all, target); len(here) {
	case 0:
		return nil, nil
	case 1:
		return &here[0], nil
	default:
		return nil, fail(CodeRefused, "stacked-mounts", "%d mounts at %s", len(here), target)
	}
}
