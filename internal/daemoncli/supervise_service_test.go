//go:build linux

package daemoncli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The service files of docs/spec/CSI-supervisor.md. Nothing installs them.
const (
	unitFile = "../../deploy/nfs-supervise/homelabfs-supervise.service"
	rcFile   = "../../deploy/nfs-supervise/homelabfs_supervise"
)

// longestStop is what an accepted stop may take: the look at the records, SIGTERM,
// SIGQUIT and SIGKILL, the second look, the end of the refusing host API, the log and the
// last word in the textfile.
func longestStop() time.Duration {
	return 3*superviseCheck + 2*superviseGrace + 4*time.Second
}

// unitKeys reads "Key=value" lines by section.
func unitKeys(t *testing.T) map[string][]string {
	t.Helper()
	keys, section := map[string][]string{}, ""
	for line := range strings.SplitSeq(string(get(t, unitFile)), "\n") {
		switch {
		case line == "" || line[0] == '#':
		case line[0] == '[':
			section = strings.Trim(line, "[]")
		default:
			k, v, ok := strings.Cut(line, "=")
			if !ok {
				t.Fatalf("line %q", line)
			}
			keys[section+"."+k] = append(keys[section+"."+k], v)
		}
	}
	return keys
}

// TestSuperviseUnit: what the unit must say so that systemd never ends the daemon, kills
// nothing after a refused stop, starts nothing again, and has no log reader.
func TestSuperviseUnit(t *testing.T) {
	keys := unitKeys(t)
	for key, want := range map[string]string{
		"Service.KillMode": "process", "Service.SendSIGKILL": "no", "Service.KillSignal": "SIGTERM", "Service.Restart": "no",
		"Service.OOMPolicy": "continue", "Service.OOMScoreAdjust": "-900", "Service.Type": "exec", "Service.ExecReload": "/bin/kill -HUP $MAINPID", "Unit.RefuseManualStop": "yes",
	} {
		if !slices.Equal(keys[key], []string{want}) {
			t.Errorf("%s = %q, want %q", key, keys[key], want)
		}
	}
	for _, key := range []string{"Service.StandardOutput", "Service.StandardError"} {
		if v := keys[key]; len(v) != 1 || !strings.HasPrefix(v[0], "append:/") {
			t.Errorf("%s = %q: only a file has no reader that could die", key, v)
		}
	}
	for _, key := range []string{"Service.WatchdogSec", "Service.RuntimeMaxSec", "Service.ExecStop", "Service.ExecStopPost", "Unit.BindsTo", "Unit.PartOf", "Unit.Requires", "Unit.Requisite", "Unit.RequiresMountsFor", "Service.TimeoutSec", "Service.TimeoutStartSec"} {
		if v := keys[key]; v != nil {
			t.Errorf("%s = %q would end the supervisor or the daemon", key, v)
		}
	}
	if after := strings.Join(keys["Unit.After"], " "); !strings.Contains(after, "network-online.target") || !strings.Contains(after, "local-fs.target") {
		t.Errorf("After = %q", after)
	}
	seconds, err := strconv.Atoi(strings.Join(keys["Service.TimeoutStopSec"], ","))
	if err != nil || time.Duration(seconds)*time.Second < longestStop() {
		t.Errorf("TimeoutStopSec %d (%v), a stop may take %s", seconds, err, longestStop())
	}
	start := strings.Join(keys["Service.ExecStart"], ",")
	if !strings.Contains(start, " nfs-supervise --config /") || !strings.HasSuffix(start, " --disposable-validation") {
		t.Errorf("ExecStart = %q", start)
	}

	analyze, err := exec.LookPath("systemd-analyze")
	if err != nil {
		t.Skip("no systemd-analyze")
	}
	copied := filepath.Join(t.TempDir(), filepath.Base(unitFile))
	put(t, copied, []byte(strings.Replace(string(get(t, unitFile)), "ExecStart="+strings.Fields(start)[0], "ExecStart=/bin/true", 1)))
	if out, err := exec.Command(analyze, "verify", "--man=no", copied).CombinedOutput(); err != nil || strings.Contains(string(out), filepath.Base(unitFile)) {
		t.Errorf("systemd-analyze verify: %v\n%s", err, out)
	}
}

