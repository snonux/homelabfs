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
//     operator's SIGHUP removes it, once its daemon serves or no stage is left to serve;
//   - a no is written there too, and a new supervisor that finds it refuses until SIGHUP;
//   - it takes over nothing that an operator prepared for later: the configuration and the
//     program must be those that the killed daemon was started with, and the new daemon
//     refuses if it read anything else than what was checked (supervise_checked.go);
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
	"git.buetow.org/homelabfs/internal/csirecord"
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
	Spent         bool      `json:"spent,omitempty"` // of a refusal: the one restart was used before. For the alarm only
	Time          time.Time `json:"time"`
	PID           int       `json:"pid"`
	Status        string    `json:"status"`
}

var killedRecordFields = []string{"format_version", "verdict", "reason", "stage", "spent", "time", "pid", "status"}

// used says whether the one automatic restart was made. Then only SIGHUP allows another.
func (k killedRecord) used() bool { return k.Spent || k.Verdict == verdictRestarted }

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
	return killedRecord{FormatVersion: formatVersion, Verdict: verdict, Reason: reason, Stage: stage, Spent: s.used, Time: e.at.UTC(), PID: e.pid, Status: statusText(e.status)}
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

// setUsed tells the alarm whether a daemon was killed and its one automatic restart is used. No
// decision rests on it: those read killedFile.
func (s *supervisor) setUsed(used bool) {
	s.used = used
	s.report.setSpent(used)
}

// remember takes over what an earlier supervisor recorded: an alarm that it gave must not end
// because it did. It runs before this supervisor does anything, and again whenever the first look
// may have missed the file: once nfs_csi can be used, and before the first daemon under the key.
// What cannot be read is no reason for this alarm; recall refuses then, which has one of its own.
func (s *supervisor) remember() {
	if s.rec == nil || !s.c.NFSRestartAfterKill && !s.judges {
		return
	}
	if k, err := s.recorded(); err == nil && k.used() {
		s.setUsed(true)
	}
}

// notAfterAll takes the decision back because the start itself is not possible any more.
func (s *supervisor) notAfterAll(err error) error {
	k := s.spent
	k.Verdict, k.Reason, k.Spent = verdictRefused, err.Error(), true
	s.deadline, s.no, s.noFailed = time.Time{}, &k, false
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
	s.spent = k
	s.setUsed(true)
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
	}
	if k.used() {
		s.setUsed(true) // the looks of remember may both have failed
	}
	if k.Verdict == verdictRefused {
		return fmt.Errorf("the last supervisor refused at %s, and no operator has sent SIGHUP since: %s", k.Time.Format(time.RFC3339), k.Reason)
	}
	s.logger.Warn("the one automatic restart is spent until SIGHUP", "restarted_after", k.Time)
	return nil
}

// keepNo records the last refusal for the next supervisor. The export answers IO already, or
// another process has the volume. What cannot be written is tried again as long as this process
// refuses: until then a new supervisor would not know. An earlier write that still hangs goes
// first, so it cannot replace this one later.
func (s *supervisor) keepNo(ctx context.Context) {
	if s.no == nil || s.rec == nil {
		return
	}
	k, dir := *s.no, s.rec.file.Dir
	_, err := within(&s.records, "writing "+killedFile, func() (struct{}, error) { return struct{}{}, writeKilled(ctx, dir, k) }, nil)
	switch {
	case err == nil && s.noFailed:
		s.logger.Info("the refusal is recorded now")
	case err != nil && !s.noFailed:
		s.logger.Error("the refusal is not recorded: a new supervisor would start the daemon; trying again", "error", err)
	}
	if s.noFailed = err != nil; !s.noFailed {
		s.no = nil
	}
}

// settled says whether the daemon that an operator started with SIGHUP is what they wanted, so
// that arm may follow: it serves the guest, or no stage is recorded and so there is no guest to
// serve. As long as a stage is recorded that it does not serve, or the records cannot be read, it is not,
// and the next answer is looked at again. A stage that is made after the look is served by a
// daemon that was healthy before, as after every start.
func (d *child) settled(ctx context.Context, a answer) bool {
	switch csihostapi.Answer(a.csi.Answer) {
	case csihostapi.AnswerServing:
		return true
	case csihostapi.AnswerRefusing, csihostapi.AnswerWaiting:
	default:
		return false
	}
	stages, err := d.s.stages(ctx)
	if err != nil && !d.unread {
		d.unread = true
		d.s.logger.Warn("the automatic restart stays spent until it is known whether a stage is recorded", "error", err)
	}
	return err == nil && len(stages) == 0
}

// arm allows one automatic restart again. The operator who sent SIGHUP has looked, and the
// daemon is settled.
func (s *supervisor) arm() {
	dir := s.rec.file.Dir
	removed, err := within(&s.records, "removing "+killedFile, func() (bool, error) {
		err := os.Remove(filepath.Join(dir, killedFile))
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return true, errors.Join(err, syncDir(dir))
	}, nil)
	if err != nil {
		s.logger.Error("the automatic restart stays spent; send SIGHUP again once this is repaired", "error", err)
		return
	}
	s.setUsed(false)
	if removed {
		s.logger.Info("one automatic restart after a kill is allowed again")
	}
}

// asStarted requires the configuration and the program that the killed daemon was started
// with. SIGHUP takes over what was changed since; a restart that nobody asked for must not. A
// key such as trim cannot be taken back once a daemon has run with it.
func (s *supervisor) asStarted(now checked) error {
	if !reflect.DeepEqual(now, s.begun) {
		return errors.New("the configuration, or a certificate or key file that it names, was changed since the daemon was started; only SIGHUP takes it over")
	}
	cmd, err := superviseChild(s.config)
	if err != nil {
		return err
	}
	return s.sameProgram(cmd.Path)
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
// claim. If it answers IO instead, or the deadline passes, it is ended. If the node has ended the
// stage meanwhile, no guest waits any more, and this is a healthy daemon without a stage.
func (d *child) prove(ctx context.Context, a answer) {
	if a.err != nil {
		return // the deadline decides
	}
	refusing := false
	switch csihostapi.Answer(a.csi.Answer) {
	case csihostapi.AnswerServing:
		d.proven(ctx)
		return
	case csihostapi.AnswerRefusing:
		refusing = true
	case csihostapi.AnswerWaiting:
	default:
		return
	}
	stages, err := d.s.stages(ctx)
	switch gone, ending := stageLeft(stages, d.s.spent.Stage); {
	case err == nil && gone:
		d.s.logger.Info("the stage that the daemon was restarted for has ended", "stage", d.s.spent.Stage)
		d.proven(ctx)
	case err == nil && ending:
		// Its end is under way, and the daemon is needed for it.
	case refusing:
		d.why = "the restarted daemon answers NFS3ERR_IO itself"
		d.end(d.why, syscall.SIGTERM, syscall.SIGQUIT, syscall.SIGKILL)
	}
}

func (d *child) proven(ctx context.Context) {
	d.deadline = time.Time{}
	d.timer.Stop()
	d.watch.stop()
	d.serving(ctx)
}

// stageLeft says whether the stage that the restart was made for has ended, or is ending. A
// refused one is neither: its guest may still have the mount.
func stageLeft(stages []csirecord.Stage, stage uint64) (gone, ending bool) {
	for _, x := range stages {
		if x.Generation == stage {
			return false, x.State != csirecord.Staged && !x.Refused
		}
	}
	return true, false
}
