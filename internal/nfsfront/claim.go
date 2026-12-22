package nfsfront

import (
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Claim-gated admission (task pa5, docs/spec/CSI.md "ServingReady and what
// the export answers"). A volume call reaches the service only if the view's
// Authority serves and its ClaimSource says ClaimCurrent. Otherwise it
// answers, before the duplicate request cache and the read-only check:
//
//   - NFS3ERR_IO if the view is refused (ClaimRefused) or the volume is
//     blocked for good (Config.FinalRefusal), whatever else holds;
//   - NFS3ERR_JUKEBOX in every other case.
//
// The first is per view: each Server has its own source, so refusing one
// view leaves the volume's other views serving.

// ClaimState is what the host knows about a view's right to be served.
type ClaimState int

const (
	// ClaimUnknown: the stage record or the claim is not verified yet, for
	// example after a restart. It is the zero value, and any value not listed
	// here means the same.
	ClaimUnknown ClaimState = iota
	// ClaimCurrent: the stage record is current and, for a read-write view,
	// this host holds the volume's claim for it.
	ClaimCurrent
	// ClaimRefused: the stage record is retired, another worker holds the
	// claim, or there is no stage record.
	ClaimRefused
)

// ClaimSource reports the claim state of one view. It is asked for every
// volume call, from several goroutines, so it must answer from local memory
// and not block: a claim store is read when the state changes, not here.
//
// To take the right to serve away, the host first makes the source answer
// something else and then calls the view's Authority.Revoke. Once Revoke has
// returned nil, no call admitted under the old state runs or can still be
// answered, and the claim may be given up. The source alone does not stop a
// call that is already admitted. The other way round, the host calls Grant
// only once the source answers ClaimCurrent: the server's own housekeeping
// (expireIdle, Close) follows the authority alone and sends Forget and
// Release to the service whenever that serves.
type ClaimSource interface {
	ClaimState() ClaimState
}

// checkClaim refuses a claim source on a server that nobody could revoke.
func (c *Config) checkClaim() error {
	if c.Claim != nil && c.Authority == nil {
		return fmt.Errorf("nfsfront: %w: a claim source needs an authority", fsapi.Invalid)
	}
	return nil
}

func (s *Server) claimState() ClaimState {
	if s.c.Claim == nil {
		return ClaimCurrent
	}
	return s.c.Claim.ClaimState()
}

// admitCall admits one gated call under the current epoch, or returns the
// status it is refused with. The claim is read only after the authority
// counted the call, so Revoke waits for a call that saw the old state.
func (s *Server) admitCall(conn *served) (epoch uint64, refusal uint32) {
	epoch, held := s.auth.admit(conn)
	claim := s.claimState()
	if held && claim == ClaimCurrent {
		return epoch, nfs3OK
	}
	if held {
		s.auth.done()
	}
	if claim == ClaimRefused || s.failedForGood() {
		return 0, nfs3ErrIO
	}
	s.counters.jukebox.Add(1)
	return 0, nfs3ErrJukebox
}
