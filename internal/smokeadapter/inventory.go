package smokeadapter

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/labrunner"
)

// inventory is L01: it compares the guest's mount and the owner's daemon with the plan.
// Then the guest probe opens the mount and compares its root with the inode number that
// the daemon gives. Of a volume on three nodes it asks every node last; for another one
// nothing proves replicas-ready, so there L01 fails.
func (a adapter) inventory(ctx context.Context, req labrunner.SmokeRequest, f findings, r *labrunner.SmokeReceipt) error {
	v, target := volumeOf(req)
	if v.Formation == nil {
		f.lacks("replicas-ready", noReplicas)
	} else {
		f.needs("replicas-ready", v.Replicas...)
	}
	f.needs("live-mount-chain", v.Guest, v.Owner, v.Guest+" mounted root")
	f.needs("versions", v.Guest, v.Owner, v.Owner+" running daemon")
	f.needs("owner-ready", v.Owner)
	f.needs("nfs-mount-options", v.Guest)
	t, err := a.connect(ctx, req, v, "live-mount-chain", f)
	if t == nil {
		return err
	}
	defer func() { _ = t.Close() }()
	identify(r, v)
	guest, err := t.guestVersions(ctx, target)
	if err := f.note("versions", v.Guest, guest, err); err != nil {
		return err
	}
	host, err := t.hostVersions(ctx, candidate(req.Plan))
	if err := f.note("versions", v.Owner, host, err); err != nil || host.BinarySHA256 != candidate(req.Plan).SHA256 {
		return err // the next commands are this binary's
	}
	daemon, err := a.inventoryDaemon(ctx, t, req, v, f, r)
	if err != nil {
		return err
	}
	if err := a.inventoryMount(ctx, t, v, daemon.NFS.Listen, f, r); err != nil {
		return err
	}
	if len(f.missing["owner-ready"])+len(f.missing["nfs-mount-options"]) != 0 {
		return nil // the probe opens the mount: not over a daemon or a mount in doubt
	}
	report, err := t.mountedProbe(ctx, v, daemon.NFS, r.NFS.Device, []string{"nfs-mount-options"})
	if err == nil {
		r.NFS = &report.NFS
	}
	if err := f.note("live-mount-chain", v.Guest+" mounted root", report.NFS, err); err != nil || v.Formation == nil {
		return err
	}
	return a.replicasReady(ctx, t, v, daemon, f)
}

// inventoryDaemon asks the running daemon what it serves and which program it runs.
func (a adapter) inventoryDaemon(ctx context.Context, t *Transport, req labrunner.SmokeRequest, v labrunner.SmokeVolume, f findings, r *labrunner.SmokeReceipt) (daemonFacts, error) {
	daemon, err := a.askDaemon(ctx, t, v, func(err error) bool { return err != nil })
	if err == nil {
		r.Epoch, r.HostFilesystem = daemon.NFS.Epoch, labrunner.SmokeHostFilesystem
		if err := f.note("versions", v.Owner+" running daemon", daemon.NFS.BinarySHA256, daemon.build(candidate(req.Plan))); err != nil {
			return daemon, err
		}
		err = daemon.ready(v)
	}
	return daemon, f.note("owner-ready", v.Owner, daemon, err)
}

// askDaemon asks again while the daemon answers but does not know its program or, if that is asked, its
// file system yet, and
// after an error that enough does not take. All answers are taken again, so that they are
// of one daemon.
func (a adapter) askDaemon(ctx context.Context, t *Transport, v labrunner.SmokeVolume, enough func(error) bool) (daemonFacts, error) {
	daemon, err := t.daemon(ctx, v)
	for range maxAsks {
		if isUncertain(err) || err != nil && enough(err) || err == nil && daemon.NFS.BinarySHA256 != "" && (!t.req.Plan.Live.DaemonFacts || hostKnown(daemon.NFS.Host) == nil) || !pauseFor(ctx, a.pause) {
			break
		}
		daemon, err = t.daemon(ctx, v)
	}
	return daemon, err
}

