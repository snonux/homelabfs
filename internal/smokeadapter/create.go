package smokeadapter

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"git.buetow.org/homelabfs/internal/guestmount"
	"git.buetow.org/homelabfs/internal/labrunner"
)

// The scripts of create. Each makes something new and refuses what is there already; what
// a failed one leaves stays for inspection.
const (
	// $1 run, $2 volume, $3 SHA-256 of the mark on stdin. The run's directory is shared by
	// its volumes, the volume's own must be new.
	hostDirBody = `umask 077; cd ` + labrunner.SmokeHostRoot + ` || no root; mkdir "$1" 2>/dev/null; [ -L "$1" ] && no link; [ -O "$1" ] || no run directory; ` +
		`mkdir "$1/$2" || no volume directory; cd "$1/$2" || no volume directory; cat >run.json || no mark; [ "$(sha256 -q run.json)" = "$3" ] || no whole mark`
	// $1 control directory, $2 PID file.
	nodeInitBody = `umask 077; mkdir ` + labrunner.SmokeControlRoot + ` 2>/dev/null; [ -L ` + labrunner.SmokeControlRoot + ` ] && no link; [ -O ` + labrunner.SmokeControlRoot + ` ] || no control root; ` + nodeInitEnd
	nodeInitEnd  = `[ -e "$2" ] && no free PID file; ` + daemonBinary + ` node-init --control "$1" || no node`
	// $1 host directory, $2 SHA-256 of the configuration on stdin.
	configBody = `umask 077; set -C; cd "$1" || no directory; cat >config.json || no new file; [ "$(sha256 -q config.json)" = "$2" ] || no whole file`
	// $1 configuration.
	volumeInitBody = daemonBinary + ` volume-init --config "$1" --disposable-validation || no volume`
	// $1 configuration, $2 PID file, $3 log. daemon(8) stays, holds the PID file and removes
	// it when the daemon has ended. If the file is there without the daemon, the end is
	// unknown: no last words.
	serveBody  = serveBegin + serveCommand + serveMiddle + serveCommand + serveEnd
	serveBegin = `umask 077; [ -e "$2" ] && no free PID file; ` +
		`/usr/sbin/daemon -f -p "$2" /bin/sh -c "exec `
	serveMiddle = ` >>$3 2>&1" || no start; ` +
		`i=0; while [ $i -lt 10 ]; do i=$((i+1)); sleep 1; p=$(cat "$2" 2>/dev/null); [ "$p" ] && [ "$(ps -ww -o command= -p "$p")" = "`
	serveEnd = `" ] && break; p=; done; ` +
		`if [ -z "$p" ]; then tail -c 400 "$3" >&2; [ -e "$2" ] && exit ` + failed + `; no daemon; fi; echo "$p"`
	serveCommand = daemonBinary + ` nfs-serve --config $1 --disposable-validation`
	failed       = "10" // scriptFailed
	// $1 guest mount, $2 source, $3 options. It ends with the guest's whole table.
	mountBody = `umask 022; mkdir ` + guestRoot + ` 2>/dev/null; [ -L ` + guestRoot + ` ] && no link; [ -O ` + guestRoot + ` ] || no mount root; mkdir "$1" || no new directory; ` +
		`mount -t nfs -o "$3" "$2" "$1" || no mount; cat /proc/self/mountinfo`
	guestRoot = "/mnt/hfs-smoke"

	// rootQuery prints device and inode of the mounted root and the device above it.
	rootQuery = `python3 -I -c 'import os,sys;a,b=map(os.stat,sys.argv[1:]);` +
		`print(os.major(a.st_dev),os.minor(a.st_dev),a.st_ino,os.major(b.st_dev),os.minor(b.st_dev))' `
)

// mark is run.json in the host directory: whose volume this is. The daemon knows nothing
// of a run.
type mark struct {
	Schema   string `json:"schema"`
	RunID    string `json:"run_id"`
	PlanHash string `json:"plan_hash"`
	Volume   string `json:"volume"`
	VolumeID string `json:"volume_id"` // the daemon's
}

// made is the controller's record of what create made. L10 touches nothing without it and
// nothing that differs from it.
type made struct {
	PlanHash string `json:"plan_hash"`
	Volume   string `json:"volume"`
	VolumeID string `json:"volume_id"`
	NodeID   string `json:"node_id"`
	// Nodes are the daemon's IDs of the nodes that keep the volume, by their names in the
	// plan, the owner too. A volume of one node leaves it out.
	Nodes map[string]string `json:"nodes,omitempty"`
	// Peers are the daemons beside the owner's, by the same names.
	Peers        map[string]peer `json:"peers,omitempty"`
	MarkSHA256   string          `json:"mark_sha256"`
	ConfigSHA256 string          `json:"config_sha256"`
	DaemonPID    int             `json:"daemon_pid"`
	MountID      int             `json:"mount_id"`
	Device       string          `json:"device"`
	Source       string          `json:"source"`
	// Before is there only under live.daemon_facts, for the owner. The others' are in Peers.
	Before *hostBefore `json:"before,omitempty"`
}

