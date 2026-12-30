package smokeadapter

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// The scripts of L10 on the owner.
const (
	// $1 configuration, $2 PID file, $3 PID. The daemon ends by itself after SIGTERM and is
	// never killed.
	stopBody  = stopBegin + serveCommand + stopEnd
	stopBegin = `[ "$(cat "$2")" = "$3" ] || no recorded PID; [ "$(ps -ww -o command= -p "$3")" = "`
	stopEnd   = `" ] || no such daemon; kill -TERM "$3" || no signal; ` +
		`i=0; while kill -0 "$3" 2>/dev/null || [ -e "$2" ]; do [ $i -lt 15 ] || no end after 15 s; i=$((i+1)); sleep 1; done`
	// $1 the daemon's log, $2 how many bytes it may have. It prints the log's SHA-256, the
	// log and a line break.
	logBody = `[ -f "$1" ] || no log; [ $(($(wc -c <"$1"))) -le "$2" ] || no log that is small enough to copy; sha256 -q "$1" || no digest; cat "$1" || no copy; echo`

	// keepFlags finds what has a flag that keeps it from being removed.
	keepFlags = `-flags +schg,sappnd,sunlnk,uchg,uappnd,uunlnk`
)

// keptPlace is what a node has of a volume when its daemon has ended, and with that what may be
// removed: root has the control directories, and lock is the file or directory below which the
// daemon runs. own are directories that must be the login user's, beside those that every volume
// has. The rest are the names in the host, volume and control directories; those in maybe can
// be missing in the control directory.
type keptPlace struct {
	root, lock            string
	own                   []string
	host, volume, control []string
	maybe                 []string
}

// onOneNode is a volume without replicas.
var onOneNode = keptPlace{
	root: labrunner.SmokeControlRoot, lock: `$h/volume/volume.json`, own: []string{`$h/volume`},
	host: []string{"config.json", "daemon.log"}, volume: []string{"reservations", "source", "volume.json", "workspaces"},
	control: []string{"admin-$6.audit.jsonl", "node.json"},
}

var removeBody = onOneNode.removeBody("remove")

// removeBody looks at everything first and removes only if nothing is in doubt.
//
// $1 run, $2 volume, $3 and $4 SHA-256 of its mark and configuration, $5 control
// directory's name, $6 the volume's UUID, $7 SHA-256 of the daemon's log.
//
// The adapter sends it once. If it was cut off or something could not go, a person can
// call it again with the same arguments, and it ends what it began. Its first change is a
// rename of the mark, $m; that file goes last, so while anything is left, the volume says
// whose it is and that its removal has begun. Then the look takes what is not there for
// removed. It asks everything else as before. All names go by find in the shell's own
// directory, which it leaves only in a subshell, for the control directory, so a link that
// comes into the volume's place meanwhile leads nowhere. name is the script's.
func (k keptPlace) removeBody(name string) string {
	ends := `if [ "$b" = 2 ]; then [ -e "$h" ] && { rmdir "$h" || no complete removal of the host directory; }; rmdir "$r" 2>/dev/null; echo "$0 ` + name + ` done"; exit 0; fi; `
	return k.lookBody(ends) + `; look "$@"; [ "$(pwd -P)" = "$(cd "$h" && pwd -P)" ] || no volume directory in its place; [ "$b" ] || mv run.json $m || no mark of the removal; ` +
		`( cd "$c" && [ -e "$5" ] && find "$5" -xdev -delete ); [ -e "$c/$5" ] && no complete removal of the control directory; ` +
		`[ "$(sha256 -q $m)" = "$3" ] || no mark of the removal; find . -xdev -mindepth 1 -not -path ./$m -delete; ` +
		`[ "$(find . -mindepth 1 -maxdepth 1 -not -name $m 2>&1)" ] && no complete removal; find $m -delete; ` +
		`cd "$r" || no run directory; rmdir "$2" || no complete removal of the host directory; rmdir "$r" 2>/dev/null; :`
}

