package metrics

import (
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/recovery"
)

// collectHealth emits up, build_info, the snapshot and operation ages and
// the front end's admission. up is 1 whenever
// an exposition is produced: liveness is a successful scrape.
func collectHealth(b *builder, in VolumeInput) {
	b.add(famUp, opMax, 1)
	b.add(famBuildInfo, opMax, 1,
		Label{"version", in.Build.Version}, Label{"goversion", in.Build.GoVersion},
		Label{"normal_publication", normalPublication(in)})
	if in.SnapshotAge != nil {
		b.add(famSnapshotAge, opMax, in.SnapshotAge.Seconds())
	}
	if in.OperationAge != nil {
		b.add(famOperationAge, opMax, in.OperationAge.Seconds())
	}
	if in.FrontendServing != nil {
		b.add(famFrontendServing, opMax, boolValue(*in.FrontendServing))
	}
	if in.GuestRefused != nil {
		b.add(famGuestRefused, opMax, boolValue(*in.GuestRefused))
	}
}

// normalPublication reads the volume's admin status row; a volume without a
// row has not opened the normal gate.
func normalPublication(in VolumeInput) string {
	if in.Admin != nil {
		for _, v := range in.Admin.Volumes {
			if v.VolumeID == in.Volume.String() && v.NormalPublication {
				return "true"
			}
		}
	}
	return "false"
}

var (
	adminStates = []string{"RECOVERING", "SERVING", "BLOCKED"}
	holdNames   = map[recovery.Hold]string{recovery.Running: "running", recovery.Waiting: "waiting",
		recovery.NeedsOperator: "needs_operator", recovery.Quarantined: "quarantined"}
)

// collectReadiness projects one recovery.Status through Readiness(); it
// never re-derives the R17 table. serving_admitted is the node's own fact.
func collectReadiness(b *builder, st *recovery.Status, admitted bool, phaseAge *time.Duration) {
	if st == nil {
		return
	}
	r := st.Readiness()
	for _, c := range []struct {
		name string
		v    bool
	}{{"alive", r.Alive}, {"recovery_ready", r.RecoveryReady}, {"serving_ready", r.ServingReady}, {"serving_admitted", admitted}} {
		b.add(famReadiness, opMax, boolValue(c.v), Label{"condition", c.name})
	}
	for _, a := range adminStates {
		b.add(famAdminState, opMax, boolValue(r.Admin == a), Label{"admin_state", a})
	}
	if !st.Valid() { // an unknown status claims no phase, hold or operator state
		return
	}
	for p := recovery.Starting; p <= recovery.Serving; p++ {
		b.add(famRestartPhase, opMax, boolValue(st.Phase == p), Label{"phase", p.String()})
	}
	for h := recovery.Running; h <= recovery.Quarantined; h++ {
		b.add(famRestartHold, opMax, boolValue(st.Hold == h), Label{"hold", holdNames[h]})
	}
	if phaseAge != nil {
		b.add(famPhaseSeconds, opMax, phaseAge.Seconds())
	}
	b.add(famOperatorNeeded, opMax, boolValue(st.Hold == recovery.NeedsOperator || st.Hold == recovery.Quarantined))
}

// collectAdminState reports the volume's own admin state when the daemon has
// no closure status (the single-node service, whose states are the same
// vocabulary). It claims no readiness condition, phase or hold.
func collectAdminState(b *builder, in VolumeInput) {
	if in.Recovery != nil || in.Admin == nil {
		return
	}
	for _, v := range in.Admin.Volumes {
		if v.VolumeID != in.Volume.String() || !slices.Contains(adminStates, v.State) {
			continue
		}
		for _, a := range adminStates {
			b.add(famAdminState, opMax, boolValue(v.State == a), Label{"admin_state", a})
		}
	}
}
