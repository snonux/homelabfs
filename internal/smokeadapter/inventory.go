package smokeadapter

import (
	"context"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// inventory is L01: it compares the guest's mount and the owner's daemon with the plan.
// The guest probe, which opens the mount, needs the inode number of the export's root
// from the daemon. No operation reports it, so the probe is not run and L01 fails.
func (a adapter) inventory(ctx context.Context, req labrunner.SmokeRequest, f findings, r *labrunner.SmokeReceipt) error {
	f.lacks("live-mount-chain", noRootInode)
	f.lacks("numeric-identities", noRootInode)
	f.lacks("replicas-ready", noReplicas)
	f.lacks("versions", noRunningBuild)
	var v labrunner.SmokeVolume
	var target labrunner.Target
	for i := range req.Plan.Live.Volumes {
		if req.Plan.Live.Volumes[i].ID == req.Volume {
			v, target = req.Plan.Live.Volumes[i], req.Plan.Targets[i]
		}
	}
	f.needs("live-mount-chain", v.Guest, v.Owner)
	f.needs("versions", v.Guest, v.Owner)
	f.needs("owner-ready", v.Owner)
	f.needs("nfs-mount-options", v.Guest)
	t, err := a.connect(ctx, req, v, "live-mount-chain", f)
	if t == nil {
		return err
	}
	defer func() { _ = t.Close() }()
	r.Guest, r.Owner, r.Mount, r.HostDir, r.Export = v.Guest, v.Owner, v.GuestMount, v.HostDir, v.Export
	guest, err := t.guestVersions(ctx, target)
	if err := f.note("versions", v.Guest, guest, err); err != nil {
		return err
	}
	host, err := t.hostVersions(ctx, candidate(req.Plan))
	if err := f.note("versions", v.Owner, host, err); err != nil || host.BinarySHA256 != candidate(req.Plan).SHA256 {
		return err // the next commands are this binary's
	}
	daemon, err := t.daemon(ctx, v)
	if err == nil {
		r.Epoch, r.HostFilesystem = daemon.NFS.Epoch, labrunner.SmokeHostFilesystem
		err = daemon.ready(v)
	}
	if err := f.note("owner-ready", v.Owner, daemon, err); err != nil {
		return err
	}
	return a.inventoryMount(ctx, t, v, daemon.NFS.Listen, f, r)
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
