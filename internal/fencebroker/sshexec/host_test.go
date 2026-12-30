package sshexec

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The FreeBSD tools the helper calls, over plain files under $FAKE. vms/NAME
// holds the end of the vm list row, "exit" is bhyve's exit status once it
// ended. Every state-changing vm call is logged. Linux and FreeBSD both run them:
// where one lacks a tool or /proc, the stub takes what the other has.
var stubs = map[string]string{
	"vm": `case $1 in
list) echo 'NAME DATASTORE LOADER CPU MEMORY VNC AUTO STATE'
	for f in "$FAKE"/vms/*; do echo "${f##*/} $(cat "$f")"; done
	[ ! -e "$FAKE/vm-fails" ] ;;
stop) echo "vm $*" >>"$FAKE/calls"
	[ ! -e "$FAKE/stop-fails" ] || exit 1
	[ ! -e "$FAKE/hang" ] || exit 0
	[ -e "$FAKE/keep-context" ] || rm -f "$FAKE/vmm/$2"
	echo 'hfslab bhyveload 2 2G - No Stopped' >"$FAKE/vms/$2"
	cat "$FAKE/exit-status" >"$FAKE/exit.new"; mv "$FAKE/exit.new" "$FAKE/exit" ;;
*) echo "vm $*" >>"$FAKE/calls" ;;
esac`,
	"ps": `case "$*" in
'-ax -ww -o pid= -o args=') echo '    1 /sbin/init'
	# The helper's own processes name the guest too; bhyve's helpers do not.
	echo "   70 doas -n /bin/sh ${0%/bin/ps}/root/bin/hfs-fence-host stop aa hfs-test0 rocky"
	echo ' 6449 bhyve: system.pwd (bhyve)'
	[ -e "$FAKE/exit" ] || echo ' 4242 bhyve: hfs-test0 (bhyve)'
	cat "$FAKE/processes"
	[ ! -e "$FAKE/ps-fails" ] ;;
'-ww -p 4242 -o lstart=') [ -e "$FAKE/exit" ] || cat "$FAKE/lstart" ;;
*wchan=) [ ! -e "$FAKE/reuse-pid" ] || echo 'Tue Dec 22 10:11:13 2026' >"$FAKE/lstart"
	echo 'kqread ' ;;
*args=) if [ -e /proc/self/cmdline ]; then args=$(tr '\0' ' ' <"/proc/$3/cmdline"); else args="$(/bin/ps -ww -p "$3" -o args=) "; fi
	case $args in
	' ') exit 1 ;;
	*'/pwait -v 4242 ') echo 'pwait -v 4242' ;;
	?*) echo 'sleep 60' ;;
	*) exit 1 ;;
	esac ;;
*) exit 1 ;;
esac`,
	"pwait": `while [ -d "$FAKE" ] && [ ! -e "$FAKE/exit" ]; do sleep 0.02; done
case $(cat "$FAKE/exit") in
killed) echo "$2: killed by signal 9." ;;
*) echo "$2: exited with status $(cat "$FAKE/exit")." ;;
esac`,
	// FreeBSD's regex refuses a repetition count over 255 (DUPMAX), seen on
	// f3 as "grep: invalid repetition count(s)" with status 2.
	"grep": `for a; do case $a in *'{'*)
	printf '%s\n' "$a" | awk '{ while (match($0, /[{][0-9,]+[}]/)) {
		k = split(substr($0, RSTART + 1, RLENGTH - 2), n, ",")
		for (i = 1; i <= k; i++) if (n[i] + 0 > 255) exit 1
		$0 = substr($0, RSTART + RLENGTH) } }' || { echo 'grep: invalid repetition count(s)' >&2; exit 2; } ;;
esac; done
exec /usr/bin/grep "$@"`,
	"ls":       `[ ! -e "$FAKE/ls-fails" ] || exit 1; exec /bin/ls "$@"`,
	"daemon":   `shift; "$@" </dev/null >/dev/null 2>&1 &`,
	"lockf":    `[ "$1 $2 $3" = '-kn -t 2' ] || exit 64; [ -e "$4" ] || exit 69; [ ! -x /usr/bin/lockf ] || exec /usr/bin/lockf "$@"; shift 3; exec flock -o -w 2 "$@"`,
	"stat":     `case $2 in %u) if grep -Fqx -- "$3" "$FAKE/foreign"; then echo 1001; else cat "$FAKE/uid"; fi ;; %u:%Op) echo 0:40700 ;; %i) echo 77 ;; *) exit 1 ;; esac`,
	"sha256":   `[ ! -x /sbin/sha256 ] || exec /sbin/sha256 -q "$2"; sha256sum "$2" | cut -d' ' -f1`,
	"sysrc":    `sed -n "s/^$4=\"\(.*\)\"/\1/p" "$2"`,
	"sysctl":   `cat "$FAKE/boot"`,
	"procstat": `printf 'PID COMM OSREL PATH\n%s bhyve 1500000 %s\n' "$2" "$(cat "$FAKE/binary")"`,
	"zfs":      `echo 9001; echo 8001`,
	"sync":     `while [ -e "$FAKE/hold-sync" ]; do sleep 0.05; done; [ ! -e "$FAKE/slow-sync" ] || sleep 0.3`,
}

