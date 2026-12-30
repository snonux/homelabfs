package daemoncli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync/atomic"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
)

// testFaults intentionally implements one bounded failure, never process/host
// lifecycle, forced ownership, history loss, restoration, or fencing authority.
type testFaults struct{ journalBeforeSync atomic.Bool }

type adminService struct {
	server  *admin.Server
	audit   *admin.AuditLog
	metrics *metricsSampler // the metrics key, or nil
	self    *selfReport     // nil without nfs-status and metrics
}

func (f *testFaults) toggle(ctx context.Context, fault string, enabled bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if fault != "journal-before-sync" {
		return fmt.Errorf("unknown test fault")
	}
	f.journalBeforeSync.Store(enabled)
	return nil
}
func (f *testFaults) journal(point string) error {
	if point == "before-sync" && f.journalBeforeSync.Load() {
		return fmt.Errorf("explicit test fault: journal-before-sync")
	}
	return nil
}
func (f *testFaults) enabled() []string {
	if f.journalBeforeSync.Load() {
		return []string{"journal-before-sync"}
	}
	return []string{}
}
func socketPath(c Config) string { return filepath.Join(c.ControlDir, "admin-"+c.VolumeID+".sock") }

// startAdmin opens the per-volume admin socket. nfs, nil except under
// nfs-serve (task 855), admits the read-only "nfs" observation; with nil it
// stays an unknown operation, denied and audited, as on main. So do the
// operations of further hooks, which only nfs_csi adds.
func startAdmin(ctx context.Context, c Config, l *localService, nfs func(context.Context) (admin.NFS, error), hooks ...func(*admin.Config)) (_ *adminService, retErr error) {
	a, err := admin.OpenAudit(ctx, filepath.Join(c.ControlDir, "admin-"+c.VolumeID+".audit.jsonl"))
	if err != nil {
		return nil, err
	}
	defer func() {
		if retErr != nil {
			retErr = errors.Join(retErr, a.Close())
		}
	}()
	if err := clearAdminSocket(c, l, a); err != nil {
		return nil, err
	}
	generation := l.service.FrontendInfo().Generation.String()
	config := admin.Config{SocketPath: socketPath(c), NodeID: c.NodeID, VolumeID: c.VolumeID, Generation: generation, EnableTestHooks: c.EnableTestHooks, ToggleFault: l.faults.toggle, Audit: a.Record, Status: func(ctx context.Context) (admin.Status, error) {
		if err := ctx.Err(); err != nil {
			return admin.Status{}, err
		}
		volume := volumeStatus(c.VolumeID, generation, l.service.Status())
		return admin.Status{NodeID: c.NodeID, TestHooksEnabled: c.EnableTestHooks, EnabledFaults: l.faults.enabled(), Volumes: []admin.VolumeStatus{volume}}, nil
	}, NFS: nfs}
	for _, hook := range hooks {
		hook(&config)
	}
	if nfs != nil || c.Metrics {
		l.self = startSelfReport(c, l)
	}
	m := serveMetrics(c, &config, nil, l)
	s, err := admin.Listen(ctx, config)
	if err != nil {
		m.close()
		l.self.close()
		return nil, err
	}
	return &adminService{server: s, audit: a, metrics: m, self: l.self}, nil
}

// clearAdminSocket removes the socket that a killed daemon left. Every process that makes it holds the lifecycle lock of the volume until it
// has closed it, and the lock of the audit beside the socket, which a copy of the volume with the same control_dir has in common with it.
func clearAdminSocket(c Config, l *localService, a *admin.AuditLog) error {
	if err := a.Alone(); err != nil {
		return err
	}
	if l.lock == nil {
		return nil // whoever has no lock removes nothing, and admin.Listen refuses
	}
	return admin.RemoveStaleSocket(socketPath(c))
}

func (a *adminService) close() error {
	err := a.server.Close()
	a.metrics.close()
	a.self.close()
	return errors.Join(err, a.audit.Close())
}
func adminPosition(p fsapi.Position) *admin.Position {
	if !p.Valid() {
		return nil
	}
	return &admin.Position{Volume: p.Volume.String(), Generation: p.Generation.String(), Configuration: p.Configuration.String(), Epoch: p.Epoch, Sequence: p.Sequence}
}

// volumeStatus is the admin view of one service observation.
func volumeStatus(volumeID, generation string, o fsservice.Status) admin.VolumeStatus {
	states := map[fsservice.State]string{fsservice.Recovering: "RECOVERING", fsservice.Serving: "SERVING", fsservice.Blocked: "BLOCKED"}
	return admin.VolumeStatus{VolumeID: volumeID, Generation: generation, State: states[o.State], WaitReason: o.WaitReason,
		Profile: validationName, NormalPublication: false, SourcePosition: adminPosition(o.SourcePosition),
		AppliedPosition: adminPosition(o.AppliedPosition), BackingSlots: o.BackingSlots,
		PassOverdue: o.Pass.Last.Overdue, CatalogChecksSkipped: o.Pass.CatalogSkips,
		KeptReservations: o.KeptReservations, WritesRefused: o.WritesRefused, History: historyStatus(o.History)}
}

// historyStatus is the admin view of the history use, nil without one.
func historyStatus(u *fsservice.HistoryUse) *admin.HistoryUse {
	if u == nil {
		return nil
	}
	out := &admin.HistoryUse{FirstLimit: u.First, UnreclaimableOrphans: u.UnreclaimableOrphans, UnreclaimableOrphanBytes: u.UnreclaimableBytes}
	for _, l := range u.Limits {
		out.Limits = append(out.Limits, admin.HistoryLimit(l))
	}
	return out
}
