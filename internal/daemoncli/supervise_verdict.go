package daemoncli

// Whether the supervisor starts a daemon again that was killed from outside (task mc5,
// docs/design/Restart-after-kill.md), only with nfs_restart_after_kill. The log has one line for
// each daemon that ended unasked. What follows from it is in supervise_restart.go.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"syscall"
	"time"

	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/vfs"
)

const (
	restartNow   = "restarting the daemon by itself, once: it was killed from outside, and nothing speaks against it. Find out who killed it (out of memory: dmesg or journalctl -k on Linux, /var/log/messages on FreeBSD), then send SIGHUP: until then no other kill is followed by a restart"
	noRestartNow = "not restarting the daemon by itself"
	restartReady = "the restarted daemon says that it is ready: it still has to serve the export"
)

// superviseRestart is the time from the end of a killed daemon until the new one has to
// serve. Tests replace it.
var superviseRestart = 2 * time.Minute

// supervisePipe bounds the reading of what the daemon wrote. It has ended, so only another
// process that has its standard output can keep the pipe open.
const supervisePipe = time.Second

// supervisePool gives the ZFS pool that a directory is on, and its failmode. Tests replace it.
var supervisePool = poolFailmode

// ended is what the supervisor knows by itself of a daemon that was reaped.
type ended struct {
	status        syscall.WaitStatus
	ready, ending bool   // it was ready; this supervisor was ending it
	fence         string // what SIGUSR1 did to it, if anything
	tooLate       bool   // SIGUSR1 came while it was starting or ending
	hung          string
	tells         bool // it says what speaks against a restart
	output        *firstLine
	pid           int       // for people only
	at            time.Time // when it was reaped
}

// conclude logs the verdict on the daemon that ended last, unless that was done. against is
// what speaks against a restart, or nothing. A no gets into the reason of the refusal, and
// keepNo records it for the next supervisor.
func (s *supervisor) conclude(against string) {
	if s.last == nil {
		return
	}
	e := s.last
	s.last = nil
	if against == "" {
		s.logger.Warn(restartNow, "pid", e.pid)
		return
	}
	s.logger.Warn(noRestartNow, "because", against)
	s.reason += "; " + noRestartNow + ": " + against
	k := s.record(verdictRefused, against, 0, e)
	s.no, s.noFailed = &k, false
}

// against is what the end itself and the daemon's own words say. An operator's SIGUSR1 comes
// first: whoever reads killed.json must find out that a person wanted the IO.
func (e *ended) against() string {
	late := ""
	if e.tooLate {
		late = "; SIGUSR1 came meanwhile"
	}
	switch {
	case e.fence != "":
		return e.fence
	case !e.ready:
		return "it was never ready" + late
	case e.ending:
		return "this supervisor was ending it" + late
	case !e.status.Signaled() || e.status.Signal() != syscall.SIGKILL:
		return "it was not killed from outside: " + statusText(e.status)
	case e.hung != "":
		return "it may have hung before: " + e.hung
	case !e.tells:
		return "it runs without nfs_restart_after_kill or is of an older version, so it could not say what speaks against it"
	}
	return e.said()
}

func statusText(w syscall.WaitStatus) string {
	if w.Signaled() {
		return "signal " + w.Signal().String()
	}
	return fmt.Sprintf("exit status %d", w.ExitStatus())
}

// said is the reason in the pipe. Anything there that is not understood is one too.
func (e *ended) said() string {
	timer := time.NewTimer(supervisePipe)
	defer timer.Stop()
	select {
	case <-e.output.ended:
	case <-timer.C:
		return "its output stays open, so it is not known what it said last"
	}
	if len(e.output.after) == 0 {
		return ""
	}
	line, _, _ := bytes.Cut(e.output.after, []byte("\n"))
	var said noRestart
	if err := json.Unmarshal(line, &said); err != nil || said.Reason == "" {
		return "its last output is not understood"
	}
	return "it said: " + said.Reason
}