const (
	vmUUID      = "11111111-2222-4333-8444-555555555550"
	nodeUUID    = "21111111-2222-4333-8444-555555555550"
	clusterUUID = "31111111-2222-4333-8444-555555555550"
	incarnation = "41111111-2222-4333-8444-555555555550"
	launchUUID  = "51111111-2222-4333-8444-555555555550"
	runningRow  = "hfslab bhyveload 2 2G - No Running (4242)"
	stoppedRow  = "hfslab bhyveload 2 2G - No Stopped"
)

// host is a simulated f3 that runs the real helper under /bin/sh. Only the
// fixed locations at the top of the script are rewritten.
type host struct {
	t      *testing.T
	dir    string
	script string
	client *Client
	// tamper, if set, sees and may change every reply on its way back.
	tamper func(command, reply string) string
}

func newHost(t *testing.T) *host {
	t.Helper()
	h := &host{t: t, dir: t.TempDir()}
	for _, d := range []string{"bin", "vms", "vmm", "root/bin", "root/launch", "root/permits", "lab/hfs-test0", "zroot/bhyve"} {
		if err := os.MkdirAll(filepath.Join(h.dir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range stubs {
		h.put("bin/"+name, "#!/bin/sh\n"+body+"\n")
		if err := os.Chmod(filepath.Join(h.dir, "bin", name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	h.install("none")
	for name, text := range map[string]string{
		"root/lock": "", "calls": "", "foreign": "", "processes": "", "uid": "0\n", "boot": "0123456789abcdef", "binary": "/usr/sbin/bhyve",
		"lstart": "Tue Dec 22  10:11:12 2026\n", "exit-status": "1", "vmm/hfs-test0": "",
		"vms/hfs-test0": runningRow, "vms/rocky": "default uefi 4 12G - No Stopped",
		"lab/hfs-test0/hfs-test0.conf": "uuid=\"" + vmUUID + "\"\nmemory=\"2G\"\n" + h.closing(),
		"lab/hfs-test0/disk0.img":      "", "lab/hfs-test0/disk1.img": "",
	} {
		h.put(name, text)
	}
	// End a supervisor still waiting before the directory goes away. Two looks:
	// a process that is just starting its program shows no environment.
	t.Cleanup(func() {
		h.put("exit", "9")
		_ = os.Remove(filepath.Join(h.dir, "hold-sync")) // of a test that failed before
		deadline := time.Now().Add(20 * time.Second)
		for quiet := 0; quiet < 2; time.Sleep(10 * time.Millisecond) {
			if quiet++; h.processes() != 0 {
				quiet = 0
			}
			if time.Now().After(deadline) {
				t.Error("the supervisor did not end")
				return
			}
		}
	})
	return h
}

// closing is what the operator adds to a guest's configuration.
func (h *host) closing() string {
	return "on_restart=\"shutdown\"\nbhyve_options=\"-k " + h.dir + "/root/permits/permit-hfs-test0\"\n"
}

// processes counts the host's processes that still run, by their environment.
// The supervisor is detached, so nothing else leads to it.
func (h *host) processes() int {
	n := 0
	if _, err := os.Stat("/proc/self/environ"); err != nil { // FreeBSD: ps shows the environment
		out, err := exec.Command("/bin/ps", "axwwe", "-o", "command=").Output()
		if err != nil {
			h.t.Errorf("ps: %v", err)
		}
		for line := range strings.Lines(string(out)) {
			if strings.Contains(" "+strings.TrimSpace(line)+" ", " FAKE="+h.dir+" ") {
				n++
			}
		}
		return n
	}
	environs, _ := filepath.Glob("/proc/[0-9]*/environ")
	for _, name := range environs {
		if b, err := os.ReadFile(name); err == nil && strings.Contains("\x00"+string(b), "\x00FAKE="+h.dir+"\x00") {
			n++
		}
	}
	return n
}

// A supervisor that is slow to end is gone before its directory is removed.
func TestCleanupWaitsForTheSupervisor(t *testing.T) {
	t.Parallel()
	var h *host
	t.Run("host", func(t *testing.T) {
		h = newHost(t)
		h.armed()
		if h.processes() == 0 {
			t.Fatal("the supervisor is not found")
		}
		h.put("slow-sync", "")
	})
	if n := h.processes(); n != 0 {
		t.Fatalf("%d processes left", n)
	}
}

// install writes the helper with the test's locations and launch guard.
func (h *host) install(guard string) {
	h.t.Helper()
	// Whatever is committed: launchguard's paths_test.go holds that value.
	src := regexp.MustCompile(`(?m)^GUARD=(none|[0-9a-f]{64})$`).ReplaceAllString(string(hostHelper), "GUARD=@")
	for from, to := range map[string]string{
		"PATH=/sbin:/bin:/usr/sbin:/usr/bin:/usr/local/sbin:/usr/local/bin\n": "PATH=" + h.dir + "/bin:/usr/bin:/bin\n",
		"ROOT=/var/db/homelabfs-fence\n":                                      "ROOT=" + h.dir + "/root\n",
		"LAB=/zroot/bhyve/homelabfs-lab\n":                                    "LAB=" + h.dir + "/lab\n",
		"VMM=/dev/vmm\n":                                                      "VMM=" + h.dir + "/vmm\n",
		"GUARD=@\n":                                                           "GUARD=" + guard + "\n",
		"for d in / /var /var/db ":                                            "for d in / ",
		"for d in /zroot /zroot/bhyve ":                                       "for d in " + h.dir + "/zroot " + h.dir + "/zroot/bhyve ",
	} {
		if strings.Count(src, from) != 1 {
			h.t.Fatalf("helper line %q not found once", from)
		}
		src = strings.Replace(src, from, to, 1)
	}
	h.script = filepath.Join(h.dir, "root/bin/hfs-fence-host")
	h.put("root/bin/hfs-fence-host", src)
	sum := sha256.Sum256([]byte(src))
	h.client = &Client{run: h, helper: hex.EncodeToString(sum[:])}
}

func (h *host) put(name, text string) {
	h.t.Helper()
	writeProgram(h.t, filepath.Join(h.dir, name), text, 0o600)
}

// writeProgram writes a file that is run later. No child of another test may be
// forked while it is open for writing: that child would hold it open, and running
// it then fails with "text file busy".
func writeProgram(t *testing.T, path, text string, mode os.FileMode) {
	t.Helper()
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
}

func (h *host) get(name string) string {
	h.t.Helper()
	b, err := os.ReadFile(filepath.Join(h.dir, name))
	if err != nil {
		h.t.Fatal(err)
	}
	return string(b)
}

func (h *host) remove(name string) {
	h.t.Helper()
	if err := os.Remove(filepath.Join(h.dir, name)); err != nil {
		h.t.Fatal(err)
	}
}

// overLocal is set in the child of TestTheHostTestsHoldLocally: every call then
// goes through the local runner instead of a stand-in for ssh.
var overLocal = os.Getenv("HFS_FENCE_LOCAL") != ""

// here is the broker's own way to the simulated host's helper.
func (h *host) here() localHelper {
	return localHelper{path: h.script, digest: h.client.helper, env: []string{"FAKE=" + h.dir}}
}

// Run is the forced command: the client's line is the one argument.
func (h *host) Run(ctx context.Context, command string) ([]byte, error) {
	if overLocal {
		out, err := h.here().Run(ctx, command)
		if err == nil && h.tamper != nil {
			out = []byte(h.tamper(command, string(out)))
		}
		return out, err
	}
	cmd := exec.CommandContext(ctx, "/bin/sh", h.script, command)
	cmd.Env = []string{"FAKE=" + h.dir}
	var diag strings.Builder
	cmd.Stderr = &diag
	out, err := cmd.Output()
	if err != nil {
		return out, fmt.Errorf("%w: %s", err, diag.String())
	}
	if h.tamper != nil {
		out = []byte(h.tamper(command, string(out)))
	}
	return out, nil
}

func testConfig() Config {
	return Config{SSH: SSH{Address: "f3", User: "fence", IdentityFile: "/k/id", KnownHosts: "/k/hosts"}, Cluster: clusterUUID,
		ClientsEnclosed: true, Guests: []Binding{{Name: "hfs-test0", Node: nodeUUID, Incarnation: incarnation, Launch: launchUUID}}}
}

var hostKey = strings.Repeat("ab", 32)

func (h *host) enrol() Enrolment {
	h.t.Helper()
	e, err := Preflight(h.t.Context(), h.client, testConfig(), hostKey)
	if err != nil {
		h.t.Fatalf("Preflight: %v", err)
	}
	return e
}

func (h *host) armed() Guest {
	h.t.Helper()
	g := h.enrol().Guests[0]
	if err := h.client.arm(h.t.Context(), rpc, g); err != nil {
		h.t.Fatalf("arm: %v", err)
	}
	return g
}

const rpc = 10 * time.Second

var request = sha256.Sum256([]byte("request"))

// settled observes until the supervisor's exit record is there.
func (h *host) settled(g Guest) (observation, error) {
	h.t.Helper()
	for range 100 {
		if _, err := os.Stat(filepath.Join(h.dir, "root/launch", strings.ReplaceAll(g.Launch, "-", ""), "exit")); err == nil {
			return h.client.observe(h.t.Context(), rpc, g)
		}
		time.Sleep(20 * time.Millisecond)
	}
	h.t.Fatal("no exit record")
	return observation{}, nil
}

func (h *host) wantNoStop() {
	h.t.Helper()
	if c := h.get("calls"); c != "" {
		h.t.Fatalf("host was changed: %q", c)
	}
}

func TestHelperStopsAndProvesTheExactLaunch(t *testing.T) {
	t.Parallel()
	h := newHost(t)
	g := h.armed()
	o, err := h.client.observe(t.Context(), rpc, g)
	if err != nil || !o.Continuous || o.Exited || o.NoDomain || o.NoReplacement {
		t.Fatalf("running guest: %+v %v", o, err)
	}
	if err := h.client.arm(t.Context(), rpc, g); err != nil {
		t.Fatalf("arm after a lost reply: %v", err)
	}
	if err := h.client.stop(t.Context(), rpc, g, request, 1); err != nil {
		t.Fatal(err)
	}
	if o, err = h.settled(g); err != nil || !o.positive() || o.Stopped.IsZero() {
		t.Fatalf("stopped guest: %+v %v", o, err)
	}
	if got := h.get("calls"); got != "vm stop hfs-test0\n" {
		t.Fatalf("calls %q", got)
	}
}

// Nothing but the four verbs on the three guests reaches the host, whatever
// the SSH command line says.
func TestHelperRefusesForeignTargetsAndCommands(t *testing.T) {
	t.Parallel()
	h := newHost(t)
	g := h.armed()
	tok := strings.Repeat("a", 32)
	rest := " " + strings.Join(g.identity(), " ") + " " + strings.Repeat("b", 64) + " 1"
	h.put("vms/hfs-test3", runningRow)
	for _, line := range []string{
		"", "stop", "inspect " + tok + " hfs-test0" + strings.Repeat(" ", 500), "poweroff " + tok + " hfs-test0", "--locked stop " + tok + " hfs-test0" + rest, "--watch " + tok,
		"stop " + tok + " rocky" + rest, "stop " + tok + " f3" + rest, "stop " + tok + " freebsd" + rest,
		"stop " + tok + " iom1" + rest, "stop " + tok + " hfs-test3" + rest, "stop " + tok + " hfs-test" + rest,
		"stop " + tok + " HFS-TEST0" + rest, "stop " + tok + " hfs-test0" + rest + " extra",
		"stop " + tok + " hfs-test0;reboot" + rest, "stop " + tok + " $(reboot)" + rest,
		"inspect " + tok + " rocky", "inspect " + tok + " hfs-test0\nvm stop rocky", "inspect " + tok + " *",
		"stop " + tok + " hfs-test0" + strings.TrimSuffix(rest, "1") + "4",
	} {
		if out, err := h.Run(t.Context(), line); err == nil {
			t.Errorf("%q accepted: %s", line, out)
		}
	}
	// Characters are refused before the line is split or anything else runs.
	for _, c := range []string{";", "$(reboot)", "*", "\n", "\t", "\r", "/", "\"", "=", "é"} {
		if _, err := h.Run(t.Context(), "inspect "+tok+" hfs-test0"+c); err == nil || !strings.Contains(err.Error(), "command characters") {
			t.Errorf("%q: %v", c, err)
		}
	}
	// The name itself is refused, not only what differs behind it.
	for _, name := range []string{"rocky", "f3", "freebsd", "iom1", "hfs-test3"} {
		if _, err := h.Run(t.Context(), "stop "+tok+" "+name+rest); err == nil || !strings.Contains(err.Error(), "target is not a lab guest") {
			t.Errorf("%s: %v", name, err)
		}
	}
	h.wantNoStop()
}

func TestStopRefusesAnyChangedIdentity(t *testing.T) {
	for name, change := range map[string]func(*host, *Guest){
		"pid reused":            func(h *host, _ *Guest) { h.put("lstart", "Tue Dec 22 10:11:13 2026\n") },
		"other pid":             func(h *host, _ *Guest) { h.put("vms/hfs-test0", "hfslab bhyveload 2 2G - No Running (4343)") },
		"other datastore":       func(h *host, _ *Guest) { h.put("vms/hfs-test0", "default bhyveload 2 2G - No Running (4242)") },
		"locked":                func(h *host, _ *Guest) { h.put("vms/hfs-test0", "hfslab bhyveload 2 2G - No Locked (f2)") },
		"config":                func(h *host, _ *Guest) { h.put("lab/hfs-test0/hfs-test0.conf", "uuid=\""+vmUUID+"\"\nmemory=\"4G\"\n") },
		"host boot":             func(h *host, _ *Guest) { h.put("boot", "fedcba9876543210") },
		"not bhyve":             func(h *host, _ *Guest) { h.put("binary", "/bin/sh") },
		"no context":            func(h *host, _ *Guest) { h.remove("vmm/hfs-test0") },
		"not root-owned":        func(h *host, _ *Guest) { h.put("uid", "1001") },
		"supervisor lost":       func(h *host, g *Guest) { h.killSupervisor(*g) },
		"launch never armed":    func(_ *host, g *Guest) { g.Launch = "61111111-2222-4333-8444-555555555550" },
		"armed under other pid": func(_ *host, g *Guest) { g.PID = "4343" },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHost(t)
			g := h.armed()
			change(h, &g)
			if err := h.client.stop(t.Context(), rpc, g, request, 1); err == nil {
				t.Fatal("stop accepted")
			}
			h.wantNoStop()
		})
	}
}

func (h *host) killSupervisor(g Guest) {
	h.t.Helper()
	pid := strings.TrimSpace(h.get("root/launch/" + strings.ReplaceAll(g.Launch, "-", "") + "/armed"))
	if out, err := exec.Command("kill", "-9", pid).CombinedOutput(); err != nil {
		h.t.Fatalf("kill %s: %v %s", pid, err, out)
	}
	time.Sleep(50 * time.Millisecond)
}

func TestStopAttemptIsSignalledOnce(t *testing.T) {
	t.Parallel()
	h := newHost(t)
	h.put("hang", "")
	g := h.armed()
	if err := h.client.stop(t.Context(), rpc, g, request, 1); err != nil {
		t.Fatal(err)
	}
	if err := h.client.stop(t.Context(), rpc, g, request, 1); err == nil {
		t.Fatal("repeated attempt accepted")
	}
	if err := h.client.stop(t.Context(), rpc, g, request, 2); err != nil {
		t.Fatal(err)
	}
	if got := h.get("calls"); got != strings.Repeat("vm stop hfs-test0\n", 2) {
		t.Fatalf("calls %q", got)
	}
}

// A second launch identity for one process, or arming a process that is not
// the enrolled one, is refused.
func TestArmRefusesSecondIdentityAndLostSupervision(t *testing.T) {
	t.Parallel()
	h := newHost(t)
	g := h.armed()
	other := g
	other.Launch = "61111111-2222-4333-8444-555555555550"
	if err := h.client.arm(t.Context(), rpc, other); err == nil {
		t.Fatal("second launch identity accepted")
	}
	h.killSupervisor(g)
	if err := h.client.arm(t.Context(), rpc, g); err == nil {
		t.Fatal("lost supervision was renewed under the same launch")
	}
}

// After a real power-off, every remaining ambiguity keeps the observation
// from being positive.
func TestObserveIsNotPositiveWhenAmbiguous(t *testing.T) {
	stopped := func(h *host, g Guest) {
		h.t.Helper()
		if err := h.client.stop(h.t.Context(), rpc, g, request, 1); err != nil {
			h.t.Fatal(err)
		}
		if _, err := h.settled(g); err != nil {
			h.t.Fatal(err)
		}
	}
	for name, change := range map[string]func(*host, Guest){
		"signalled but hung": func(h *host, g Guest) {
			h.put("hang", "")
			if err := h.client.stop(h.t.Context(), rpc, g, request, 1); err != nil {
				h.t.Fatal(err)
			}
		},
		"supervisor lost before the exit": func(h *host, g Guest) {
			h.killSupervisor(g)
			h.put("exit", "1")
			h.remove("vmm/hfs-test0")
			h.put("vms/hfs-test0", stoppedRow)
		},
		"vmm context remains": func(h *host, g Guest) { stopped(h, g); h.put("vmm/hfs-test0", "") },
		"replacement in vm list": func(h *host, g Guest) {
			stopped(h, g)
			h.put("vms/hfs-test0", "hfslab bhyveload 2 2G - No Running (5000)")
		},
		"replacement process": func(h *host, g Guest) { stopped(h, g); h.put("processes", " 5000 bhyve: hfs-test0 (bhyve)\n") },
		"descriptor process":  func(h *host, g Guest) { stopped(h, g); h.put("processes", " 5000 4: hfs-test0 (4)\n") },
		"vm-bhyve still loops": func(h *host, g Guest) {
			stopped(h, g)
			h.put("processes", " 5000 /bin/sh /usr/local/sbin/vm _run hfs-test0\n")
		},
		"VM missing from list": func(h *host, g Guest) { stopped(h, g); h.remove("vms/hfs-test0") },
		"host rebooted":        func(h *host, g Guest) { stopped(h, g); h.put("boot", "fedcba9876543210") },
		"reboot exit": func(h *host, g Guest) {
			h.put("exit-status", "0")
			if err := h.client.stop(h.t.Context(), rpc, g, request, 1); err != nil {
				h.t.Fatal(err)
			}
			if _, err := h.settled(g); err == nil {
				h.t.Fatal("reboot accepted as a stop")
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHost(t)
			g := h.armed()
			change(h, g)
			if o, err := h.client.observe(t.Context(), rpc, g); err == nil && o.positive() {
				t.Fatalf("positive: %+v", o)
			}
		})
	}
}

func TestPreflightRefusesUnfitHosts(t *testing.T) {
	conf := func(uuid, memory string) string { return "uuid=\"" + uuid + "\"\nmemory=\"" + memory + "\"\n" }
	for name, change := range map[string]func(*host, *Config){
		"rocky runs":           func(h *host, _ *Config) { h.put("vms/rocky", "default uefi 4 12G - No Running (70196)") },
		"rocky not listed":     func(h *host, _ *Config) { h.remove("vms/rocky") },
		"guest stopped":        func(h *host, _ *Config) { h.put("vms/hfs-test0", stoppedRow) },
		"guest locked":         func(h *host, _ *Config) { h.put("vms/hfs-test0", "hfslab bhyveload 2 2G - No Locked (f2)") },
		"autostart":            func(h *host, _ *Config) { h.put("vms/hfs-test0", "hfslab bhyveload 2 2G - Yes [1] Running (4242)") },
		"datastore":            func(h *host, _ *Config) { h.put("vms/hfs-test0", "default bhyveload 2 2G - No Running (4242)") },
		"memory":               func(h *host, _ *Config) { h.put("lab/hfs-test0/hfs-test0.conf", conf(vmUUID, "12G")) },
		"rocky's UUID":         func(h *host, _ *Config) { h.put("lab/hfs-test0/hfs-test0.conf", conf(rockyVM, "2G")) },
		"no VM UUID":           func(h *host, _ *Config) { h.put("lab/hfs-test0/hfs-test0.conf", "memory=\"2G\"\n") },
		"no boot id":           func(h *host, _ *Config) { h.put("boot", "") },
		"no process start":     func(h *host, _ *Config) { h.put("lstart", "") },
		"no incarnation":       func(_ *host, c *Config) { c.Guests[0].Incarnation = "" },
		"no node":              func(_ *host, c *Config) { c.Guests[0].Node = "" },
		"shared launch":        func(_ *host, c *Config) { c.Guests[0].Launch = c.Guests[0].Incarnation },
		"clients not enclosed": func(_ *host, c *Config) { c.ClientsEnclosed = false },
		"target rocky":         func(_ *host, c *Config) { c.Guests[0].Name = "rocky" },
		"target f3":            func(_ *host, c *Config) { c.Guests[0].Name = "f3" },
		"no guests":            func(_ *host, c *Config) { c.Guests = nil },
		"guest twice":          func(_ *host, c *Config) { c.Guests = append(c.Guests, c.Guests[0]) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHost(t)
			cfg := testConfig()
			change(h, &cfg)
			if e, err := Preflight(t.Context(), h.client, cfg, hostKey); err == nil {
				t.Fatalf("enrolled: %+v", e)
			}
			h.wantNoStop()
		})
	}
}

func TestPreflightIsReadOnlyAndRoundTrips(t *testing.T) {
	t.Parallel()
	h := newHost(t)
	e := h.enrol()
	raw, err := e.Encode()
	if err != nil {
		t.Fatal(err)
	}
	back, err := DecodeEnrolment(raw)
	if err != nil || fmt.Sprint(back) != fmt.Sprint(e) {
		t.Fatalf("round trip: %v", err)
	}
	if e.Guests[0].LaunchGuard != noGuard || e.Guests[0].Start != "Tue_Dec_22_10:11:12_2026" || e.Guests[0].Datasets[0] != 8001 || len(e.Guests[0].Disks) != 2 {
		t.Fatalf("enrolment %+v", e)
	}
	if entries, _ := os.ReadDir(filepath.Join(h.dir, "root/launch")); len(entries) != 0 {
		t.Fatal("preflight armed a launch")
	}
	h.wantNoStop()
}

// otherVM lists every way a running Rocky or zq3 launch can show itself.
var otherVM = map[string]func(*host){
	"rocky in vm list":    func(h *host) { h.put("vms/rocky", "default uefi 4 12G - No Running (6387)") },
	"rocky locked":        func(h *host) { h.put("vms/rocky", "default uefi 4 12G - No Locked (f2)") },
	"rocky process":       func(h *host) { h.put("processes", " 6449 bhyve: system.pwd (bhyve)\n 6387 bhyve: rocky (bhyve)\n") },
	"rocky by descriptor": func(h *host) { h.put("processes", " 6387 4: rocky (4)\n") },
	"rocky context":       func(h *host) { h.put("vmm/rocky", "") },
	"zq3 process":         func(h *host) { h.put("processes", " 5100 4: hfs-zq3-r2 (4)\n") },
	"zq3 bhyve process":   func(h *host) { h.put("processes", " 5100 bhyve: hfs-zq3-r2 (bhyve)\n") },
	"zq3 context":         func(h *host) { h.put("vmm/hfs-zq3-r2", "") },
}

// The guests never run beside Rocky: neither enrolment, arming nor a stop
// goes ahead while anything shows it, whatever vm list says.
func TestRockyInAnyFormRefusesEveryStep(t *testing.T) {
	for name, change := range otherVM {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHost(t)
			unarmed := h.enrol().Guests[0]
			change(h)
			if _, err := Preflight(t.Context(), h.client, testConfig(), hostKey); err == nil {
				t.Error("enrolled")
			}
			if err := h.client.arm(t.Context(), rpc, unarmed); err == nil {
				t.Error("armed")
			}
			h = newHost(t)
			g := h.armed()
			change(h)
			if err := h.client.stop(t.Context(), rpc, g, request, 1); err == nil {
				t.Error("stop accepted")
			}
			h.wantNoStop()
		})
	}
}

// Another process of that name hides neither the domain nor a replacement.
func TestReplacementByDescriptorIsBothDomainAndReplacement(t *testing.T) {
	t.Parallel()
	h := newHost(t)
	g := h.armed()
	if err := h.client.stop(t.Context(), rpc, g, request, 1); err != nil {
		t.Fatal(err)
	}
	if o, err := h.settled(g); err != nil || !o.positive() {
		t.Fatalf("control: %+v %v", o, err)
	}
	h.put("processes", " 5000 4: hfs-test0 (4)\n")
	if o, err := h.client.observe(t.Context(), rpc, g); err != nil || o.NoDomain || o.NoReplacement {
		t.Fatalf("%+v %v", o, err)
	}
}

// The pid is reused between the first identity check and the moment pwait
// waits: the waiter then watches another process.
func TestArmRechecksIdentityOnceWaiting(t *testing.T) {
	t.Parallel()
	h := newHost(t)
	g := h.enrol().Guests[0]
	h.put("reuse-pid", "")
	if err := h.client.arm(t.Context(), rpc, g); err == nil {
		t.Fatal("reused pid armed")
	}
}

// The recorded waiter pid now belongs to an unrelated live process.
func TestUnrelatedProcessIsNotSupervision(t *testing.T) {
	t.Parallel()
	h := newHost(t)
	g := h.armed()
	h.killSupervisor(g)
	h.put("root/launch/"+strings.ReplaceAll(g.Launch, "-", "")+"/armed", fmt.Sprintln(os.Getpid()))
	if err := h.client.stop(t.Context(), rpc, g, request, 1); err == nil {
		t.Fatal("stop accepted")
	}
	if o, err := h.client.observe(t.Context(), rpc, g); err != nil || o.Continuous {
		t.Fatalf("%+v %v", o, err)
	}
	h.wantNoStop()
}

// A bhyve killed by a signal leaves no exit status, so no exit record.
func TestKilledBhyveIsNotAPowerOff(t *testing.T) {
	t.Parallel()
	h := newHost(t)
	h.put("exit-status", "killed")
	g := h.armed()
	if err := h.client.stop(t.Context(), rpc, g, request, 1); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond) // far longer than a normal exit record takes
	if _, err := os.Stat(filepath.Join(h.dir, "root/launch", strings.ReplaceAll(g.Launch, "-", ""), "exit")); !os.IsNotExist(err) {
		t.Fatalf("exit record: %v", err)
	}
	if o, err := h.client.observe(t.Context(), rpc, g); err != nil || o.Exited || o.Continuous {
		t.Fatalf("%+v %v", o, err)
	}
}