// rcSubr does what the script needs of FreeBSD's rc.subr: it finds the process of the PID
// file, runs the script's own commands, and sends SIGHUP for reload.
const rcSubr = `
load_rc_config() { . "$RC_CONF"; }
warn() { echo "$0: WARNING: $*" >&2; }
err() { shift; echo "$0: ERROR: $*" >&2; exit 1; }
check_pidfile() {
	read -r _pid 2>/dev/null <"$1" || return 0
	kill -0 "$_pid" 2>/dev/null && echo "$_pid"
}
run_rc_command() {
	eval _on=\$$rcvar
	[ "$_on" = YES ] || { echo "$name is not enabled"; return 1; }
	rc_pid=$(check_pidfile "$pidfile" "$command")
	eval _cmd=\$${1}_cmd
	if [ -n "$_cmd" ]; then
		$_cmd
	elif [ "$1" = reload ] && [ "$extra_commands" = reload ]; then
		kill -HUP "$rc_pid"
	else
		echo "unknown command $1"; return 1
	fi
}
`

// rcDaemon does what the script needs of daemon(8) -f -p: a session of its own, the PID
// file of the command while it runs, and no output.
const rcDaemon = `#!/bin/sh
[ "$1 $2" = "-f -p" ] || { echo "unexpected: $*" >&2; exit 64; }
file=$3
shift 3
setsid sh -c 'file=$1; shift; echo $$ >"$file.daemon"; "$@" & echo $! >"$file"; wait; rm "$file"' daemon "$file" "$@" </dev/null >/dev/null 2>&1 &
`

// rcScript is the rc.d file with stubs in the place of FreeBSD's parts.
type rcScript struct {
	t         *testing.T
	r         *csiRig
	path, pid string
	log, args string
	env       []string
}