// lookBody sets $r, $h, $c for the run's and the volume's directory and the control root,
// and $b if a removal has begun: 1 if the mark says so, 2 if only the empty directories are
// left or not even they; begun says what then to do. In this order: $5 is the name that
// labrunner.SmokeControlDir gives this run and volume, because after a removal has begun
// nothing in that directory may be left to tell whose it is; no process has the volume's
// configuration, and the volume's lock is taken, which the shell keeps until it ends; look;
// the slow part, which reads every name: each place is on one device, so that a mount is
// seen also if the host's table has an old path of it, and in them are only directories
// and the user's own files with one name each and no flag that forbids to remove them. ZFS
// sets the archive flag on every file, so it is not among the flags.
func (k keptPlace) lookBody(begun string) string {
	return `LC_ALL=C; export LC_ALL; [ "$(printf %s "$1/$2" | sha256 -q | cut -c 1-12)" = "$5" ] || no control directory of this run and volume: "$5"; r=` + labrunner.SmokeHostRoot + `/$1; h=$r/$2; c=` + k.root + `; m=run.json.removing; b=; ` +
		`if [ -e "$h/$m" ]; then b=1; elif [ -e "$c/$5" ] || [ "$(find "$h" -mindepth 1 -maxdepth 1 2>/dev/null)" ]; then :; else b=2; fi; ` +
		`procs() { p=$(ps -axww -o command=) && [ "$p" ] || no process table; case "$p" in *"$h/config.json"*) no end of all processes with this configuration;; esac; }; ` +
		k.lookFunction() + `; procs; ` +
		`if [ -e "` + k.lock + `" ]; then exec 9<"` + k.lock + `"; lockf -s -t 0 9 || no free volume, its lock is taken by a daemon or by an earlier removal that still runs; fi; ` +
		`look "$@"; ` + begun +
		`cd "$h" || no volume directory; q=; [ -e "$c/$5" ] && q=1; ` +
		`[ $({ stat -f %d "$r"; find . -xdev -exec stat -f %d "{}" +; } | sort -u | wc -l) -eq 1 ] || no place without mounts: "$h"; ` +
		`[ "$q" ] && { [ $({ stat -f %d "$c"; find "$c/$5" -xdev -exec stat -f %d "{}" +; } | sort -u | wc -l) -eq 1 ] || no place without mounts: "$c/$5"; }; ` +
		`x=$(find . ${q:+"$c/$5"} -xdev -not -type f -not -type d -o -type f -links +1 -o -not -user "$(id -un)" -o ` + keepFlags + ` 2>&1); [ -z "$x" ] || { echo "$x" | head -n 5 >&2; no plain files of its own alone; }`
}

// lookFunction defines look, which gets the script's arguments, the quick part, which removeBody calls again just before the
// first change: the directories are no links, the login user's and free of flags; no
// daemon(8) and no process; the volume is the recorded one and its log the copied one;
// nothing is mounted at, in or from the two places; they hold exactly what create and its
// daemon make or, if the removal has begun, nothing else.
func (k keptPlace) lookFunction() string {
	// names is for the shell, others for find: everything but the names.
	names := func(in string, names []string) (out string) {
		for _, n := range names {
			out += " " + quoted(in+n)
		}
		return out
	}
	others := func(names ...string) (out string) {
		for _, n := range names {
			out += ` -not -name ` + quoted(n)
		}
		return out
	}
	host := append(slices.Clone(k.host), "run.json", "${b:+$m}")
	exactVolume := ""
	if k.volume != nil {
		host = append(host, "volume")
		exactVolume = `[ -e "$h/volume" ] && [ "$(find "$h/volume" -mindepth 1 -maxdepth 1` + others(k.volume...) + ` 2>&1)" ] && no exact contents of the volume; `
	}
	return `look() { ` +
		`for d in "$r" "$h"` + names("", k.own) + ` "$c" "$c/$5"; do [ -L "$d" ] && no directory but a link: "$d"; [ -e "$d" ] || [ -z "$b" ] || continue; [ -d "$d" ] && [ -O "$d" ] || no own directory "$d"; done; ` +
		`for d in "$r" "$c"; do [ -e "$d" ] && [ "$(find "$d" -maxdepth 0 ` + keepFlags + ` 2>&1)" ] && no directory without flags: "$d"; done; ` +
		`[ -e "$c/$5.pid" ] && no stopped daemon; ` +
		`if [ "$b" = 1 ]; then [ -e "$h/run.json" ] && no single mark; [ "$(sha256 -q "$h/$m")" = "$3" ] || no recorded mark; fi; ` +
		`[ "$b" ] || [ "$(sha256 -q "$h/run.json")" = "$3" ] || no recorded mark; ` +
		`[ -z "$b" ] || [ -e "$h/config.json" ] && { [ "$(sha256 -q "$h/config.json")" = "$4" ] || no recorded configuration; }; ` +
		`[ -z "$b" ] || [ -e "$h/daemon.log" ] && { [ "$(sha256 -q "$h/daemon.log")" = "$7" ] || no copied log; }; procs; ` +
		`t=$(mount -p) && [ "$t" ] || no mount table; for d in "$r" "$c/$5"; do [ -e "$d" ] || continue; d=$(cd "$d" && pwd -P); case "$t" in *"$d"*) no place without mounts: "$d";; esac; done; ` +
		`[ "$b" ] || for d in` + names("", k.host) + names("volume/", k.volume) + `; do [ -e "$h/$d" ] || no exact contents of the host directory: no "$d"; done; ` +
		`[ "$b" ] || for d in` + names("", k.control) + `; do [ -e "$c/$5/$d" ] || no exact contents of the control directory: no "$d"; done; ` +
		`[ -e "$h" ] && [ "$(find "$h" -mindepth 1 -maxdepth 1` + others(host...) + ` 2>&1)" ] && no exact contents of the host directory; ` + exactVolume +
		`[ -e "$c/$5" ] && [ "$(find "$c/$5" -mindepth 1 -maxdepth 1` + others(slices.Concat(k.control, k.maybe)...) + ` 2>&1)" ] && no exact contents of the control directory; :; }`
}

