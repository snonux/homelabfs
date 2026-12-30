package smokeadapter

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// L10 after a failed run (docs/Live-smoke-tests.md, "After a failed run"). It deletes
// nothing: its two effects are one normal unmount and one SIGTERM to the recorded daemon.
const (
	// $1 guest mount. A line for each name in it: type, size, path.
	namesBody = `cd "$1" || no mounted root; n=$(find . -xdev -mindepth 1 | head -n 501 | wc -l) && [ "$n" -le 500 ] || no list of at most 500 names; ` +
		`find . -xdev -mindepth 1 -exec stat -c "%F,%s,%n" {} + || no whole list`
	// $1 host directory, $2 PID file, $3 and $4 SHA-256 of mark and configuration. It
	// prints how many files the volume at rest has and the KiB that they use on disk.
	keptBody = `LC_ALL=C; export LC_ALL; for d in "$1" "$1/volume"; do [ -L "$d" ] && no directory but a link: "$d"; [ -d "$d" ] && [ -O "$d" ] || no own directory "$d"; done; cd "$1" || no host directory; ` +
		`[ "$(sha256 -q run.json)" = "$3" ] || no recorded mark; [ "$(sha256 -q config.json)" = "$4" ] || no recorded configuration; [ -e "$2" ] && no stopped daemon; ` +
		`p=$(ps -axww -o command=) && [ "$p" ] || no process table; case "$p" in *"$1/config.json"*) no end of all processes with this configuration;; esac; ` +
		`[ -f volume/volume.json ] || no volume; exec 9<volume/volume.json; lockf -s -t 0 9 || no free volume, its lock is taken; ` +
		`n=$(find volume -type f | wc -l) && k=$(du -sk volume) || no count; set -- $k; echo "$((n)) $1"`
)

// commandEnds are the recorded ends of a volume's commands, by STEP.COMMAND and, from the
// second attempt on, .NUMBER.
type commandEnds map[string]endedRecord

// any reports whether an attempt of the command, in any step, has an end that is as asked.
func (c commandEnds) any(command string, is func(endedRecord) bool) bool {
	for key, end := range c {
		if parts := strings.Split(key, "."); len(parts) > 1 && parts[1] == command && is(end) {
			return true
		}
	}
	return false
}

// removals are the ends of all removals that were sent, one on each node.
func (c commandEnds) removals() map[string]string {
	said := map[string]string{}
	for _, name := range []string{"remove-a", "remove-b", "remove"} {
		if c.any(name, wasSent) {
			said[name] = "not done"
		}
		if c.any(name, did) {
			said[name] = "done"
		}
	}
	return said
}

func wasSent(e endedRecord) bool { return e.Sent }

// did is for an end after which the work of the command is done.
func did(e endedRecord) bool { return e.Sent && !e.Busy && e.Exit == scriptDone }

// incompleteCreate reports only recorded command ends on this volume.
// Keep counts so a retry cannot hide a prior outcome or grow the receipt.
// Even a successful command says nothing about the current remote state.
type incompleteCreate struct {
	Recorded map[string]map[string]int `json:"recorded"`
	Mount    string                    `json:"mount"`
	Daemon   string                    `json:"daemon"`
}

func (c commandEnds) incompleteCreate() incompleteCreate {
	counts := map[string]map[string]int{"volume-init": {}, "serve": {}, "mount": {}}
	for _, peer := range []string{"serve-a", "serve-b"} { // the daemons beside the owner's, if there are any
		if c.any(peer, func(endedRecord) bool { return true }) {
			counts[peer] = map[string]int{}
		}
	}
	for key, end := range c {
		_, rest, _ := strings.Cut(key, ".")
		name, _, _ := strings.Cut(rest, ".")
		byOutcome := counts[name]
		if byOutcome == nil {
			continue
		}
		switch {
		case !end.Sent:
			byOutcome["not_sent"]++
		case end.Busy:
			byOutcome["busy"]++
		case did(end):
			byOutcome["done"]++
		default:
			byOutcome["failed"]++
		}
	}
	return incompleteCreate{Recorded: counts, Mount: "unknown", Daemon: "unknown"}
}

