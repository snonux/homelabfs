package daemoncli

// Client I/O through the distributed core (task 9d5; key all_origin_client_io,
// off by default; docs/design/Core-client-io.md). The key gives the node
// normalnode's client path (serveReplication) and, here, the role state it
// needs. Nothing in the daemon calls the client path yet: no mount, no NFS
// front end and no admin operation.

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// clientRoles changes the serve path's role state for the client path. The
// root directory's ID comes from the authority and the permission view's from
// the cluster, so that every node with the key names the same ones; a node
// without it names others, and A refuses its requests.
func clientRoles(r *normalnode.RoleConfig, cluster fsapi.UUID) {
	r.Committed = normalnode.EmptyBaseline{Limits: serveStoreLimits, MaxBytes: 1 << 20, Shared: true}
	r.Trust = clientTrust{}
	h := sha256.Sum256(append([]byte("HOMELABFS-CLIENT-VIEW\x00"), cluster[:]...))
	copy(r.PermissionView[:], h[:])
}

// ledgerLimit is how many operation IDs, and how many objects, A's permanent ledger takes
// before it ends all writing on the volume. A constant and no key: a volume whose ledger
// is full cannot be opened by a larger number on one node.
const ledgerLimit = 32768

// retirementRoles gives A's view the permanent ledger of all_origin_retirement, and the
// budget its room to be recovered: about 21 MB beside the 52 MB of the view.
func retirementRoles(r *normalnode.RoleConfig) (err error) {
	r.Limits.Ledger = ledgerLimit
	r.Budget, err = serveBudget(96 << 20)
	return err
}

// clientCheckpoints gives the checkpoint producer (key all_origin_checkpoints) its
// disk and its log. The disk is the journal root through a handle of its own:
// vfs.OS holds one lock over each rename and directory sync, so on the journals'
// handle a slow one of the producer would stop A's next append. nil, without the
// key, stays nil.
func (s *replicationServe) clientCheckpoints(o *normalnode.ClientCheckpoints) {
	if o == nil {
		return
	}
	o.Backend, o.Space = s.store, s.store.Space
	o.Report = s.checkpointReport()
	if s.opts.checkpoints != nil {
		s.opts.checkpoints(o)
	}
}

// checkpointReport logs what the producer tells. A pass that hangs has a line of its
// own, past faultLog's limit: each new hang must be in the log, whatever filled it
// before, since a full view and a stop that does not end follow from it. The bound is
// the time a hang takes: a pass is told after 30 s, and then once an hour, so there
// are at most 120 such lines an hour, on a disk that hangs in every pass, and as many
// ends. The producer calls it from one goroutine at a time.
//
// A damaged file that is written again has an operation of its own too: the line names the
// file and what was kept of it, and other damage must not use up its lines.
func (s *replicationServe) checkpointReport() func(error) {
	const hang = "checkpoint pass"
	hung := false
	return func(err error) {
		if errors.Is(err, normalnode.ErrCheckpointLate) {
			hung = true
			s.logFault(hang, fsapi.UUID{}, err, 0)
			return
		}
		if errors.Is(err, normalnode.ErrCheckpointHealing) {
			s.report("checkpoint healing", fsapi.UUID{}, err)
			return
		}
		if hung && err == nil {
			hung = false
			s.logFault(hang, fsapi.UUID{}, nil, 0)
		}
		s.report(checkpointProducer, fsapi.UUID{}, err)
	}
}

// clientTrust is the trust delegate of the client path. Beside the baseline it
// accepts the read of A's own committed view and the handles that A opens and
// releases inside one read or one plan. They are A's process memory, under the
// authority that the view was built for, and nobody outside holds them.
//
// It accepts them only without mounted domains: a mount that caches needs a
// positive view barrier (G-08), which does not exist. Backing, retirement,
// recovery and transactions stay refused: with all_origin_retirement A's checkpoint
// producer answers for its own backing and retirement before this is asked (normalnode,
// client_retire.go), and whatever else asks is refused here. Candidate, selection and publication
// never come here; the evidence verifier checks them (replication/verify).
type clientTrust struct{}

func (clientTrust) Check(ctx context.Context, c logicalview.Check) error {
	switch c.Phase {
	case logicalview.Baseline, logicalview.ReadObservation, logicalview.HandleAdmission, logicalview.HandleRetirement:
		if len(c.Domains) == 0 {
			return ctx.Err()
		}
		return fmt.Errorf("replication-serve: the client path serves no mounted domain (G-08)")
	}
	return fmt.Errorf("replication-serve: no trust delegate for phase %d (fail closed)", c.Phase)
}
