package daemoncli

// The one automatic restart of a daemon that was killed from outside (task mc5, slice 2,
// docs/design/Restart-after-kill.md), off by default: only with nfs_restart_after_kill.
//
// It gives up nothing that keeps two servers apart (supervise.go). The decision falls after
// the daemon was reaped and under the records' lock, and the start is the one that SIGHUP
// makes: the same checks, the same locks, one child. What is new is only that nobody asked for it,
// so everything that is not known for sure is a no:
//
//   - it is written to killed.json, durably, before the daemon is started. While that file
//     is there, no other automatic restart is made, by whatever supervisor. Only an
//     operator's SIGHUP whose daemon then serves removes it;
//   - a no is written there too, and a new supervisor that finds it refuses until SIGHUP;
//   - it takes over nothing that an operator prepared for later: the configuration and the
//     program must be those that the killed daemon was started with;
//   - the new daemon has one deadline from the end of the killed one until it answers the
//     guest. Then it is ended and the export answers NFS3ERR_IO.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"syscall"
	"time"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/vfs"
)

// killedFile is in the nfs_csi directory. Only the supervisor, the holder of
// supervisor.lock, reads, writes and removes it.
const killedFile = "killed.json"

const (
	verdictRestarted = "restarted"
	verdictRefused   = "refused"
)

// killedRecord is what killedFile holds. PID, Status and Time are for people only: no
// decision rests on them.
type killedRecord struct {
	FormatVersion int       `json:"format_version"`
	Verdict       string    `json:"verdict"`
	Reason        string    `json:"reason"`
	Stage         uint64    `json:"stage,omitempty"`
	Time          time.Time `json:"time"`
	PID           int       `json:"pid"`
	Status        string    `json:"status"`
}

var killedRecordFields = []string{"format_version", "verdict", "reason", "stage", "time", "pid", "status"}

// readKilled gives fs.ErrNotExist without a file. What it cannot understand is an error.
func readKilled(dir string) (k killedRecord, err error) {
	if err := readJSON(filepath.Join(dir, killedFile), &k); err != nil {
		return k, err
	}
	if k.FormatVersion != formatVersion || k.Verdict != verdictRestarted && k.Verdict != verdictRefused {
		return k, fmt.Errorf("format %d with verdict %q is not known", k.FormatVersion, k.Verdict)
	}
	return k, nil
}

// writeKilled replaces the file durably.
func writeKilled(ctx context.Context, dir string, k killedRecord) error {
	raw, err := json.MarshalIndent(k, "", "  ")
	if err != nil {
		return err
	}
	temp := killedFile + ".tmp"
	if err := os.Remove(filepath.Join(dir, temp)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err // what a killed supervisor left could not be removed
	}
	root, err := vfs.NewOS(ctx, dir)
	if err != nil {
		return err
	}
	return errors.Join(vfs.PublishFile(ctx, root, temp, killedFile, append(raw, '\n'), nil), root.Close())
}

func (s *supervisor) record(verdict, reason string, stage uint64, e *ended) killedRecord {
	return killedRecord{FormatVersion: formatVersion, Verdict: verdict, Reason: reason, Stage: stage, Time: e.at.UTC(), PID: e.pid, Status: statusText(e.status)}
}

// decide says what follows a daemon that ended unasked, and does so before this process
// answers: a guest that is to wait must not get one NFS3ERR_IO. The caller holds the records'
// lock and no daemon runs. After a kill it takes milliseconds, and at most supervisePipe and
// five times superviseCheck if disks or the claim store hang; all of that counts against the
// deadline. After any other end it looks at nothing, so the answer is as quick as without the key.
func (s *supervisor) decide(ctx context.Context) {
	e := s.last
	if e == nil || s.start {
		return
	}
	against, stage := e.against(), uint64(0)
	if against == "" {
		var err error
		s.tell("ending", s.reason+"; looking whether it can be started again", 0) // nobody answers meanwhile
		if stage, err = s.restartable(ctx); err == nil {
			err = s.spend(ctx, stage, e)
		}
		if err != nil {
			against = err.Error()
		}
	}
	s.conclude(against)
	if against == "" {
		s.start, s.deadline = true, e.at.Add(superviseRestart)
	}
}

// notAfterAll takes the decision back because the start itself is not possible any more.
func (s *supervisor) notAfterAll(err error) error {
	k, readErr := s.recorded()
	if s.deadline = (time.Time{}); readErr == nil {
		k.Verdict, k.Reason = verdictRefused, err.Error()
		s.no = &k
	}
	s.logger.Error(noRestartNow, "because", err)
	return fmt.Errorf("%s; %s: %w", s.reason, noRestartNow, err)
}

func (s *supervisor) recorded() (killedRecord, error) {
	dir := s.rec.file.Dir
	return within(&s.records, "reading "+killedFile, func() (killedRecord, error) { return readKilled(dir) }, nil)
}

