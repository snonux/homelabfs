package smokeadapter

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// The scripts of L10 on the owner.
const (
	// $1 configuration, $2 PID file, $3 PID. The daemon ends by itself after SIGTERM and is
	// never killed.
	stopBody = `[ "$(cat "$2")" = "$3" ] || no recorded PID; [ "$(ps -ww -o command= -p "$3")" = "` + serveCommand + `" ] || no such daemon; kill -TERM "$3" || no signal; ` +
		`i=0; while kill -0 "$3" 2>/dev/null || [ -e "$2" ]; do [ $i -lt 15 ] || no end after 15 s; i=$((i+1)); sleep 1; done`
	// $1 the daemon's log, $2 how many bytes it may have. It prints the log's SHA-256, the
	// log and a line break.
	logBody = `[ -f "$1" ] || no log; [ $(($(wc -c <"$1"))) -le "$2" ] || no log that is small enough to copy; sha256 -q "$1" || no digest; cat "$1" || no copy; echo`

	// removeBody looks at everything first and removes only if nothing is in doubt.
	removeBody = lookBody + `; cd "$r" || no run directory; find "$2" -xdev -delete; [ -e "$2" ] && no complete removal; ` +
		`cd "$c" || no control root; find "$5" -xdev -delete; [ -e "$5" ] && no complete removal of the control directory; rmdir "$r" 2>/dev/null; :`

	// $1 run, $2 volume, $3 and $4 SHA-256 of its mark and configuration, $5 control
	// directory's name, $6 the volume's UUID. In this order: the directories are no links and
	// the login user's; the volume is the recorded one; no process has its configuration or
	// its lock; nothing is mounted at, in or from the two places; they hold what create and
	// its daemon make, and in them are only the user's own files with one name each, and
	// directories.
	lookBody = `LC_ALL=C; export LC_ALL; r=` + labrunner.SmokeHostRoot + `/$1; c=` + labrunner.SmokeControlRoot + `; ` +
		`for d in "$r" "$r/$2" "$r/$2/volume" "$c" "$c/$5"; do [ -L "$d" ] && no directory but a link: "$d"; [ -d "$d" ] && [ -O "$d" ] || no own directory "$d"; done; ` +
		`[ -e "$c/$5.pid" ] && no stopped daemon; cd "$r/$2" || no volume directory; ` +
		`[ "$(sha256 -q run.json)" = "$3" ] || no recorded mark; [ "$(sha256 -q config.json)" = "$4" ] || no recorded configuration; ` +
		`p=$(ps -axww -o command=) && [ "$p" ] || no process table; case "$p" in *"$r/$2/config.json"*) no end of all processes with this configuration;; esac; ` +
		`lockf -k -n -s -t 0 volume/volume.json true || no free volume, its lock is taken; ` +
		`t=$(mount -p) && [ "$t" ] || no mount table; for d in "$r" "$c/$5"; do d=$(cd "$d" && pwd -P); case "$t" in *"$d"*) no place without mounts: "$d";; esac; done; ` +
		`[ "$(printf "%s " $(ls -A))" = "config.json daemon.log run.json volume " ] || no exact contents of the host directory; ` +
		`[ "$(printf "%s " $(ls -A volume))" = "reservations source volume.json workspaces " ] || no exact contents of the volume; ` +
		`[ "$(printf "%s " $(ls -A "$c/$5"))" = "admin-$6.audit.jsonl node.json " ] || no exact contents of the control directory; ` +
		`x=$(find . "$c/$5" -xdev -not -type f -not -type d -o -type f -links +1 -o -not -user "$(id -un)" 2>&1); [ -z "$x" ] || { echo "$x" | head -n 5 >&2; no plain files of its own alone; }`
)

// maxLog is how much of a daemon's log L10 copies, within maxOutput, and maxLogEnd how
// much of it the receipt shows.
const maxLog, maxLogEnd = 240 << 10, 2000

// removeVolume stops the daemon, copies its log, looks once more that the volume is the
// run's and that nothing is mounted at its place in the guest, and removes it.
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
	copied, err := t.keepLog(ctx, v)
	if err := f.note(check, v.Owner+" daemon log", copied, err); err != nil || f.open(check) {
		return err
	}
	if err := t.unmounted(ctx, v); err != nil {
		return f.note(check, v.Guest, nil, err)
	}
	name := control[len(labrunner.SmokeControlRoot)+1:]
	_, err = t.script(ctx, Host, script{name: "remove", body: removeBody, args: []string{t.req.Plan.RunID, v.ID, m.MarkSHA256, m.ConfigSHA256, name, m.VolumeID}, effects: true})
	if err != nil {
		return f.note(check, v.Owner, nil, err)
	}
	r.VolumeDeleted = true
	return f.note(check, v.Owner, m, nil)
}

// keptLog says where the copy of a daemon's log is and how it ends.
type keptLog struct {
	File   string `json:"file"` // in the plan's evidence directory
	SHA256 string `json:"sha256"`
	Bytes  int    `json:"bytes"`
	End    string `json:"end"`
}

// keepLog copies the whole log of the stopped daemon into the plan's evidence directory. A
// log that is not copied whole is not removed.
func (t *Transport) keepLog(ctx context.Context, v labrunner.SmokeVolume) (keptLog, error) {
	out, err := t.script(ctx, Host, script{name: "log", body: logBody, args: []string{v.HostDir + "/daemon.log", strconv.Itoa(maxLog)}})
	if err != nil {
		return keptLog{}, err
	}
	digest, text, _ := strings.Cut(out, "\n")
	text, whole := strings.CutSuffix(text, "\n")
	if !whole || digest != sum([]byte(text)) {
		return keptLog{}, refused("the daemon's log did not arrive whole: %d bytes, SHA-256 %.80q", len(text), digest)
	}
	k := keptLog{File: "smoke-daemon." + v.ID + ".log", SHA256: digest, Bytes: len(text), End: strings.ToValidUTF8(text[max(0, len(text)-maxLogEnd):], "")}
	if err := writeNew(filepath.Join(t.req.Plan.EvidenceDir, k.File), text); err != nil {
		return k, refused("copy of the daemon's log: %w", err)
	}
	return k, nil
}

// writeNew writes and syncs a file that must not be there yet, and its name.
func writeNew(path, text string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(text)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	return dir.Sync()
}