// preserve is L10 after a failed run: unmount and stop normally, each only if all before it
// is proven, and look at what is kept.
func (a adapter) preserve(ctx context.Context, req labrunner.SmokeRequest, f findings, r *labrunner.SmokeReceipt) error {
	if a.health == nil {
		f.lacks("health-unchanged", noFacts)
	}
	v, _ := volumeOf(req)
	ended, err := ledgerOf(req).ended()
	if err != nil {
		return f.note("clients-stopped", "commands", nil, err)
	}
	commands := commandEnds(ended)
	if removals := commands.removals(); len(removals) != 0 {
		return f.note("failed-data-preserved", v.Owner, removals, refused("a removal of this volume was sent already; nothing more is sent: %v", removals))
	}
	m, err := readMade(req)
	sent := slices.ContainsFunc(slices.Collect(maps.Values(ended)), wasSent)
	if err != nil && (sent || !errors.Is(err, os.ErrNotExist)) {
		return f.note("normal-unpublish", v.Guest, commands.incompleteCreate(),
			refused("create did not end or its mount record is missing or invalid. The mount and daemon are for a person to check (%w)", err))
	}
	if err == nil && v.Formation != nil {
		if perr := m.peersOf(v); perr != nil { // before the unmount: then all stays as it was
			return f.note("normal-unpublish", v.Owner, nil, perr)
		}
	}
	f.needs("retained-inventory", v.Owner)
	t, cerr := a.connect(ctx, req, v, "connection", f)
	if t == nil {
		return cerr
	}
	defer func() { _ = t.Close() }()
	identify(r, v)
	if err != nil {
		return a.absent(ctx, t, v, f, r)
	}
	host, err := t.hostVersions(ctx, candidate(req.Plan))
	if err := f.note("versions", v.Owner, host, err); err != nil || f.open("versions") {
		return err
	}
	if v.Formation != nil {
		if err := a.othersReady(ctx, t, v, f); err != nil || f.open("connection", "versions") {
			return err
		}
	}
	atRest, err := a.withdraw(ctx, t, v, m, commands, f, r)
	if err != nil || f.open("normal-unpublish", "clients-stopped") {
		return err
	}
	if err := a.hostHealth(ctx, t, v, f); err != nil {
		return err
	}
	used, err := t.lastUsed(ctx, v, m, atRest)
	if isUncertain(err) {
		return err
	}
	if v.Formation != nil {
		return t.keepFormed(ctx, v, m, commands, used, err, f, r)
	}
	return t.keep(ctx, v, m, atRest, used, err, f, r)
}

// hostHealth notes the health, if anything can tell it.
func (a adapter) hostHealth(ctx context.Context, t *Transport, v labrunner.SmokeVolume, f findings) error {
	if a.health == nil {
		return nil
	}
	seen, err := a.health(ctx, t, v)
	return f.note("health-unchanged", v.Owner, seen, err)
}