// After a proven stop, a tool that fails is no answer, even when what it
// printed before failing looks clean.
func TestFailedToolIsNotAnEmptyHost(t *testing.T) {
	for _, tool := range []string{"ps", "vm", "ls"} {
		t.Run(tool, func(t *testing.T) {
			t.Parallel()
			h := newHost(t)
			g := h.armed()
			if err := h.client.stop(t.Context(), rpc, g, request, 1); err != nil {
				t.Fatal(err)
			}
			if o, err := h.settled(g); err != nil || !o.positive() {
				t.Fatalf("control: %+v %v", o, err)
			}
			h.put(tool+"-fails", "")
			if o, err := h.client.observe(t.Context(), rpc, g); err == nil {
				t.Fatalf("answered %+v", o)
			}
		})
	}
}

func TestHelperRefusesSymlinks(t *testing.T) {
	for path, want := range map[string]string{
		"zroot": "not a real directory", "zroot/bhyve": "not a real directory",
		"root/launch": "not a real directory", "root/lock": "not a regular file",
		"lab/hfs-test0": "not a real directory", "lab/hfs-test0/hfs-test0.conf": "not a regular file", "lab/hfs-test0/disk1.img": "not a regular file",
	} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			h := newHost(t)
			full := filepath.Join(h.dir, path)
			if err := os.Rename(full, full+".real"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(full+".real", full); err != nil {
				t.Fatal(err)
			}
			if _, err := h.client.inspect(t.Context(), "hfs-test0"); err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("err %v", err)
			}
		})
	}
}

// Whoever owns a directory above the configuration or the disks can replace
// them, so each one must be root's: at enrolment and again before a stop.
func TestHelperRefusesForeignDirectoryOwners(t *testing.T) {
	for _, path := range []string{"zroot", "zroot/bhyve", "lab", "lab/hfs-test0", "lab/hfs-test0/hfs-test0.conf"} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			h := newHost(t)
			g := h.armed()
			full := filepath.Join(h.dir, path)
			h.put("foreign", full+"\n")
			want := full + " is not root-owned"
			if _, err := h.client.inspect(t.Context(), "hfs-test0"); err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("inspect: %v", err)
			}
			if err := h.client.stop(t.Context(), rpc, g, request, 1); err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("stop: %v", err)
			}
			h.wantNoStop()
		})
	}
}

// While another process holds the inhibition lock, no verb runs.
func TestHelperWaitsForTheLockAndGivesUp(t *testing.T) {
	t.Parallel()
	h := newHost(t)
	f, err := os.Open(filepath.Join(h.dir, "root/lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	if _, err := h.client.inspect(t.Context(), "hfs-test0"); err == nil {
		t.Fatal("inspect ran without the lock")
	}
}
