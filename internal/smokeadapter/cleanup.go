package smokeadapter

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// The scripts of L10 after a clean run. Each looks once more, on its machine, at what it is
// about to take away.
const (
	// $1 guest mount, $2 mount ID, $3 device, $4 source. The rule is docs/spec/CSI.md,
	// "Unmounting": umount -i, never forced or detached.
	unmountBody = `n=0; while read -r id up dev root at rest; do if [ "$at" = "$1" ]; then n=$((n+1)); [ "$id $dev $root" = "$2 $3 /" ] || no recorded mount; ` +
		`case "$rest" in *" - nfs $4 "*) ;; *) no recorded source;; esac; fi; done </proc/self/mountinfo; [ $n = 1 ] || no single mount; ` +
		`e=$(LC_ALL=C umount -i "$1" 2>&1) && s=0 || s=$?; [ $s = 0 ] || { echo "$e" >&2; case "$e" in *"target is busy"*) busy;; esac; no unmount: $s; }`
	// $1 device: how many mounts of it are left, in all mount namespaces.
	viewsBody = `cat /proc/[0-9]*/mountinfo 2>/dev/null | grep -cF " $1 / "; :`
	// $1 configuration, $2 PID file, $3 PID. The daemon ends by itself after SIGTERM and is
	// never killed.
	stopBody = `[ "$(cat "$2")" = "$3" ] || no recorded PID; [ "$(ps -ww -o command= -p "$3")" = "` + serveCommand + `" ] || no such daemon; kill -TERM "$3" || no signal; ` +
		`i=0; while kill -0 "$3" 2>/dev/null || [ -e "$2" ]; do [ $i -lt 15 ] || no end after 15 s; i=$((i+1)); sleep 1; done`
	// $1 run, $2 volume, $3 and $4 SHA-256 of its mark and configuration, $5 control
	// directory's name. find crosses no mount and follows no link. The run's directory goes
	// with its last volume.
	removeBody = `cd ` + labrunner.SmokeHostRoot + `/"$1" || no run directory; [ -L "$2" ] && no link; [ -O "$2" ] || no volume directory; ` +
		`[ "$(sha256 -q "$2/run.json")" = "$3" ] || no recorded mark; [ "$(sha256 -q "$2/config.json")" = "$4" ] || no recorded configuration; ` +
		`[ -e ` + labrunner.SmokeControlRoot + `/"$5.pid" ] && no stopped daemon; ` +
		`find "$2" -xdev -delete; [ -e "$2" ] && no complete removal; cd ` + labrunner.SmokeControlRoot + ` || no control root; ` +
		`[ -L "$5" ] && no control directory; find "$5" -xdev -delete; [ -e "$5" ] && no complete removal of the control directory; rmdir ` + labrunner.SmokeHostRoot + `/"$1" 2>/dev/null; :`
	// $1 guest mount. rmdir takes only an empty directory that is no mount point.
	rmdirBody = `rmdir "$1" || no empty directory`
	// $@ paths: which of them are there.
	residueBody = `for p; do if [ -e "$p" ] || [ -L "$p" ]; then echo "$p"; fi; done`
)

var deviceText = regexp.MustCompile(`^[0-9]+:[0-9]+$`)

// readMade reads create's record and refuses one of another plan or volume.
func readMade(req labrunner.SmokeRequest) (made, error) {
	var m made
	if err := labrunner.ReadJSON(madePath(req), &m); err != nil {
		return m, refused("no record of what create made: %w", err)
	}
	if m.PlanHash != req.PlanHash || m.Volume != req.Volume || m.VolumeID != volumeID(req.PlanHash, req.Volume) || m.MountID == 0 || m.DaemonPID < 2 || !deviceText.MatchString(m.Device) {
		return m, refused("the record of what create made is about something else")
	}
	return m, nil
}

// cleanup is L10 after a clean run: unmount, stop, remove, each only if all before it is
// proven, and only what create recorded.
func (a adapter) cleanup(ctx context.Context, req labrunner.SmokeRequest, f findings, r *labrunner.SmokeReceipt) error {
	f.lacks("health-unchanged", noHostHealth)
	v, _ := volumeOf(req)
	m, err := readMade(req)
	if err != nil {
		return f.note("normal-unpublish", v.Guest, nil, err)
	}
	commands, err := ledgerOf(req).ended()
	if err != nil {
		return f.note("clients-stopped", "commands", nil, err)
	}
	t, err := a.connect(ctx, req, v, "connection", f)
	if t == nil {
		return err
	}
	defer func() { _ = t.Close() }()
	identify(r, v)
	if err := a.unmountable(ctx, t, v, m, f, r); err != nil || f.open("versions", "normal-unpublish") {
		return err
	}
	if err := t.unpublish(ctx, v, m, f); err != nil || f.open("normal-unpublish") {
		return err
	}
	// Every probe has a certified end, and a mount in use cannot be unmounted normally.
	r.ClientsStopped = true
	_ = f.note("clients-stopped", "commands", commands, nil)
	if err := t.removeVolume(ctx, v, m, f, r); err != nil || f.open("volume-deleted") {
		return err
	}
	return t.residue(ctx, v, f, r)
}

