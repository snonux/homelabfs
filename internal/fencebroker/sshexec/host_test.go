package sshexec

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The FreeBSD tools the helper calls, over plain files under $FAKE. vms/NAME
// holds the end of the vm list row, "exit" is bhyve's exit status once it
// ended. Every state-changing vm call is logged.
var stubs = map[string]string{
	"vm": `case $1 in
list) echo 'NAME DATASTORE LOADER CPU MEMORY VNC AUTO STATE'
	for f in "$FAKE"/vms/*; do echo "${f##*/} $(cat "$f")"; done ;;
stop) echo "vm $*" >>"$FAKE/calls"
	[ ! -e "$FAKE/stop-fails" ] || exit 1
	[ ! -e "$FAKE/hang" ] || exit 0
	rm -f "$FAKE/vmm/$2"; echo 'hfslab bhyveload 2 2G - No Stopped' >"$FAKE/vms/$2"
	cat "$FAKE/exit-status" >"$FAKE/exit.new"; mv "$FAKE/exit.new" "$FAKE/exit" ;;
*) echo "vm $*" >>"$FAKE/calls" ;;
esac`,
	"ps": `case "$*" in
'-ax -ww -o pid= -o args=') echo '    1 /sbin/init'
	[ -e "$FAKE/exit" ] || echo ' 4242 bhyve: hfs-test0'
	cat "$FAKE/processes" ;;
'-ww -p 4242 -o lstart=') [ -e "$FAKE/exit" ] || cat "$FAKE/lstart" ;;
*wchan=) echo 'kqread ' ;;
*args=) kill -0 "$3" 2>/dev/null && echo 'pwait -v 4242' ;;
*) exit 1 ;;
esac`,
	"pwait": `while [ -d "$FAKE" ] && [ ! -e "$FAKE/exit" ]; do sleep 0.02; done
echo "$2: exited with status $(cat "$FAKE/exit")."`,
	"daemon":   `shift; "$@" </dev/null >/dev/null 2>&1 &`,
	"lockf":    `[ "$1 $2 $3" = '-kn -t 2' ] || exit 64; [ -e "$4" ] || exit 69; shift 3; exec flock -o -w 2 "$@"`,
	"stat":     `case $2 in %u) cat "$FAKE/uid" ;; %u:%Op) echo 0:40700 ;; %i) echo 77 ;; *) exit 1 ;; esac`,
	"sha256":   `sha256sum "$2" | cut -d' ' -f1`,
	"sysrc":    `sed -n "s/^$4=\"\(.*\)\"/\1/p" "$2"`,
	"sysctl":   `cat "$FAKE/boot"`,
	"procstat": `printf 'PID COMM OSREL PATH\n%s bhyve 1500000 %s\n' "$2" "$(cat "$FAKE/binary")"`,
	"zfs":      `echo 9001; echo 8001`,
	"sync":     `:`,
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
}

func newHost(t *testing.T) *host {
	t.Helper()
	h := &host{t: t, dir: t.TempDir()}
	for _, d := range []string{"bin", "vms", "vmm", "root/bin", "root/launch", "lab/hfs-test0"} {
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
	src := string(hostHelper)
	for from, to := range map[string]string{
		"PATH=/sbin:/bin:/usr/sbin:/usr/bin:/usr/local/sbin:/usr/local/bin\n": "PATH=" + h.dir + "/bin:/usr/bin:/bin\n",
		"ROOT=/var/db/homelabfs-fence\n":                                      "ROOT=" + h.dir + "/root\n",
		"LAB=/zroot/bhyve/homelabfs-lab\n":                                    "LAB=" + h.dir + "/lab\n",
		"VMM=/dev/vmm\n":                                                      "VMM=" + h.dir + "/vmm\n",
		"for d in / /var /var/db ":                                            "for d in / ",
	} {
		if strings.Count(src, from) != 1 {
			t.Fatalf("helper line %q not found once", from)
		}
		src = strings.Replace(src, from, to, 1)
	}
	h.script = filepath.Join(h.dir, "root/bin/hfs-fence-host")
	h.put("root/bin/hfs-fence-host", src)
	sum := sha256.Sum256([]byte(src))
	for name, text := range map[string]string{
		"root/lock": "", "calls": "", "processes": "", "uid": "0\n", "boot": "0123456789abcdef", "binary": "/usr/sbin/bhyve",
		"lstart": "Tue Dec 22  10:11:12 2026\n", "exit-status": "1", "vmm/hfs-test0": "",
		"vms/hfs-test0": runningRow, "vms/rocky": "default uefi 4 12G - No Stopped",
		"lab/hfs-test0/hfs-test0.conf": "uuid=\"" + vmUUID + "\"\nmemory=\"2G\"\n",
		"lab/hfs-test0/disk0.img":      "", "lab/hfs-test0/disk1.img": "",
	} {
		h.put(name, text)
	}
	h.client = &Client{run: h, helper: hex.EncodeToString(sum[:])}
	// End a supervisor still waiting before the directory goes away.
	t.Cleanup(func() { h.put("exit", "9"); time.Sleep(60 * time.Millisecond) })
	return h
}

func (h *host) put(name, text string) {
	h.t.Helper()
	if err := os.WriteFile(filepath.Join(h.dir, name), []byte(text), 0o600); err != nil {
		h.t.Fatal(err)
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

// Run is the forced command: the client's line is the one argument.
func (h *host) Run(ctx context.Context, command string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "/bin/sh", h.script, command)
	cmd.Env = []string{"FAKE=" + h.dir}
	var diag strings.Builder
	cmd.Stderr = &diag
	out, err := cmd.Output()
	if err != nil {
		return out, fmt.Errorf("%w: %s", err, diag.String())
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
		"", "stop", "poweroff " + tok + " hfs-test0", "--locked stop " + tok + " hfs-test0" + rest, "--watch " + tok,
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
		"replacement process": func(h *host, g Guest) { stopped(h, g); h.put("processes", " 5000 bhyve: hfs-test0\n") },
		"descriptor process":  func(h *host, g Guest) { stopped(h, g); h.put("processes", " 5000 4: hfs-test0\n") },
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
	if e.LaunchGuard != noGuard || e.Guests[0].Start != "Tue_Dec_22_10:11:12_2026" || e.Guests[0].Datasets[0] != 8001 || len(e.Guests[0].Disks) != 2 {
		t.Fatalf("enrolment %+v", e)
	}
	if entries, _ := os.ReadDir(filepath.Join(h.dir, "root/launch")); len(entries) != 0 {
		t.Fatal("preflight armed a launch")
	}
	h.wantNoStop()
}
