package smokeadapter

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"

	"git.buetow.org/homelabfs/internal/guestmount"
	"git.buetow.org/homelabfs/internal/labrunner"
)

// The scripts of L10 after a clean run, beside those of views.go and remove.go. Each looks
// once more, on its machine, at what it is about to take away.
const (
	// $1 guest mount, $2 mount ID, $3 device, $4 source. The rule is docs/spec/CSI.md,
	// "Unmounting": umount -i, never forced or detached.
	unmountBody = `n=0; while read -r id up dev root at rest; do if [ "$at" = "$1" ]; then n=$((n+1)); [ "$id $dev $root" = "$2 $3 /" ] || no recorded mount; ` +
		`case "$rest" in *" - nfs $4 "*) ;; *) no recorded source;; esac; fi; done </proc/self/mountinfo; [ $n = 1 ] || no single mount; ` +
		`e=$(LC_ALL=C umount -i "$1" 2>&1) && s=0 || s=$?; [ $s = 0 ] || { echo "$e" >&2; case "$e" in *"target is busy"*) busy;; esac; no unmount: $s; }`
	// $1 guest mount. rmdir takes only an empty directory that is no mount point.
	rmdirBody = `rmdir "$1" || no empty directory`
	// $@ paths: which of them are there.
	residueBody = `for p; do if [ -e "$p" ] || [ -L "$p" ]; then echo "$p"; fi; done`
)

var (
	deviceText = regexp.MustCompile(`^[0-9]+:[0-9]+$`)
	digestText = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// readMade reads create's record and refuses one of another plan or volume.
func readMade(req labrunner.SmokeRequest) (made, error) {
	var m made
	if err := labrunner.ReadJSON(madePath(req), &m); err != nil {
		return m, refused("no record of what create made: %w", err)
	}
	if m.PlanHash != req.PlanHash || m.Volume != req.Volume || m.VolumeID != volumeID(req.PlanHash, req.Volume) || m.MountID == 0 || m.DaemonPID < 2 || !deviceText.MatchString(m.Device) ||
		!digestText.MatchString(m.MarkSHA256) || !digestText.MatchString(m.ConfigSHA256) {
		return m, refused("the record of what create made is about something else")
	}
	return m, nil
}

// cleanup is L10 after a clean run: unmount, stop, remove, each only if all before it is
// proven, and only what create recorded. A run that fails keeps its volume, so the daemon
// is stopped and the volume removed only if every other check of L10 is proven by then.
func (a adapter) cleanup(ctx context.Context, req labrunner.SmokeRequest, f findings, r *labrunner.SmokeReceipt) error {
	if a.health == nil {
		f.lacks("health-unchanged", noFacts)
	}
	v, _ := volumeOf(req)
	m, err := readMade(req)
	if err != nil {
		return f.note("normal-unpublish", v.Guest, nil, err)
	}
	commands, err := ledgerOf(req).ended()
	if err != nil {
		return f.note("clients-stopped", "commands", nil, err)
	}
	if err := cleanRun(req); err != nil { // before anything is sent, so that preservation finds all as it was
		return f.note("volume-deleted", "records of the run", nil, err)
	}
	t, err := a.connect(ctx, req, v, "connection", f)
	if t == nil {
		return err
	}
	defer func() { _ = t.Close() }()
	identify(r, v)
	if v.Formation != nil {
		if err := m.peersOf(v); err != nil {
			return f.note("volume-deleted", "records", nil, err)
		}
		if err := a.othersReady(ctx, t, v, f); err != nil || f.open("connection", "versions") {
			return err
		}
	}
	if err := a.unmountable(ctx, t, v, m, f, r); err != nil || f.open("versions", "normal-unpublish") {
		return err
	}
	if err := t.unpublish(ctx, v, m, f); err != nil || f.open("normal-unpublish") {
		return err
	}
	// Every probe has a certified end, and a mount in use cannot be unmounted normally.
	_ = f.note("clients-stopped", "commands", commands, nil)
	if err := a.disconnected(ctx, t, v, f); err != nil || f.open("clients-stopped") {
		return err
	}
	r.ClientsStopped = true
	if err := a.hostHealth(ctx, t, v, f); err != nil {
		return err
	}
	if !f.provenBut(req, "volume-deleted", "no-residue") {
		f.lacks("volume-deleted", "kept with its daemon, because another check is not proven")
		return nil
	}
	if v.Formation != nil {
		err = t.removeFormed(ctx, v, m, commands, f, r)
	} else {
		err = t.removeVolume(ctx, v, m, f, r)
	}
	if err != nil || f.open("volume-deleted") {
		return err
	}
	return t.residue(ctx, v, f, r)
}

// provenBut reports whether nothing speaks against any finding and every check of the
// operation was looked at, except for those named.
func (f findings) provenBut(req labrunner.SmokeRequest, except ...string) bool {
	for check, why := range f.missing {
		if len(why) != 0 && !slices.Contains(except, check) {
			return false
		}
	}
	for _, check := range labrunner.SmokeChecks(req) {
		if len(f.observed[check]) == 0 && !slices.Contains(except, check) {
			return false
		}
	}
	return true
}

// disconnected waits a little until the daemon has no connection left: one that stays is a
// client that no mount table of this guest shows.
func (a adapter) disconnected(ctx context.Context, t *Transport, v labrunner.SmokeVolume, f findings) error {
	open, err := a.openConnections(ctx, t, v)
	return noteConnections(f, v, open, err)
}

func noteConnections(f findings, v labrunner.SmokeVolume, open uint64, err error) error {
	if err == nil && open != 0 {
		err = refused("the daemon still has %d connections", open)
	}
	return f.note("clients-stopped", v.Owner, map[string]uint64{"open_connections": open}, err)
}

// openConnections is the last answer of the daemon, asked again while there is one.
func (a adapter) openConnections(ctx context.Context, t *Transport, v labrunner.SmokeVolume) (uint64, error) {
	open, err := t.connections(ctx, v)
	for range maxAsks {
		if err != nil || open == 0 || !pauseFor(ctx, a.pause) {
			break
		}
		open, err = t.connections(ctx, v)
	}
	return open, err
}

// connections is the daemon's open_connections, which it must say.
func (t *Transport) connections(ctx context.Context, v labrunner.SmokeVolume) (uint64, error) {
	out, err := t.read(ctx, Host, "nfs-status", daemonBinary+" nfs-status --config "+v.HostDir+"/config.json")
	if err != nil {
		return 0, err
	}
	object, err := says("nfs-status", []byte(out))
	if err != nil {
		return 0, refused("%w", err)
	}
	var open *uint64
	if err := json.Unmarshal(object["open_connections"], &open); err != nil || open == nil {
		return 0, refused("nfs-status: open_connections is %.100q", object["open_connections"])
	}
	return *open, nil
}

// unmountable looks at the daemon, at the mount and for every other view of the export. The export must answer: over one that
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
	g, err := t.recordedMount(ctx, v, m)
	if err != nil {
		return f.note("normal-unpublish", v.Guest, g, err)
	}
	seen, err := t.wholeMount(ctx, v, daemon, tableMount(g))
	r.Filesystem, r.NFS = seen.Type, &seen
	if err := f.note("normal-unpublish", v.Guest, seen, err); err != nil || f.open("normal-unpublish") {
		return err
	}
	views, err := t.views(ctx, "views-before", v, m)
	if err == nil {
		err = views.only()
	}
	return f.note("normal-unpublish", v.Guest+" views before", views, err)
}