// spend records the restart before it is made. If that fails there is none.
func (s *supervisor) spend(ctx context.Context, stage uint64, e *ended) error {
	k, dir := s.record(verdictRestarted, "killed from outside", stage, e), s.rec.file.Dir
	_, err := within(&s.records, "writing "+killedFile, func() (struct{}, error) { return struct{}{}, writeKilled(ctx, dir, k) }, nil)
	if err != nil {
		return fmt.Errorf("the restart cannot be recorded: %w", err)
	}
	return nil
}

// unspent requires that no automatic restart was made, and nothing refused, since an operator
// last looked.
func (s *supervisor) unspent() error {
	k, err := s.recorded()
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("%s cannot be read, so it is not known whether the one restart was made: %w", killedFile, err)
	case k.Verdict == verdictRestarted:
		return fmt.Errorf("the one restart was made after the kill of %s, and no operator has sent SIGHUP since", k.Time.Format(time.RFC3339))
	}
	return fmt.Errorf("a restart was refused at %s and no operator has sent SIGHUP since: %s", k.Time.Format(time.RFC3339), k.Reason)
}

// recall is for a new supervisor's first start: the refusal of the one before it holds until
// SIGHUP. A restart that was made does not stop this start, which is an operator's; it only
// stays spent.
func (s *supervisor) recall() error {
	if !s.judges {
		return nil
	}
	k, err := s.recorded()
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("%s cannot be read, so it is not known whether the last supervisor refused; look at it and send SIGHUP: %w", killedFile, err)
	case k.Verdict == verdictRefused:
		return fmt.Errorf("the last supervisor refused at %s, and no operator has sent SIGHUP since: %s", k.Time.Format(time.RFC3339), k.Reason)
	}
	s.logger.Warn("the one automatic restart is spent until SIGHUP", "restarted_after", k.Time)
	return nil
}

// keepNo records the last refusal for the next supervisor. The export answers IO already, or
// another process has the volume. If it cannot be written, only the next supervisor does not know.
func (s *supervisor) keepNo(ctx context.Context) {
	k := s.no
	if s.no = nil; k == nil || s.rec == nil {
		return
	}
	dir := s.rec.file.Dir
	if _, err := within(&s.records, "writing "+killedFile, func() (struct{}, error) { return struct{}{}, writeKilled(ctx, dir, *k) }, nil); err != nil {
		s.logger.Error("the refusal was not recorded: a new supervisor would start the daemon", "error", err)
	}
}

// arm allows one automatic restart again. The operator who sent SIGHUP has looked, and the
// daemon serves.
func (s *supervisor) arm() {
	dir := s.rec.file.Dir
	removed, err := within(&s.records, "removing "+killedFile, func() (bool, error) {
		err := os.Remove(filepath.Join(dir, killedFile))
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return true, errors.Join(err, syncDir(dir))
	}, nil)
	switch {
	case err != nil:
		s.logger.Error("the automatic restart stays spent; send SIGHUP again once this is repaired", "error", err)
	case removed:
		s.logger.Info("one automatic restart after a kill is allowed again")
	}
}

// asStarted requires the configuration and the program that the killed daemon was started
// with. SIGHUP takes over what was changed since; a restart that nobody asked for must not. A
// key such as trim cannot be taken back once a daemon has run with it.
func (s *supervisor) asStarted(now checked) error {
	if !reflect.DeepEqual(now, s.begun) {
		return errors.New("the configuration was changed since the daemon was started; only SIGHUP takes it over")
	}
	cmd, err := superviseChild(s.config)
	if err != nil {
		return err
	}
	st, err := os.Stat(cmd.Path)
	if err != nil {
		return err
	}
	if was := s.program; was == nil || !os.SameFile(was, st) || !was.ModTime().Equal(st.ModTime()) || was.Size() != st.Size() {
		return fmt.Errorf("%s was replaced since the daemon was started; only SIGHUP starts another version", cmd.Path)
	}
	return nil
}

// startLimit is the time that the daemon has until its ready line.
func (s *supervisor) startLimit() time.Duration {
	if s.deadline.IsZero() {
		return s.ready
	}
	return min(s.ready, time.Until(s.deadline))
}

// prove waits, after an automatic restart, until the daemon answers the guest from the
// volume. Ready alone does not say that: it may answer JUKEBOX as long as it cannot read the
// claim. If it answers IO instead, or the deadline passes, it is ended.
func (d *child) prove(ctx context.Context, a answer) {
	if a.err != nil {
		return // the deadline decides
	}
	switch csihostapi.Answer(a.csi.Answer) {
	case csihostapi.AnswerServing:
		d.deadline = time.Time{}
		d.timer.Stop()
		d.watch.stop()
		d.serving(ctx)
	case csihostapi.AnswerRefusing:
		d.why = "the restarted daemon answers NFS3ERR_IO itself"
		d.end(d.why, syscall.SIGTERM, syscall.SIGQUIT, syscall.SIGKILL)
	}
}