func madePath(req labrunner.SmokeRequest) string {
	return filepath.Join(req.Plan.StateDir, "smoke-made."+req.Volume+".json")
}

// rawSum is a SHA-256 as its 32 bytes.
func rawSum(text string) string {
	digest := sha256.Sum256([]byte(text))
	return string(digest[:])
}

func sum(raw []byte) string {
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}

// volumeID is the UUID that a volume of a plan gets.
func volumeID(planHash, volume string) string { return planID("volume", planHash, volume) }

// planID is a UUID for something of a volume, another one for each what.
func planID(what, planHash, volume string) string {
	digest := sum([]byte("homelabfs smoke " + what + "\n" + planHash + "\n" + volume))
	return digest[:8] + "-" + digest[8:12] + "-4" + digest[13:16] + "-8" + digest[17:20] + "-" + digest[20:32]
}

var uuidText = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// create makes one new volume of this run on the owner, serves it and mounts it in the
// guest. It stops at the first thing that is not as it must be and undoes nothing.
func (a adapter) create(ctx context.Context, req labrunner.SmokeRequest, f findings, r *labrunner.SmokeReceipt) error {
	v, _ := volumeOf(req)
	f.needs("dedicated-volume", v.Owner, v.Guest)
	f.needs("quota", v.Owner)
	f.needs("local-primary", v.Owner)
	f.needs("run-ownership", v.Owner, v.Guest)
	t, err := a.connect(ctx, req, v, "connection", f)
	if t == nil {
		return err
	}
	defer func() { _ = t.Close() }()
	identify(r, v)
	host, err := t.hostVersions(ctx, candidate(req.Plan))
	if err := f.note("versions", v.Owner, host, err); err != nil || f.open("versions") {
		return err
	}
	mounts, err := t.guestMounts(ctx, v)
	if err == nil && len(mounts) != 0 {
		err = refused("%d mounts at %s before the volume exists", len(mounts), v.GuestMount)
	}
	if err != nil {
		return f.note("dedicated-volume", v.Guest, nil, err)
	}
	var m made
	if v.Formation == nil {
		m, err = t.makeVolume(ctx, v)
	} else {
		if err := a.formable(ctx, t, v, f); err != nil || f.open("connection", "versions", "run-ownership") {
			return err
		}
		m, err = a.formVolume(ctx, t, v)
	}
	if err := f.note("run-ownership", v.Owner, m, err); err != nil || f.open("run-ownership") {
		return err
	}
	daemon, err := a.serving(ctx, t, v, m, f, r)
	if err != nil || f.open("dedicated-volume", "quota", "local-primary") {
		return err
	}
	if req.Plan.Live.DaemonFacts {
		m.Before = &hostBefore{Generation: daemon.Status.Volumes[0].Generation, Host: daemon.NFS.Host}
		if v.Formation != nil {
			m.Before.Asked = daemon.asked
			if err := a.peersBefore(ctx, t, v, m); err != nil {
				return err
			}
		}
	}
	return t.publish(ctx, v, m, daemon, f, r)
}

// open reports whether something speaks against one of checks.
func (f findings) open(checks ...string) bool {
	for _, c := range checks {
		if len(f.missing[c]) != 0 {
			return true
		}
	}
	return false
}

// makeVolume makes the directories, the identities and the configuration, and starts the
// daemon.
func (t *Transport) makeVolume(ctx context.Context, v labrunner.SmokeVolume) (made, error) {
	run := t.req.Plan.RunID
	m, raw, err := t.newVolume(v)
	if err != nil {
		return m, err
	}
	control, config := v.ControlDir(run), v.HostDir+"/config.json"
	if _, err := t.script(ctx, Host, script{name: "host-dir", body: hostDirBody, args: []string{run, v.ID, m.MarkSHA256}, stdin: raw, effects: true}); err != nil {
		return m, err
	}
	_, err = t.script(ctx, Host, script{name: "node-init", body: nodeInitBody, args: []string{control, pidFile(control)}, effects: true,
		check: func(said string) (err error) { m.NodeID, err = identity(said, "node_id"); return err }})
	if err != nil {
		return m, err
	}
	if raw, err = daemonConfig(v, m, control); err != nil {
		return m, refused("%w", err)
	}
	m.ConfigSHA256 = sum(raw)
	if _, err := t.script(ctx, Host, script{name: "config", body: configBody, args: []string{v.HostDir, m.ConfigSHA256}, stdin: raw, effects: true}); err != nil {
		return m, err
	}
	_, err = t.script(ctx, Host, script{name: "volume-init", body: volumeInitBody, args: []string{config}, effects: true, check: func(said string) error {
		if id, err := identity(said, "volume_id"); err != nil || id != m.VolumeID {
			return fmt.Errorf("it made volume %q, not %s: %w", id, m.VolumeID, err)
		}
		return nil
	}})
	if err != nil {
		return m, err
	}
	m.DaemonPID, err = t.start(ctx, Host, "serve", serveBody, config, pidFile(control), v.HostDir+"/daemon.log")
	return m, err
}