// unmountable looks at the daemon and the mount. The export must answer: over one that
// does not, umount could block.
func (a adapter) unmountable(ctx context.Context, t *Transport, v labrunner.SmokeVolume, m made, f findings, r *labrunner.SmokeReceipt) error {
	host, err := t.hostVersions(ctx, candidate(t.req.Plan))
	if err := f.note("versions", v.Owner, host, err); err != nil || f.open("versions") {
		return err
	}
	daemon, err := t.daemon(ctx, v)
	if err == nil {
		r.Epoch, r.HostFilesystem = daemon.NFS.Epoch, labrunner.SmokeHostFilesystem
		err = errors.Join(daemon.ready(v), daemon.mine(m))
	}
	if err != nil {
		return f.note("normal-unpublish", v.Owner, nil, err)
	}
	table, err := t.read(ctx, Guest, "mounts", "cat /proc/self/mountinfo")
	if err != nil {
		return f.note("normal-unpublish", v.Guest, nil, err)
	}
	g, err := oneMount(table, v)
	if err == nil && (g.ID != m.MountID || g.Device != m.Device || g.Source != m.Source) {
		err = refused("the mount %d of %s on device %s is not the one that create made: %d, %s, %s", g.ID, g.Source, g.Device, m.MountID, m.Source, m.Device)
	}
	if err != nil {
		return f.note("normal-unpublish", v.Guest, g, err)
	}
	seen, err := t.wholeMount(ctx, v, daemon, tableMount(g))
	r.Filesystem, r.NFS = seen.Type, &seen
	return f.note("normal-unpublish", v.Guest, seen, err)
}

// unpublish unmounts once. The rule allows more attempts only after a restart of the server,
// and nothing here restarts it; after a failed L10 the runner asks for preservation.
func (t *Transport) unpublish(ctx context.Context, v labrunner.SmokeVolume, m made, f findings) error {
	_, err := t.script(ctx, Guest, script{name: "unmount", body: unmountBody, args: []string{v.GuestMount, strconv.Itoa(m.MountID), m.Device, m.Source}, effects: true})
	if err != nil {
		return f.note("normal-unpublish", v.Guest+" unmount", nil, err)
	}
	views, err := t.script(ctx, Guest, script{name: "views", body: viewsBody, args: []string{m.Device}})
	if err == nil && views != "0\n" {
		err = refused("the guest still has mounts of device %s: %.100q", m.Device, views)
	}
	if err == nil {
		err = t.unmounted(ctx, v)
	}
	return f.note("normal-unpublish", v.Guest+" unmount", map[string]string{"mounts_left": strings.TrimSpace(views)}, err)
}

func (t *Transport) unmounted(ctx context.Context, v labrunner.SmokeVolume) error {
	mounts, err := t.guestMounts(ctx, v)
	if err == nil && len(mounts) != 0 {
		err = refused("%d mounts at %s that create did not make", len(mounts), v.GuestMount)
	}
	return err
}

// removeVolume stops the daemon, looks once more that the volume is the run's and that
// nothing is mounted at its place in the guest, and removes it.
func (t *Transport) removeVolume(ctx context.Context, v labrunner.SmokeVolume, m made, f findings, r *labrunner.SmokeReceipt) error {
	const check = "volume-deleted"
	control, config := labrunner.SmokeControlDir(t.req.Plan.RunID, v.ID), v.HostDir+"/config.json"
	_, err := t.script(ctx, Host, script{name: "stop", body: stopBody, args: []string{config, pidFile(control), strconv.Itoa(m.DaemonPID)}, effects: true})
	if err != nil {
		return f.note(check, v.Owner, nil, err)
	}
	out, err := t.read(ctx, Host, "inspect", daemonBinary+" inspect --config "+config)
	if err != nil {
		return f.note(check, v.Owner, nil, err)
	}
	volume, verr := identity(out, "volume_id")
	node, nerr := identity(out, "node_id")
	if verr != nil || nerr != nil || volume != m.VolumeID || node != m.NodeID {
		return f.note(check, v.Owner, nil, refused("the directory holds another volume: %.300q", out))
	}
	if err := t.unmounted(ctx, v); err != nil {
		return f.note(check, v.Guest, nil, err)
	}
	name := control[len(labrunner.SmokeControlRoot)+1:]
	_, err = t.script(ctx, Host, script{name: "remove", body: removeBody, args: []string{t.req.Plan.RunID, v.ID, m.MarkSHA256, m.ConfigSHA256, name}, effects: true})
	if err != nil {
		return f.note(check, v.Owner, nil, err)
	}
	r.VolumeDeleted = true
	return f.note(check, v.Owner, m, nil)
}

// residue removes the empty mount point and looks at every path that create made.
func (t *Transport) residue(ctx context.Context, v labrunner.SmokeVolume, f findings, r *labrunner.SmokeReceipt) error {
	f.needs("no-residue", v.Guest, v.Owner)
	if _, err := t.script(ctx, Guest, script{name: "mount-point", body: rmdirBody, args: []string{v.GuestMount}, effects: true}); err != nil {
		return f.note("no-residue", v.Guest, nil, err)
	}
	control := labrunner.SmokeControlDir(t.req.Plan.RunID, v.ID)
	for _, q := range []struct {
		m     Machine
		name  string
		paths []string
	}{{Guest, v.Guest, []string{v.GuestMount}}, {Host, v.Owner, []string{v.HostDir, control, pidFile(control)}}} {
		left, err := t.script(ctx, q.m, script{name: "residue", body: residueBody, args: q.paths})
		if err == nil && left != "" {
			err = refused("still there: %.300q", left)
		}
		if err := f.note("no-residue", q.name, map[string][]string{"gone": q.paths}, err); err != nil {
			return err
		}
	}
	r.NoResidue = !f.open("no-residue")
	return nil
}