// restartable looks at everything else that has to hold for a restart, and gives the stage
// that it is for. It changes nothing. No stage can begin meanwhile: the caller has the
// records' lock.
func (s *supervisor) restartable(ctx context.Context) (stage uint64, err error) {
	stages, err := s.stages(ctx)
	if err != nil {
		return 0, fmt.Errorf("the CSI records: %w", err)
	}
	if err := oneStage(stages); err != nil {
		return 0, err
	}
	if s.claimIO != 0 {
		return 0, fmt.Errorf("stage %d got IO because of its claim", s.claimIO)
	}
	if err := s.unspent(); err != nil {
		return 0, err
	}
	c, err := within(&s.volume, "the check of the configuration and the volume", func() (checked, error) {
		c, err := s.check(ctx)
		if err == nil && volumeHeld(c.Config) {
			err = errVolumeHeld
		}
		if err == nil {
			err = s.asStarted(c)
		}
		return c, err
	}, nil)
	if err != nil {
		return 0, err
	}
	if limit := time.Duration(c.NFSReadyTimeoutMS) * time.Millisecond; limit > superviseRestart {
		return 0, fmt.Errorf("nfs_ready_timeout_ms allows a start %s, but the guest is to wait at most %s", limit, superviseRestart)
	}
	// A slot of its own: the end of a claim store can hang, and must not keep SIGHUP from its
	// look at the volume.
	_, err = within(&s.verdict, "the look at the claim and the ZFS pool", func() (struct{}, error) {
		ctx, cancel := context.WithTimeout(ctx, superviseCheck)
		defer cancel()
		if err := poolWaits(ctx, c.Config); err != nil {
			return struct{}{}, err
		}
		if err := claimNames(ctx, c.Config, stages[0].Volume); err != nil {
			return struct{}{}, fmt.Errorf("the claim: %w", err)
		}
		return struct{}{}, nil
	}, nil)
	return stages[0].Generation, err
}

// oneStage requires exactly one stage that a guest can have mounted and that was not refused.
func oneStage(stages []csirecord.Stage) error {
	switch {
	case len(stages) == 0:
		return errors.New("no stage is recorded, so no guest waits")
	case len(stages) > 1:
		return fmt.Errorf("%d stages are recorded", len(stages))
	case stages[0].Refused:
		return fmt.Errorf("stage %d is marked as refused", stages[0].Generation)
	case stages[0].State != csirecord.Staged:
		return fmt.Errorf("stage %d is %s, not %s", stages[0].Generation, stages[0].State, csirecord.Staged)
	}
	return nil
}

// claimNames asks the claim store whether the claim still names the recorded stage. The daemon
// asks again before it serves; this look saves the guest a wait that cannot end well.
func claimNames(ctx context.Context, c Config, volume csirecord.ID) (err error) {
	f, cluster, err := loadCSI(c)
	if err != nil {
		return err
	}
	fs, err := vfs.NewOS(ctx, filepath.Join(f.Dir, "records"))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, fs.Close()) }()
	claims, end, err := openCSIClaims(ctx, f, cluster)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, end()) }()
	if f.SharedReaders {
		claims = csirecord.SharedReaders(claims)
	}
	return csirecord.CheckClaim(ctx, fs, claims, volume)
}

// poolWaits requires failmode=wait under every part of the volume (docs/spec/Local-io.md,
// "Assumed storage contract"). A sync that fails while the kill lands tells nobody, and a file
// system that then takes the lost pages for clean lets the next daemon confirm data that is
// not on the disk. A pool with failmode=wait does not return from such a sync, so the
// daemon does not end either.
func poolWaits(ctx context.Context, c Config) error {
	for _, dir := range append([]string{c.VolumeDir}, volumePaths(c)...) {
		pool, mode, err := supervisePool(ctx, dir)
		if err != nil {
			return fmt.Errorf("a failed sync could go unseen: %w", err)
		}
		if mode != "wait" {
			return fmt.Errorf("a failed sync could go unseen: pool %s has failmode=%s, not wait", pool, mode)
		}
	}
	return nil
}