// newVolume is what is known of v before anything of it exists, and its mark.
func (t *Transport) newVolume(v labrunner.SmokeVolume) (made, []byte, error) {
	run := t.req.Plan.RunID
	m := made{PlanHash: t.req.PlanHash, Volume: v.ID, VolumeID: volumeID(t.req.PlanHash, v.ID)}
	if !plainID.MatchString(run) || !plainID.MatchString(v.ID) || v.HostDir != labrunner.SmokeHostDir(run, v.ID) || v.GuestMount != guestRoot+"/"+v.ID {
		return m, nil, refused("not the directories of a smoke volume: %q, %q", v.HostDir, v.GuestMount)
	}
	raw, err := json.Marshal(mark{"hfs-smoke-run-v1", run, t.req.PlanHash, v.ID, m.VolumeID})
	if err != nil {
		return m, nil, refused("%w", err)
	}
	m.MarkSHA256 = sum(raw)
	return m, raw, nil
}

// start starts a daemon and returns its PID.
func (t *Transport) start(ctx context.Context, on Machine, name, body string, args ...string) (pid int, err error) {
	_, err = t.script(ctx, on, script{name: name, body: body, args: args, effects: true, daemon: true,
		check: func(said string) (err error) {
			if pid, err = strconv.Atoi(strings.TrimSuffix(said, "\n")); err == nil && pid < 2 {
				err = errors.New("not a PID")
			}
			return err
		}})
	return pid, err
}

// pidFile is beside the control directory, which is the daemon's own.
func pidFile(control string) string { return control + ".pid" }

// identity reads a UUID from the one JSON object that a command of the daemon printed.
func identity(said, name string) (string, error) {
	object, err := exactObject([]byte(said))
	if err != nil {
		return "", err
	}
	var id string
	if err := json.Unmarshal(object[name], &id); err != nil || !uuidText.MatchString(id) {
		return "", fmt.Errorf("%s is %.100q", name, object[name])
	}
	return id, nil
}

// daemonConfig is the daemon's config.json (docs/spec/Configuration.md). mountpoint is a key
// that it must have; nothing is mounted on the host and the directory is not made.
func daemonConfig(v labrunner.SmokeVolume, m made, control string) ([]byte, error) {
	return json.Marshal(struct {
		FormatVersion   int    `json:"format_version"`
		NodeID          string `json:"node_id"`
		VolumeID        string `json:"volume_id"`
		ControlDir      string `json:"control_dir"`
		VolumeDir       string `json:"volume_dir"`
		Mountpoint      string `json:"mountpoint"`
		NFSListen       string `json:"nfs_listen"`
		NFSClient       string `json:"nfs_client"`
		NFSLogicalBytes int64  `json:"nfs_logical_bytes"`
	}{1, m.NodeID, m.VolumeID, control, v.HostDir + "/volume", v.HostDir + "/mountpoint",
		fmt.Sprintf("%s:%d", v.NFSServer, v.NFSPort), v.NFSClient, v.MaxBytes})
}

// mine says why the daemon's answers are not about the volume that create made, or nothing.
func (d daemonFacts) mine(m made) error {
	if d.Volume.VolumeID != m.VolumeID || d.Volume.NodeID != m.NodeID {
		return refused("the daemon has volume %q of node %q, create made %s of %s", d.Volume.VolumeID, d.Volume.NodeID, m.VolumeID, m.NodeID)
	}
	return nil
}