// volumeOf is the volume of a request about one, and its guest.
func volumeOf(req labrunner.SmokeRequest) (labrunner.SmokeVolume, labrunner.Target) {
	i := slices.IndexFunc(req.Plan.Live.Volumes, func(v labrunner.SmokeVolume) bool { return v.ID == req.Volume })
	if i < 0 {
		return labrunner.SmokeVolume{}, labrunner.Target{} // openVolume refuses it
	}
	return req.Plan.Live.Volumes[i], req.Plan.Targets[i]
}

func identify(r *labrunner.SmokeReceipt, v labrunner.SmokeVolume) {
	r.Guest, r.Owner, r.Mount, r.HostDir, r.Export = v.Guest, v.Owner, v.GuestMount, v.HostDir, v.Export
}

// maxAsks is how often a daemon is asked again for what it does not know yet, and
// keepSeconds what stays for the rest of the step.
const (
	maxAsks     = 5
	keepSeconds = reserveSeconds + 15
)

// pauseFor waits, unless that would leave too little of the step.
func pauseFor(ctx context.Context, d time.Duration) bool { return pauseKeeping(ctx, d, keepSeconds) }

func pauseKeeping(ctx context.Context, d time.Duration, seconds int) bool {
	if end, ok := ctx.Deadline(); !ok || time.Until(end)-d < time.Duration(seconds)*time.Second {
		return false
	}
	select {
	case <-time.After(d):
		return true
	case <-ctx.Done():
		return false
	}
}

// probed is what the probe says at a certified end.
type probed struct {
	Error      string                  `json:"error,omitempty"`
	Checks     []string                `json:"checks"`
	NFS        labrunner.SmokeNFSMount `json:"nfs"`
	IOBytes    int64                   `json:"io_bytes"`
	Operations int                     `json:"operations"`
	History    []json.RawMessage       `json:"history"`
}

// mountedProbe runs the probe, which opens the mount, and judges what it saw against what
// the daemon says. device is the mount's in the table that was read before, and checks are
// all that it must prove.
func (t *Transport) mountedProbe(ctx context.Context, v labrunner.SmokeVolume, daemon admin.NFS, device string, checks []string) (probed, error) {
	var report probed
	result, err := t.RunProbe(ctx, daemon.RootFileID)
	if err != nil {
		return report, err
	}
	if err := json.Unmarshal(result.Stdout, &report); err != nil {
		return report, refused("the probe's report: %w", err)
	}
	// These two are the daemon's to say, not the guest's.
	compared := report.NFS.RootFileID
	report.NFS.DaemonListen, report.NFS.RootFileID = daemon.Listen, daemon.RootFileID
	if result.Exit != 0 || report.Error != "" {
		return report, refused("the probe failed with status %d: %s", result.Exit, report.Error)
	}
	if report.NFS.Device != device {
		return report, refused("the mount was on device %q and is now on %q", device, report.NFS.Device)
	}
	if err := labrunner.CheckSmokeMount(v, &report.NFS); err != nil {
		return report, refused("%w", err)
	}
	// What it says of itself: the number that it was given, and its checks.
	if compared != daemon.RootFileID || !slices.Equal(report.Checks, checks) {
		return report, refused("the probe compared with inode %d and proved %q", compared, report.Checks)
	}
	return report, nil
}

// inventoryMount judges the one mount at the guest mount point by the guest's table.
func (a adapter) inventoryMount(ctx context.Context, t *Transport, v labrunner.SmokeVolume, listen string, f findings, r *labrunner.SmokeReceipt) error {
	mounts, err := t.guestMounts(ctx, v)
	if err == nil && len(mounts) != 1 {
		err = refused("%d mounts at %s, want exactly one", len(mounts), v.GuestMount)
	} else if err == nil && mounts[0].Hidden {
		err = refused("another mount hides the one at %s", v.GuestMount)
	}
	if err != nil {
		return f.note("nfs-mount-options", v.Guest, mounts, err)
	}
	m := mounts[0]
	seen := labrunner.SmokeNFSMount{Type: m.Type, Source: m.Source, Root: m.Root, Device: m.Device, Options: m.Options, SuperOptions: m.SuperOptions, DaemonListen: listen}
	r.Filesystem, r.NFS = m.Type, &seen
	return f.note("nfs-mount-options", v.Guest, seen, labrunner.CheckSmokeMountTable(v, seen))
}
