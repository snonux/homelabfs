package daemoncli

// The warning before SIGHUP starts a daemon for a stage that got IO because of its claim
// (task 7c5, docs/spec/CSI-supervisor.md). With the mark in its record (task fc5) the next
// daemon refuses that stage too. Without it, because it could not be written, the next one
// serves the stage if the claim names it by then, also while another worker has a stage of
// its own: then both write. This only warns, and it knows only the record and what it saw.

import (
	"context"
	"errors"
	"slices"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/csirecord"
)

const (
	gotIO        = "the export answers IO because of its claim: another worker may have had the volume. The stage is not served again; unmount it in the guest and end it with homelabfs nfs-csi-end-refused. If the log says that the refusal cannot be recorded, a new daemon forgets it: then before SIGHUP make sure at every other host that none has or had a stage since"
	sighupIO     = "SIGHUP ALTHOUGH THE STAGE GOT IO because of its claim, and its record does not say so: the new daemon serves it again if the claim names it by now, or frees the claim if the stage was ending. If another host has or had a stage since, both write: then send SIGUSR1 to this supervisor at once, which makes the export answer IO again"
	sighupMarked = "SIGHUP ALTHOUGH THE STAGE GOT IO because of its claim: the new daemon does not serve it either, because its record says so. Unmount it in the guest and end it with homelabfs nfs-csi-end-refused"
	sighupUnsure = "SIGHUP: it is not known whether the stage got IO because of its claim. If it did and that could not be recorded, the new daemon may serve it again although another host has or had a stage since: look at every other host"
)

// marked says whether the records have the mark for the stage that got IO, and takes a
// mark over that no daemon told this supervisor of. Records that cannot be read say nothing.
func (s *supervisor) marked(stages []csirecord.Stage) bool {
	for _, x := range stages {
		if x.Refused {
			s.seeClaim(x.Generation)
			return true
		}
	}
	return false
}

// seeClaim notes what the daemon that lives now, or the refusing host API, says.
func (s *supervisor) seeClaim(stage uint64) {
	if stage != s.claimIO && stage != 0 {
		s.logger.Error(gotIO, "stage", stage)
	}
	s.claimIO = stage
}

// warnClaim is the warning itself. unknown says why the last answer may be out of date.
func (s *supervisor) warnClaim(stages []csirecord.Stage, unknown error) {
	switch {
	case s.marked(stages):
		s.logger.Error(sighupMarked, "stage", s.claimIO)
	case s.claimIO != 0:
		s.logger.Error(sighupIO, "stage", s.claimIO)
	case unknown != nil:
		s.logger.Warn(sighupUnsure, "error", unknown)
	}
}

// warnRestart asks the daemon once more before it is ended.
func (s *supervisor) warnRestart(ctx context.Context, pid int) {
	n, err := within(&s.volume, "the question about the claim", func() (*admin.NFS, error) { return s.observe(ctx, pid) }, nil)
	if err == nil {
		s.seeClaim(n.CSI.ClaimIOStage)
	}
	stages, _ := s.stages(ctx) // unread, the warning is the one for a missing mark
	s.warnClaim(stages, err)
}

// warnStart is for a daemon that is gone. What it said last counts as long as its stage is
// recorded, and the refusing host API has looked at the claim itself since. Without a stage
// there is nothing to warn of.
func (r *refusal) warnStart(ctx context.Context) {
	s := r.s
	stages, err := s.stages(ctx)
	if err == nil {
		if len(stages) == 0 {
			s.claimIO = 0
			return
		}
		if !slices.ContainsFunc(stages, func(x csirecord.Stage) bool { return x.Generation == s.claimIO }) {
			s.claimIO = 0
		}
		err = r.lookAtClaim(ctx)
	}
	s.warnClaim(stages, err)
}

// lookAtClaim takes the host API's knowledge over. An error means that it has none.
func (r *refusal) lookAtClaim(ctx context.Context) error {
	if r.api == nil {
		return errors.New("no host API runs, so nobody has looked at the claim since the daemon ended")
	}
	if stage, io := r.api.backend.ClaimIO(); io {
		r.s.seeClaim(stage)
		return nil
	}
	st, err := r.api.backend.Status(ctx, csirecord.ID{}, "")
	if err == nil && st.Authority.Check() != nil {
		err = errors.New("the claim could not be checked since the daemon ended")
	}
	return err
}