// absent proves that a volume for which nothing was ever sent does not exist.
func (a adapter) absent(ctx context.Context, t *Transport, v labrunner.SmokeVolume, f findings, r *labrunner.SmokeReceipt) error {
	control := v.ControlDir(t.req.Plan.RunID)
	type place struct {
		m     Machine
		name  string
		check string
		paths []string
	}
	places := []place{{Guest, v.Guest, "normal-unpublish", []string{v.GuestMount}}, {Host, v.Owner, "failed-data-preserved", []string{v.HostDir, control, pidFile(control)}}}
	if v.Formation != nil {
		if err := a.othersReady(ctx, t, v, f); err != nil || f.open("connection", "versions") {
			return err
		}
		for name := range otherReplicas(v) {
			places = append(places, place{replicaOn(name), name, "failed-data-preserved", places[1].paths})
		}
	}
	for _, q := range places {
		there, err := t.script(ctx, q.m, script{name: "residue", body: residueBody, args: q.paths})
		if err == nil && there != "" {
			err = refused("create was never sent, but there is %.300q", there)
		}
		if err := f.note(q.check, q.name, map[string][]string{"absent": q.paths}, err); err != nil || f.open(q.check) {
			return err
		}
	}
	// No mount has this device, so only the server's address and port count.
	views, err := t.views(ctx, "views-after", v, made{Device: "none"})
	if err == nil {
		err = views.gone()
	}
	if err := f.note("clients-stopped", v.Guest, views, err); err != nil || f.open("clients-stopped") {
		return err
	}
	if err := a.hostHealth(ctx, t, v, f); err != nil {
		return err
	}
	kept := labrunner.RetainedSmokeVolume{ID: v.ID, Guest: v.Guest, Owner: v.Owner, MaxBytes: v.MaxBytes, RetainUntil: retainUntil(t.req.Plan)}
	r.ClientsStopped, r.PreservedFailedData, r.RetainedVolumes = true, true, []labrunner.RetainedSmokeVolume{kept}
	return f.note("retained-inventory", v.Owner, kept, nil)
}

func retainUntil(p labrunner.Plan) time.Time {
	return p.Created.Add(time.Duration(p.Budget.RetentionHours) * time.Hour)
}

// withdraw unmounts the recorded mount, unless an earlier L10 did, and proves that no view
// and no connection is left. It reports whether the daemon should have ended before; then
// only keep can prove that, and that no client is left.
func (a adapter) withdraw(ctx context.Context, t *Transport, v labrunner.SmokeVolume, m made, commands commandEnds, f findings, r *labrunner.SmokeReceipt) (atRest bool, err error) {
	f.needs("clients-stopped", v.Owner) // the records of the commands alone prove nothing
	if commands.any("unmount", did) {
		f.lacks("mount-identity", "an earlier L10 unmounted, so this one cannot show the mount")
		err = t.withdrawn(ctx, v, m, f)
	} else {
		if err := a.published(ctx, t, v, m, commands, f, r); err != nil || f.open("normal-unpublish") {
			return false, err
		}
		err = t.unpublish(ctx, v, m, f)
	}
	if err != nil || f.open("normal-unpublish") {
		return false, err
	}
	_ = f.note("clients-stopped", "commands", commands, nil)
	if commands.any("stop", did) {
		return true, nil
	}
	open, err := a.openConnections(ctx, t, v)
	if err != nil && !isUncertain(err) && commands.any("stop", wasSent) {
		return true, nil // it had its signal, and may have ended after the script's limit
	}
	err = noteConnections(f, v, open, err)
	r.ClientsStopped = err == nil && !f.open("clients-stopped")
	return false, err
}

// published looks at the daemon, the mount, the names in it and every other view of the
// export. The mount must be the recorded one, but it is not held to the mount check: a wrong
// option may be what failed.
func (a adapter) published(ctx context.Context, t *Transport, v labrunner.SmokeVolume, m made, commands commandEnds, f findings, r *labrunner.SmokeReceipt) error {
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
	seen := tableMount(g)
	seen.DaemonListen, seen.RootFileID = daemon.NFS.Listen, daemon.NFS.RootFileID
	r.Filesystem, r.NFS = seen.Type, &seen
	_ = f.note("normal-unpublish", v.Guest, seen, nil)
	views, err := t.views(ctx, "views-before", v, m)
	if err == nil {
		err = views.only()
	}
	if err := f.note("normal-unpublish", v.Guest+" views before", views, err); err != nil || f.open("normal-unpublish") {
		return err
	}
	names, err := t.names(ctx, v, commands)
	return f.note("retained-inventory", v.Guest, names, err)
}