// quoted is a word of the shell in which variables count.
func quoted(name string) string {
	if strings.Contains(name, "$") {
		return `"` + name + `"`
	}
	return name
}

// maxLog is how much of a daemon's log L10 copies, within maxOutput, and maxLogEnd how
// much of it the receipt shows.
const maxLog, maxLogEnd = 240 << 10, 2000

// removeVolume stops the daemon, copies its log, looks once more that the volume is the
// run's and that nothing is mounted at its place in the guest, and removes it.
func (t *Transport) removeVolume(ctx context.Context, v labrunner.SmokeVolume, m made, f findings, r *labrunner.SmokeReceipt) error {
	const check = "volume-deleted"
	control, config := v.ControlDir(t.req.Plan.RunID), v.HostDir+"/config.json"
	_, err := t.script(ctx, Host, script{name: "stop", body: stopBody, args: []string{config, pidFile(control), strconv.Itoa(m.DaemonPID)}, effects: true})
	if err != nil {
		return f.note(check, v.Owner, nil, err)
	}
	if err := t.sameVolume(ctx, v, m); err != nil {
		return f.note(check, v.Owner, nil, err)
	}
	copied, err := t.keepLog(ctx, v, Host, "smoke-daemon."+v.ID+".log")
	if err := f.note(check, v.Owner+" daemon log", copied, err); err != nil || f.open(check) {
		return err
	}
	if err := t.unmounted(ctx, v); err != nil {
		return f.note(check, v.Guest, nil, err)
	}
	name := control[len(labrunner.SmokeControlRoot)+1:]
	_, err = t.script(ctx, Host, script{name: "remove", body: removeBody, args: []string{t.req.Plan.RunID, v.ID, m.MarkSHA256, m.ConfigSHA256, name, m.VolumeID, copied.SHA256}, effects: true})
	if err != nil {
		return f.note(check, v.Owner, nil, err)
	}
	r.VolumeDeleted = true
	return f.note(check, v.Owner, m, nil)
}

// sameVolume asks the volume's directory, with the daemon stopped, whether it holds the
// recorded volume.
func (t *Transport) sameVolume(ctx context.Context, v labrunner.SmokeVolume, m made) error {
	return t.sameNode(ctx, v, Host, m.VolumeID, m.NodeID)
}

func (t *Transport) sameNode(ctx context.Context, v labrunner.SmokeVolume, on Machine, volumeID, nodeID string) error {
	out, err := t.read(ctx, on, "inspect", daemonBinary+" inspect --config "+v.HostDir+"/config.json")
	if err != nil {
		return err
	}
	volume, verr := identity(out, "volume_id")
	node, nerr := identity(out, "node_id")
	if verr != nil || nerr != nil || volume != volumeID || node != nodeID {
		return refused("the directory holds another volume: %.300q", out)
	}
	return nil
}

// keptLog says where the copy of a daemon's log is and how it ends.
type keptLog struct {
	File   string `json:"file"` // in the plan's evidence directory
	SHA256 string `json:"sha256"`
	Bytes  int    `json:"bytes"`
	End    string `json:"end"`
}

// keepLog copies the whole log of the stopped daemon on a machine to file in the plan's evidence
// directory. A log that is not copied whole is not removed.
func (t *Transport) keepLog(ctx context.Context, v labrunner.SmokeVolume, on Machine, file string) (keptLog, error) {
	out, err := t.script(ctx, on, script{name: "log", body: logBody, args: []string{v.HostDir + "/daemon.log", strconv.Itoa(maxLog)}})
	if err != nil {
		return keptLog{}, err
	}
	digest, text, _ := strings.Cut(out, "\n")
	text, whole := strings.CutSuffix(text, "\n")
	if !whole || digest != sum([]byte(text)) {
		return keptLog{}, refused("the daemon's log did not arrive whole: %d bytes, SHA-256 %.80q", len(text), digest)
	}
	k := keptLog{File: file, SHA256: digest, Bytes: len(text), End: strings.ToValidUTF8(text[max(0, len(text)-maxLogEnd):], "")}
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