// recordedMount is the one mount at v's guest mount, if it is the one that create made.
func (t *Transport) recordedMount(ctx context.Context, v labrunner.SmokeVolume, m made) (guestmount.GuestMount, error) {
	table, err := t.read(ctx, Guest, "mounts", "cat /proc/self/mountinfo")
	if err != nil {
		return guestmount.GuestMount{}, err
	}
	g, err := oneMount(table, v)
	if err == nil && (g.ID != m.MountID || g.Device != m.Device || g.Source != m.Source) {
		err = refused("the mount %d of %s on device %s is not the one that create made: %d, %s, %s", g.ID, g.Source, g.Device, m.MountID, m.Source, m.Device)
	}
	return g, err
}

// unpublish unmounts once. The rule allows more attempts only after a restart of the server,
// and nothing here restarts it; after a failed L10 the runner asks for preservation.
func (t *Transport) unpublish(ctx context.Context, v labrunner.SmokeVolume, m made, f findings) error {
	_, err := t.script(ctx, Guest, script{name: "unmount", body: unmountBody, args: []string{v.GuestMount, strconv.Itoa(m.MountID), m.Device, m.Source}, effects: true})
	if err != nil {
		return f.note("normal-unpublish", v.Guest+" unmount", nil, err)
	}
	return t.withdrawn(ctx, v, m, f)
}

func (t *Transport) unmounted(ctx context.Context, v labrunner.SmokeVolume) error {
	mounts, err := t.guestMounts(ctx, v)
	if err == nil && len(mounts) != 0 {
		err = refused("%d mounts at %s that create did not make", len(mounts), v.GuestMount)
	}
	return err
}

// residue removes the empty mount point and looks at every path that create made.
func (t *Transport) residue(ctx context.Context, v labrunner.SmokeVolume, f findings, r *labrunner.SmokeReceipt) error {
	f.needs("no-residue", v.Guest, v.Owner)
	if _, err := t.script(ctx, Guest, script{name: "mount-point", body: rmdirBody, args: []string{v.GuestMount}, effects: true}); err != nil {
		return f.note("no-residue", v.Guest, nil, err)
	}
	control := v.ControlDir(t.req.Plan.RunID)
	type place struct {
		m     Machine
		name  string
		paths []string
	}
	host := []string{v.HostDir, control, pidFile(control)}
	places := []place{{Guest, v.Guest, []string{v.GuestMount}}, {Host, v.Owner, host}}
	if v.Formation != nil {
		for name := range otherReplicas(v) {
			f.needs("no-residue", name)
			places = append(places, place{replicaOn(name), name, host})
		}
	}
	for _, q := range places {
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