// keptOnDisk is what the owner has of the volume at rest. DiskKiB is not what the quota
// measures.
type keptOnDisk struct {
	HostDir     string    `json:"host_dir"`
	VolumeID    string    `json:"volume_id"`
	Published   bool      `json:"published"`
	MaxBytes    int64     `json:"max_bytes"`
	Files       uint64    `json:"files"`
	DiskKiB     uint64    `json:"disk_kib"`
	UsedBytes   *uint64   `json:"used_bytes,omitempty"` // as the daemon said before its stop
	RetainUntil time.Time `json:"retain_until"`
}

// retained is what the receipt says of a volume that exists and whose used bytes are known.
func (k keptOnDisk) retained(v labrunner.SmokeVolume) labrunner.RetainedSmokeVolume {
	return labrunner.RetainedSmokeVolume{ID: v.ID, Guest: v.Guest, Owner: v.Owner, Exists: true, MaxBytes: k.MaxBytes, UsedBytes: int64(*k.UsedBytes), RetainUntil: k.RetainUntil}
}

// keep stops the daemon, unless it should have ended before, and looks that the volume is
// whole enough to be opened again: the recorded one, at rest and free. unknown says why used
// is not known.
func (t *Transport) keep(ctx context.Context, v labrunner.SmokeVolume, m made, atRest bool, used *uint64, unknown error, f findings, r *labrunner.SmokeReceipt) error {
	config, pid := v.HostDir+"/config.json", pidFile(v.ControlDir(t.req.Plan.RunID))
	if !atRest {
		_, err := t.script(ctx, Host, script{name: "stop", body: stopBody, args: []string{config, pid, strconv.Itoa(m.DaemonPID)}, effects: true})
		if err := f.note("normal-unpublish", v.Owner+" stop", map[string]int{"daemon_pid": m.DaemonPID}, err); err != nil || f.open("normal-unpublish") {
			return err
		}
	}
	out, err := t.script(ctx, Host, script{name: "kept", body: keptBody, args: []string{v.HostDir, pid, m.MarkSHA256, m.ConfigSHA256}})
	k := keptOnDisk{HostDir: v.HostDir, VolumeID: m.VolumeID, MaxBytes: v.MaxBytes, RetainUntil: retainUntil(t.req.Plan)}
	if err == nil {
		if n, serr := fmt.Sscanf(out, "%d %d\n", &k.Files, &k.DiskKiB); n != 2 || k.Files == 0 {
			err = refused("the count of the volume's files is %.100q, %v", out, serr)
		}
	}
	if err == nil {
		err = t.sameVolume(ctx, v, m)
	}
	if err := f.note("failed-data-preserved", v.Owner, k, err); err != nil || f.open("failed-data-preserved") {
		return err
	}
	r.PreservedFailedData = true
	if atRest { // nobody was asked for connections, but a daemon that is not there has none
		_ = f.note("clients-stopped", v.Owner, map[string]string{"daemon": "ended"}, nil)
		r.ClientsStopped = true
	}
	if used != nil {
		k.UsedBytes = used
		r.RetainedVolumes = []labrunner.RetainedSmokeVolume{k.retained(v)}
	} else {
		f.lacks("retained-inventory", unknown.Error())
	}
	return f.note("retained-inventory", v.Owner, k, nil)
}

// withdrawn looks again that an earlier unmount left no view of the export.
func (t *Transport) withdrawn(ctx context.Context, v labrunner.SmokeVolume, m made, f findings) error {
	views, err := t.views(ctx, "views-after", v, m)
	if err == nil {
		err = views.gone()
	}
	if err == nil {
		err = t.unmounted(ctx, v)
	}
	return f.note("normal-unpublish", v.Guest+" views after", views, err)
}

// name is one line of namesBody.
type name struct {
	Path string `json:"path"` // below the export's root
	Dir  bool   `json:"dir"`
	Size int64  `json:"size"`
}

