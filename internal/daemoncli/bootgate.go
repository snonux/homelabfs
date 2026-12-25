package daemoncli

// The emergency boot gate on the replication-serve path (EW1b step C3,
// task e65; docs/spec/Administration.md, "EW1 daemon dispatch";
// docs/design/Emergency-EW1b-plan.md, C3). all_origin_emergency_boot_gate,
// off by default and allowed only with all_origin_emergency_control,
// makes normalnode.Start call the gate once the incarnation is fixed and
// before any replication state or listener exists.
//
// Defaults recorded under Paul's standing rule (fail closed):
//
//   - The launch ID comes only from all_origin_emergency_launch_id (owner
//     decision 2026-12-18). Absent or not a nonzero lowercase UUID, the
//     gate refuses the start with "no launch id configured". It is never
//     derived from the hostname, the machine ID, a PID or another file.
//   - The daemon has no launch-guard source until the broker store exists
//     (C4), and the guard is checked before the phase. So outside tests
//     every start with this key refuses, a normal one included.
//   - A registry without a boot witness refuses (plan Q7): the enrollment
//     step writes the first witness, the daemon never creates one.

import (
	"context"
	"os"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/transport"
)

// emergencyGate is the normalnode hook of this start, or nil without the
// key. The decision is kept in s.boot for emergency-status.
func (s *replicationServe) emergencyGate(c Config) normalnode.EmergencyGate {
	if !c.AllOriginEmergencyBootGate {
		return nil
	}
	return func(ctx context.Context, self cluster.Identity) (*normalnode.EmergencyBoot, error) {
		boot, err := s.emergency.Boot(ctx, self, c.AllOriginEmergencyLaunchID, s.opts.guard, uint32(os.Geteuid()))
		if err != nil {
			return nil, err
		}
		s.boot = boot
		return &normalnode.EmergencyBoot{Active: boot.Active(), Barred: boot.Barred,
			Authorizer: func(normal transport.Authorizer) (transport.Authorizer, error) { return boot.Authorizer(normal) },
			Install:    func(sessions normalnode.EmergencySessions) error { return boot.Install(sessions) }}, nil
	}
}
