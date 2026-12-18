package daemoncli

// The accept-loss command on the replication-serve admin socket (W2;
// Takeover.md, "Accept-loss command"; Replication-protocol-W1-config.md,
// "Accept-loss key (W2)"). all_origin_accept_loss, off by default and
// allowed only with all_origin_admin, sets admin.Config.Loss to a
// loss.Command. Defaults recorded under Paul's standing rule (fail closed,
// smallest scope, feature deferred):
//
//   - the daemon has no evidence source: no RC16 survey runs in it, so
//     recovery-evidence answers "no evidence report" and loss-approve is
//     rejected (the report must show what is lost);
//   - it has no durable step store and no side effects (registry
//     loss_hold, preservation, fences, materializer, recorder, installer),
//     so accept-loss and loss-resume are rejected and loss-status knows no
//     transition;
//   - loss-preview is not served (the plan is a pure function of the
//     report and the cut);
//   - without all_origin_admin_policy the command admits the Read level
//     only (review round 1): EM24 gives the recovery level no implicit
//     daemon UID (Administration.md, "Privilege levels and the recovery
//     administrator"). So loss-approve, accept-loss and loss-resume from
//     any peer, the daemon UID included, write one denied event each in
//     the lifetime's admin audit file. With the policy (EW1,
//     emergency.go) the policy's listed UIDs decide instead;
//   - behind that, the command still needs the volume ID and the plan's
//     evidence digest typed back, besides the RC17 confirm text.
//
// Nothing calls the command but a peer's request on the socket.

import (
	"crypto/rand"
	"os"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/recovery/loss"
)

// acceptLossCommand is the served command of a replication-serve lifetime.
func acceptLossCommand(c Config, audit *admin.AuditLog) *loss.Command {
	return &loss.Command{NodeID: c.NodeID, DaemonUID: uint32(os.Geteuid()), VolumeID: c.VolumeID, Audit: audit.RecordLine,
		Authorize: readOnly,
		Now:       time.Now, Nonce: func() [32]byte { var n [32]byte; _, _ = rand.Read(n[:]); return n }}
}

// readOnly admits the Read level only; an EM24 policy replaces it (EW1).
func readOnly(_ admin.Peer, l admin.Level) bool { return l == admin.Read }