// names lists the mounted root and holds it to the records of the steps.
func (t *Transport) names(ctx context.Context, v labrunner.SmokeVolume, commands commandEnds) ([]name, error) {
	steps, err := stepsOf(t.req)
	if err != nil {
		return nil, err
	}
	out, err := t.script(ctx, Guest, script{name: "names", body: namesBody, args: []string{v.GuestMount}})
	if err != nil {
		return nil, err
	}
	list, err := readNames(out)
	if err != nil {
		return list, err
	}
	return list, unexpected(list, steps, func(step string) bool {
		end, ok := commands[step+".probe"]
		return ok && did(end)
	})
}

func readNames(out string) ([]name, error) {
	list := []name{}
	for line := range strings.Lines(out) {
		part := strings.SplitN(strings.TrimSuffix(line, "\n"), ",", 3)
		if len(part) != 3 || !strings.HasPrefix(part[2], "./") {
			return list, refused("not a line of the list of names: %.200q", line)
		}
		size, err := strconv.ParseInt(part[1], 10, 64)
		dir := part[0] == "directory"
		if err != nil || !dir && part[0] != "regular file" && part[0] != "regular empty file" {
			return list, refused("neither a directory nor a plain file: %.200q", line)
		}
		list = append(list, name{part[2][2:], dir, size})
	}
	return list, nil
}

// stepsOf reads the records that the steps of the request's volume left, by directory.
func stepsOf(req labrunner.SmokeRequest) (map[string]operation, error) {
	entries, err := os.ReadDir(req.Plan.StateDir)
	if err != nil {
		return nil, refused("records of the steps: %w", err)
	}
	steps := map[string]operation{}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "smoke-operation."+req.Volume+".") {
			continue
		}
		var o operation
		if err := labrunner.ReadJSON(filepath.Join(req.Plan.StateDir, e.Name()), &o); err != nil {
			return nil, refused("record of a step: %w", err)
		}
		if _, twice := steps[o.Directory]; twice || o.PlanHash != req.PlanHash || o.Volume != req.Volume || o.Directory == "" || e.Name() != "smoke-operation."+req.Volume+"."+o.Step+".json" {
			return nil, refused("%s is not the one record of a step of this plan and volume", e.Name())
		}
		steps[o.Directory] = o
	}
	return steps, nil
}

// unexpected says which names no step can have left, and what a whole step should have left
// and did not, or nothing. whole reports whether a step's probe ended with 0.
func unexpected(list []name, steps map[string]operation, whole func(step string) bool) error {
	var why []string
	seen := map[string]name{}
	for _, n := range list {
		seen[n.Path] = n
		dir, inside, below := strings.Cut(n.Path, "/")
		o, ok := steps[dir]
		if !ok || !below && !n.Dir || below && !o.mayLeave(inside, n.Dir, whole(o.Step)) {
			why = append(why, "foreign: "+n.Path)
		}
	}
	for _, dir := range slices.Sorted(maps.Keys(steps)) {
		o := steps[dir]
		if !whole(o.Step) {
			continue
		}
		for _, file := range o.Unpredicted {
			if _, ok := seen[dir+"/"+file]; !ok {
				why = append(why, "missing: "+dir+"/"+file)
			}
		}
		for _, file := range o.Files {
			if n, ok := seen[dir+"/"+file.Name]; !ok || n.Size != int64(file.Size) {
				why = append(why, fmt.Sprintf("missing or not of %d bytes: %s/%s", file.Size, dir, file.Name))
			}
		}
	}
	if len(why) != 0 {
		return refused("%d names are not as the records of the steps say: %.700q", len(why), why)
	}
	return nil
}

// mayLeave reports whether the step can have left this name in its directory. Only a step
// that was cut or failed leaves one of only_if_cut.
func (o operation) mayLeave(file string, dir, whole bool) bool {
	if !dir && (slices.Contains(o.Unpredicted, file) || slices.ContainsFunc(o.Files, func(f writtenFile) bool { return f.Name == file })) {
		return true
	}
	return !whole && dir == (file == cutDirectory) && slices.ContainsFunc(o.OnlyIfCut, func(pattern string) bool {
		ok, err := path.Match(pattern, file)
		return ok && err == nil
	})
}