func newRCScript(t *testing.T, r *csiRig, conf string, env ...string) *rcScript {
	t.Helper()
	dir := t.TempDir()
	in := func(name string) string { return filepath.Join(dir, name) }
	x := &rcScript{t: t, r: r, path: in("homelabfs_supervise"), pid: in("pid"), log: in("log"), args: in("args")}
	text := string(get(t, rcFile))
	for old, new := range map[string]string{"/etc/rc.subr": in("rc.subr"), "/usr/sbin/daemon": in("daemon"), "/usr/bin/protect": in("protect")} {
		if strings.Count(text, old) != 1 {
			t.Fatalf("%s: %d times in the script", old, strings.Count(text, old))
		}
		text = strings.Replace(text, old, new, 1)
	}
	put(t, in("rc.subr"), []byte(rcSubr))
	put(t, in("rc.conf"), []byte(strings.Join([]string{"homelabfs_supervise_enable=YES", "homelabfs_supervise_binary=" + in("homelabfs"), "homelabfs_supervise_config=" + r.config,
		"homelabfs_supervise_log=" + x.log, "homelabfs_supervise_pidfile=" + x.pid, conf}, "\n")))
	for name, body := range map[string]string{x.path: text, in("daemon"): rcDaemon, in("protect"): "#!/bin/sh\necho \"$*\" >" + in("protected") + "\n", in("homelabfs"): "#!/bin/sh\necho \"$*\" >" + x.args + "\nexec " + os.Args[0] + " '-test.run=^TestSuperviseHelper$'\n"} {
		if err := os.WriteFile(name, []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	x.env = append(append(os.Environ(), "RC_CONF="+in("rc.conf"), roleEnv+"=supervise", childEnv+"=fake", configEnv+"="+r.config), env...)
	t.Cleanup(func() {
		for _, line := range regexp.MustCompile(`"pid":(\d+)`).FindAllStringSubmatch(string(x.read(x.log)), -1) {
			pid, _ := strconv.Atoi(line[1])
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
		if pid := x.supervisor(); pid > 1 {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
		if t.Failed() {
			t.Logf("log:\n%s", x.read(x.log))
		}
	})
	return x
}

func (x *rcScript) read(name string) []byte { raw, _ := os.ReadFile(name); return raw }

func (x *rcScript) supervisor() int {
	pid, _ := strconv.Atoi(strings.TrimSpace(string(x.read(x.pid))))
	return pid
}

func (x *rcScript) run(command string, ok bool, text string) {
	x.t.Helper()
	cmd := exec.Command("sh", x.path, command)
	cmd.Env = x.env
	out, err := cmd.CombinedOutput()
	if (err == nil) != ok || !strings.Contains(string(out), text) {
		x.t.Fatalf("%s: %v, want success %v and %q:\n%s", command, err, ok, text, out)
	}
}

// serving waits until the n-th daemon serves, and returns the PID of the last one.
func (x *rcScript) serving(n int) int {
	x.t.Helper()
	want := regexp.MustCompile(`"supervisor":"serving".*"pid":(\d+)`)
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if all := want.FindAllSubmatch(x.read(x.log), -1); len(all) >= n {
			pid, _ := strconv.Atoi(string(all[len(all)-1][1]))
			return pid
		}
		if time.Now().After(deadline) {
			x.t.Fatalf("%d daemons never served", n)
		}
	}
}

// TestSuperviseRC runs the rc.d file with the real supervisor.
func TestSuperviseRC(t *testing.T) {
	x := newRCScript(t, fakeRig(t, true), "")
	x.run("start", true, "Starting")
	first, pid := x.serving(1), x.supervisor()
	if got, want := strings.TrimSpace(string(x.read(x.args))), "nfs-supervise --config "+x.r.config+" --disposable-validation"; got != want {
		t.Fatalf("started with %q, want %q", got, want)
	}
	if got, want := string(x.read(filepath.Join(filepath.Dir(x.path), "protected"))), fmt.Sprintf("-p %d\n", pid); got != want {
		t.Errorf("protected %q, want %q: only the supervisor", got, want)
	}
	x.run("start", false, "already running")
	x.run("restart", false, "reload")
	begun := time.Now()
	x.run("stop", false, "stop is refused") // a stage is recorded
	if d := time.Since(begun); d > 30*time.Second {
		t.Errorf("a refused stop took %s: at a shutdown all other services wait for it", d)
	}
	alive(t, pid)
	alive(t, first)
	// daemon(8) is no reader: without it the supervisor and a new daemon still log.
	parent, err := strconv.Atoi(strings.TrimSpace(string(x.read(x.pid + ".daemon"))))
	if err != nil {
		t.Fatal(err)
	}
	kill(t, parent)
	x.run("reload", true, "")
	if again := x.serving(2); again == first {
		t.Fatal("reload did not restart the daemon")
	}
	if x.supervisor() != pid {
		t.Fatal("another supervisor")
	}
	alive(t, pid)
}

func TestSuperviseRCStop(t *testing.T) {
	x := newRCScript(t, fakeRig(t, false), "")
	x.run("stop", true, "not running")
	x.run("start", true, "Starting")
	daemon, pid := x.serving(1), x.supervisor()
	x.run("stop", true, "Stopped")
	for _, pid := range []int{pid, daemon} {
		if err := syscall.Kill(pid, 0); err == nil {
			t.Error("still there:", pid)
		}
	}

	dir := textfileDir(t)
	x = newRCScript(t, fakeRig(t, false), "homelabfs_supervise_textfile="+dir)
	x.run("start", true, "Starting")
	x.serving(1)
	if got := string(x.read(x.args)); !strings.HasSuffix(got, " --disposable-validation --textfile "+dir+"\n") {
		t.Errorf("started with %q", got)
	}
	x.run("stop", true, "Stopped")

	x = newRCScript(t, fakeRig(t, false), "homelabfs_supervise_config=/nonexistent")
	x.run("start", false, "/nonexistent")
	r := fakeRig(t, false)
	put(t, r.config, []byte("{"))
	x = newRCScript(t, r, "")
	put(t, x.log, []byte("kept\n"))
	x.run("start", false, "has ended")
	if log := string(x.read(x.log)); !strings.HasPrefix(log, "kept\n") || log == "kept\n" {
		t.Errorf("log %q", log)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(x.path), "protected")); !os.IsNotExist(err) {
		t.Error("protect was called for a supervisor that has ended: with an empty PID it says nothing:", err)
	}

	// The default bound fits, and so does the script's syntax for a strict sh.
	limit := regexp.MustCompile(`homelabfs_supervise_stop_timeout:=(\d+)`).FindSubmatch(get(t, rcFile))
	if limit == nil {
		t.Fatal("no stop timeout")
	}
	if n, _ := strconv.Atoi(string(limit[1])); time.Duration(n)*time.Second < longestStop() {
		t.Errorf("the script waits %d s, a stop may take %s", n, longestStop())
	}
	if !strings.Contains(string(get(t, rcFile)), "\n# KEYWORD: shutdown\n") {
		t.Error("a host shutdown would not stop it")
	}
	if text := string(get(t, rcFile)); strings.Contains(text, "KILL") || !strings.Contains(text, "homelabfs_supervise_enable:=NO") {
		t.Error("the script sends SIGKILL, or is on by default")
	}
}