// serving waits until the new daemon serves and judges its answers.
func (a adapter) serving(ctx context.Context, t *Transport, v labrunner.SmokeVolume, m made, f findings, r *labrunner.SmokeReceipt) (daemonFacts, error) {
	daemon, err := a.askDaemon(ctx, t, v, func(error) bool { return false })
	if err != nil {
		return daemon, f.note("local-primary", v.Owner, nil, err)
	}
	r.Epoch, r.HostFilesystem = daemon.NFS.Epoch, labrunner.SmokeHostFilesystem
	if err = daemon.ready(v); err == nil {
		err = daemon.build(candidate(t.req.Plan))
	}
	_ = f.note("local-primary", v.Owner, daemon, err)
	_ = f.note("dedicated-volume", v.Owner, daemon.Volume, daemon.mine(m))
	err = nil
	if daemon.NFS.LogicalBytes != v.MaxBytes {
		err = refused("the daemon's limit is %d bytes, the plan names %d", daemon.NFS.LogicalBytes, v.MaxBytes)
	}
	return daemon, f.note("quota", v.Owner, map[string]int64{"logical_bytes": daemon.NFS.LogicalBytes}, err)
}

// mountOptions are those of docs/spec/CSI.md, "Mount options", which the node service uses.
func mountOptions(port int) string {
	return strings.Join(slices.Concat([]string{"rw"}, guestmount.NoPrivilege, guestmount.WithPorts(uint16(port), guestmount.FixedOptions)), ",")
}

// publish mounts the volume in the guest and records that mount before its end is on
// record: L10 never unmounts one that is not.
func (t *Transport) publish(ctx context.Context, v labrunner.SmokeVolume, m made, daemon daemonFacts, f findings, r *labrunner.SmokeReceipt) error {
	var seen labrunner.SmokeNFSMount
	_, err := t.script(ctx, Guest, script{name: "mount", body: mountBody, args: []string{v.GuestMount, v.NFSServer + ":/", mountOptions(v.NFSPort)}, effects: true, check: func(table string) error {
		g, err := oneMount(table, v)
		if err != nil {
			return err
		}
		m.MountID, m.Device, m.Source = g.ID, g.Device, g.Source
		seen = tableMount(g)
		return labrunner.WriteJSON(madePath(t.req), m)
	}})
	if err != nil {
		return f.note("run-ownership", v.Guest, nil, err)
	}
	_ = f.note("run-ownership", v.Guest, m, nil)
	seen, err = t.wholeMount(ctx, v, daemon, seen)
	r.Filesystem, r.NFS = seen.Type, &seen
	return f.note("dedicated-volume", v.Guest, seen, err)
}

// oneMount is the only mount at v's guest mount, if nothing hides it.
func oneMount(table string, v labrunner.SmokeVolume) (guestmount.GuestMount, error) {
	found, err := guestmount.MountsAt(table, v.GuestMount)
	switch {
	case err != nil:
		return guestmount.GuestMount{}, refused("%w", err)
	case len(found) != 1:
		return guestmount.GuestMount{}, refused("%d mounts at %s, want exactly one", len(found), v.GuestMount)
	case found[0].Hidden:
		return guestmount.GuestMount{}, refused("another mount hides the one at %s", v.GuestMount)
	}
	return found[0], nil
}

func tableMount(g guestmount.GuestMount) labrunner.SmokeNFSMount {
	return labrunner.SmokeNFSMount{Type: g.Type, Source: g.Source, Root: g.Root, Device: g.Device, Options: g.Options, SuperOptions: g.SuperOptions}
}

// wholeMount adds to seen what stat says of the mounted root and holds the whole to the
// mount check. The table is judged first: stat on a wrong mount could block.
func (t *Transport) wholeMount(ctx context.Context, v labrunner.SmokeVolume, daemon daemonFacts, seen labrunner.SmokeNFSMount) (labrunner.SmokeNFSMount, error) {
	seen.DaemonListen, seen.RootFileID = daemon.NFS.Listen, daemon.NFS.RootFileID
	if err := labrunner.CheckSmokeMountTable(v, seen); err != nil {
		return seen, refused("%w", err)
	}
	if !plainArgument.MatchString(v.GuestMount) {
		return seen, refused("not a plain guest mount: %q", v.GuestMount)
	}
	out, err := t.readLine(ctx, Guest, "root", rootQuery+v.GuestMount+" "+guestRoot)
	if err != nil {
		return seen, err
	}
	n := strings.Split(out, " ")
	if len(n) != 5 {
		return seen, refused("root of the guest's mount: %.200q", out)
	}
	if seen.RootInode, err = strconv.ParseUint(n[2], 10, 64); err != nil {
		return seen, refused("root of the guest's mount: %w", err)
	}
	seen.RootDevice, seen.ParentDevice = n[0]+":"+n[1], n[3]+":"+n[4]
	if err := labrunner.CheckSmokeMount(v, &seen); err != nil {
		return seen, refused("%w", err)
	}
	return seen, nil
}
