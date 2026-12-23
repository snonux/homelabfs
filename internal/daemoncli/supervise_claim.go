package daemoncli

// The warning before SIGHUP starts a daemon that has forgotten why the last one answered
// IO (task 7c5, docs/spec/CSI-supervisor.md). A stage that got IO because of its claim is
// refused only as long as that daemon lives. The next one serves it again if the claim names
// it by then, also while another worker has a stage of its own: then both write. This only
// warns, and it knows only what it saw itself. The durable mark is task fc5.

import (
	"context"
	"errors"
	"slices"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/csirecord"
)

const (
	gotIO        = "the export answers IO because of its claim: another worker may have had the volume. A new daemon forgets this, so before SIGHUP make sure at every other host that none has or had a stage since"
	sighupIO     = "SIGHUP ALTHOUGH THE STAGE GOT IO because of its claim: the new daemon serves it again if the claim names it by now. If another host has or had a stage since, both write: then send SIGUSR1 to this supervisor at once, which makes the export answer IO again"
	sighupUnsure = "SIGHUP: it is not known whether the stage got IO because of its claim. If it did, the new daemon may serve it again although another host has or had a stage since: look at every other host"
)

// seeClaim notes what the daemon that lives now, or the refusing host API, says.
func (s *supervisor) seeClaim(stage uint64) {
	if stage != s.claimIO && stage != 0 {
		s.logger.Error(gotIO, "stage", stage)
	}
	s.claimIO = stage
}

// warnClaim is the warning itself. unknown says why the last answer may be out of date.
func (s *supervisor) warnClaim(unknown error) {
	switch {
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
	s.warnClaim(err)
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
	s.warnClaim(err)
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
