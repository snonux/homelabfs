package smokeadapter

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/labrunner"
	"git.buetow.org/homelabfs/internal/labrunner/treedigest"
)

// The commands of create and L10 run here for real, in one directory that stands for both
// machines: the fake ssh gives each line to sh, with the fixed paths moved below that
// directory. mount, umount, the mount table and a few FreeBSD programs are fakes, and
// so is the daemon, unless the test brings the real one.

// moved are the fixed paths and their places below the directory.
var moved = [][2]string{{"/var/db/homelabfs-smoke", "db"}, {"/var/run/homelabfs-smoke", "run"}, {"/var/db/hfs-smoke", "formed"}, {"/mnt/hfs-smoke", "mnt"},
	{"/usr/local/bin/homelabfs", "bin/homelabfs"}, {"/usr/sbin/daemon", "bin/daemon"}, {"/proc/[0-9]*/task/[0-9]*/mountinfo", "mountinfo*"}, {"/proc/fs/nfsfs/volumes", "nfsfs"}, {"/proc/self/mountinfo", "mountinfo"}}

const daemonEnv = "HFS_SMOKE_TEST_DAEMON"

func TestMain(m *testing.M) {
	if dir := os.Getenv(daemonEnv); dir != "" {
		fakeDaemon(dir, os.Args[1:])
		return
	}
	os.Exit(sideBySide(m))
}

// atOnce is how many tests and cases run side by side, whatever the number of processors:
// they wait for the scripts' sleeps for most of their time.
const atOnce = 12

// sideBySide gives all tests one agent, so that those with machines can be parallel, which
// t.Setenv forbids, and runs them. -parallel still decides if it is given.
func sideBySide(m *testing.M) int {
	flag.Parse()
	given := false
	flag.Visit(func(f *flag.Flag) { given = given || f.Name == "test.parallel" })
	dir, err := os.MkdirTemp("", "hfs-agent-")
	fail(err)
	defer func() { _ = os.RemoveAll(dir) }()
	agent, err := net.Listen("unix", filepath.Join(dir, "s"))
	fail(err)
	defer func() { _ = agent.Close() }()
	fail(os.Setenv("SSH_AUTH_SOCK", agent.Addr().String()))
	if !given {
		fail(flag.Set("test.parallel", strconv.Itoa(max(atOnce, runtime.GOMAXPROCS(0)))))
	}
	return m.Run()
}

// superblocks is an empty /proc/fs/nfsfs/volumes, and superblock the row of the mount in "line".
const (
	superblocks = "NV SERVER   PORT DEV          FSID                              FSC\n"
	superblock  = "v3 ac1ffe01 7d31 0:52         1:0                               no"
)

// Linux has no file flags: the sticky bit stands for the flags that keep a name.

// machines is a lab whose two machines do what they are told.
type machines struct {
	*lab
	dir string
	// peers are the nodes beside the owner that have a directory of their own, nodes/NAME (peer).
	peers []string
}

func (m *machines) path(parts ...string) string {
	return filepath.Join(append([]string{m.dir}, parts...)...)
}

// end stops the daemon whose PID is in the file. Many have ended long before, and their PIDs
// are used again: a process that does not name this lab's directory gets no signal.
func (m *machines) end(file string) {
	raw, err := os.ReadFile(m.path(file))
	pid, perr := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || perr != nil {
		return
	}
	line, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err == nil && strings.Contains(string(line), m.dir+"/") {
		_ = syscall.Kill(pid, syscall.SIGTERM)
	}
}

// The PID of an ended daemon may be that of another test's program.
func TestEndSparesAForeignProcess(t *testing.T) {
	t.Parallel()
	m := &machines{dir: t.TempDir()}
	other, own := exec.Command("sleep", "60"), exec.Command("tail", "-f", m.dir+"/own")
	m.file(t, "own", "")
	for name, c := range map[string]*exec.Cmd{"foreign": bystander(t, other), "mine": bystander(t, own)} {
		awaitCommandLine(t, c)
		m.file(t, name, strconv.Itoa(c.Process.Pid)+"\n")
		m.end(name)
	}
	if err := own.Wait(); err == nil || !strings.Contains(err.Error(), "terminated") {
		t.Errorf("its own: %v", err)
	}
	// A signal to it would have come before the one that was waited for, or right after.
	time.Sleep(100 * time.Millisecond)
	if state, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", other.Process.Pid)); err != nil || strings.Contains(string(state), ") Z") {
		t.Errorf("the foreign one ended: %s, %v", state, err)
	}
}

// awaitCommandLine waits until /proc has the arguments of c. Start returns while the kernel is
// still in the exec, and for a moment the command line is empty or that of this test: end then
// spares the test's own process too, and the wait for its end never ends.
func awaitCommandLine(t *testing.T, c *exec.Cmd) {
	t.Helper()
	want := strings.Join(c.Args, "\x00") + "\x00"
	var line []byte
	for range 1000 {
		if line, _ = os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", c.Process.Pid)); string(line) == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("the command line of %v is %q after 10 s", c.Args, line)
}

func (m *machines) file(t *testing.T, name, data string) {
	t.Helper()
	if err := os.WriteFile(m.path(name), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

// newMachines takes the file that is the daemon's program and what starts nfs-serve.
func newMachines(t *testing.T, l *lab, program, start string) *machines {
	t.Helper()
	dir, err := os.MkdirTemp("", "hfsm") // short, for the admin socket
	if err != nil {
		t.Fatal(err)
	}
	m := &machines{lab: l, dir: dir}
	m.adapter.health = func(context.Context, *Transport, labrunner.SmokeVolume) (any, error) { return "the test says so", nil }
	m.req.Plan.EvidenceDir = t.TempDir()
	t.Cleanup(func() {
		m.end("pid")
		for _, name := range m.peers {
			m.end("nodes/" + name + "/pid")
		}
		_ = os.RemoveAll(dir)
	})
	for _, d := range []string{"db", "bin"} { // the operator makes the first, a boot leaves no "run"
		if err := os.Mkdir(m.path(d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Link(program, m.path("bin/homelabfs")); err != nil {
		raw, err := os.ReadFile(program)
		if err == nil {
			err = writeProgram(m.path("bin/homelabfs"), string(raw))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(program)
	if err != nil {
		t.Fatal(err)
	}
	m.pin(t, "candidate", string(raw))
	m.authorize(t)
	m.req.Plan.Live.Volumes[0].NFSClient, m.req.Plan.Live.Volumes[0].MaxBytes = "172.31.254.2", 16<<20
	m.file(t, "mountinfo", otherLine)
	m.file(t, "nfsfs", superblocks)
	m.file(t, "line", strings.Replace(nfsLine(t), labMount, m.path("mnt/hfs-smoke-run-f0"), 1))
	m.programs(t, start)
	m.ranClean(t)
	return m
}

func (m *machines) programs(t *testing.T, start string) {
	t.Helper()
	there, back := "sed", "sed"
	for _, p := range moved {
		there += fmt.Sprintf(" -e 's|%s|%s|g'", strings.NewReplacer("[", `\[`, "]", `\]`, "*", `\*`).Replace(p[0]), m.path(p[1]))
		if !strings.HasPrefix(p[0], "/proc") {
			back += fmt.Sprintf(" -e 's|%s|%s|g'", m.path(p[1]), p[0])
		}
	}
	for name, body := range map[string]string{
		"uname": `case "$M$1" in guest-s) echo Linux;; host-s) echo FreeBSD;; host-r) echo 15.0-TEST;; *) echo 5.14.0-test;; esac`,
		// Digests are those of the text before its paths were moved.
		"sha256": `[ $# = 1 ] && { sha256sum | cut -d" " -f1; exit; }; case "$2" in */bin/*) sha256sum "$2";; *) sed "s|$T/|` + m.dir + `/|g" "$2" | ` + back + ` | sha256sum;; esac | cut -d" " -f1`,
		"daemon": `[ "$1 $2" = "-f -p" ] || exit 1; export f="$3"; shift 3; setsid sh -c '` + start + ` "$@" & echo $! >"$f"; echo $! >"$T/pid"; wait; unlink "$f"' x "$@" </dev/null >/dev/null 2>&1 &`,
		// On the host it is only asked for the table, which Linux writes the same way.
		"mount":  `[ "$M $1" = "host -p" ] && { [ -e "$T/oldpath" ] || cat /proc/self/mounts; cat "$T/hostmounts" 2>/dev/null; echo "x / ufs rw 1 1"; exit 0; }; [ -e "$T/mount-fails" ] && { echo "mount: no" >&2; exit 32; }; echo "$*" >"$T/mounted"; cat "$T/line" >>"$T/mountinfo"; echo "` + superblock + `" >>"$T/nfsfs"`,
		"umount": `[ "$1" = -i ] || exit 1; [ -e "$T/busy" ] && { echo "umount: $2: target is busy." >&2; exit 32; }; grep -vF " $2 " "$T/mountinfo" >"$T/new"; mv "$T/new" "$T/mountinfo"; [ -e "$T/copy" ] && unlink "$T/mountinfo.copy"; [ -e "$T/superblock-stays" ] || head -n 1 "$T/nfsfs" >"$T/new" && mv "$T/new" "$T/nfsfs"; [ -e "$T/view" ] && cat "$T/view" >>"$T/mountinfo"; :`,
		"lockf":  `[ "$*" = "-s -t 0 9" ] || exit 64; flock -n 9 || exit 75`,
		// Beside the loader, which runs the real one, the one use is rootQuery.
		"python3": `case "$3" in *hashlib*) exec env PATH=/usr/local/bin:/usr/bin:/bin python3 "$@";; esac; id=$("$T/bin/homelabfs" nfs-status --config "$(dirname "$T"/db/run/*/config.json)/config.json" | sed 's/.*"root_file_id":\([0-9]*\).*/\1/'); echo "0 52 $id 8 1"`,
	} {
		if err := writeProgram(m.path("bin", name), "#!/bin/sh\n"+body+"\n"); err != nil {
			t.Fatal(err)
		}
	}
	there += ` -e 's|-flags +[a-z,]*|-perm -1000|g' -e 's|stat -f %d|stat -c %d|g'`
	line := acceptedMount(t)
	if line.Device != "0:52" {
		t.Fatalf("the fixture's device is %s", line.Device)
	}
	err := writeProgram(m.adapter.ssh, fmt.Sprintf(`#!/bin/sh
for remote; do :; done
case "$*" in *HostKeyAlias=r0*) M=guest;; *) M=host;; esac
D='%s'
# The name of the machine, for those that differ in what they have.
export H=$(printf '%%s' "$*" | sed 's/.*HostKeyAlias=\([^ ]*\) .*/\1/')
T=$D; [ -d "$D/nodes/$H" ] && T=$D/nodes/$H
export M T %s="$T"
# With -race the fake daemon is this test program, which would sleep a second at each exit.
export GORACE=atexit_sleep_ms=0
export PATH="$T/bin:$PATH"
printf '%%s\n' "$M $remote" >>'%s'
line=$(printf '%%s\n' "$remote" | %s | sed "s|$D/|$T/|g")
case "$remote" in *hashlib*) cat;; *\ cat\ \>*authority.new*) cat;; *) %s | sed "s|$D/|$T/|g";; esac | sh -c "$line" >"$T/out" 2>"$T/err"
s=$?
# What the probe left goes into a real volume, whose journal the owner has.
case "$remote" in *hashlib*) if [ -e "$T/mirrors" ]; then "$T/bin/homelabfs" mirror 2>>"$T/mirror.err" || exit 99; fi;; esac
sed "s|$T/|$D/|g" "$T/err" | %s >&2
sed "s|$T/|$D/|g" "$T/out" | %s
exit $s
`, m.dir, daemonEnv, m.log, there, there, back, back))
	if err != nil {
		t.Fatal(err)
	}
}

// step runs one operation of the plan.
func (m *machines) step(t *testing.T, operation string) (labrunner.SmokeReceipt, error) {
	t.Helper()
	m.req.Operation, m.req.Step.ID = operation, operation+"-0"
	return m.adapter.handle(within(t, 3*time.Minute), m.req)
}

// sent are the scripts that went out, by their names.
func (m *machines) sent(t *testing.T) []string {
	t.Helper()
	var names []string
	for _, c := range m.calls(t) {
		if _, rest, ok := strings.Cut(c, `echo "$0 `); ok {
			name, _, _ := strings.Cut(rest, " ")
			names = append(names, name)
		}
	}
	return names
}

func (m *machines) exists(name string) bool {
	_, err := os.Lstat(m.path(name))
	return err == nil
}

func fail(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// fakeConfig is what the fake daemon reads of its configuration.
type fakeConfig struct {
	NodeID   string `json:"node_id"`
	VolumeID string `json:"volume_id"`
	Volume   string `json:"volume_dir"`
	Control  string `json:"control_dir"`
	Listen   string `json:"nfs_listen"`
	Bytes    int64  `json:"nfs_logical_bytes"`
	// Of a node of three.
	AllOrigin bool   `json:"all_origin"`
	Authority string `json:"all_origin_authority"`
	Cluster   string `json:"all_origin_cluster"`
	LabListen string `json:"all_origin_nfs_lab_listen"`
	LabLarge  bool   `json:"all_origin_nfs_lab_large"`
}

// fakeDaemon answers like the daemon, as far as the adapter reads it.
func fakeDaemon(dir string, args []string) {
	node := "11111111-1111-4111-8111-111111111111"
	if raw, err := os.ReadFile(filepath.Join(dir, "node")); err == nil {
		node = string(raw)
	}
	if args[0] == "node-init" {
		fail(os.Mkdir(args[2], 0o700))
		fail(os.WriteFile(filepath.Join(args[2], "node.json"), nil, 0o600))
		fmt.Printf("{\"format_version\":1,\"node_id\":%q}\n", node)
		return
	}
	if args[0] == "with-address" {
		fail(withAddress(args[1:]))
	}
	if args[0] == "mirror" {
		fail(mirror(dir))
		return
	}
	if args[0] == "replica-inspect" { // --config FILE --volume UUID --slot N
		c := exec.Command("sh", filepath.Join(dir, "replica"), os.Getenv("H"), args[4], args[6]) //nolint:gosec // the test's own script
		c.Stdout, c.Stderr = os.Stdout, os.Stderr
		if err := c.Run(); err != nil {
			os.Exit(c.ProcessState.ExitCode())
		}
		return
	}
	if args[0] == "tree-digest" { // EXPORT VOLUME SLOT
		tree, err := exportedTree(args[1])
		fail(err)
		volume, err := fsapi.ParseUUID(args[2])
		fail(err)
		slot, err := strconv.ParseUint(args[3], 10, 64)
		fail(err)
		digest, err := treedigest.Digest(volume, slot, tree)
		fail(err)
		fmt.Println(digest)
		return
	}
	if args[0] == "-version" {
		fmt.Println("v1")
		return
	}
	if strings.HasPrefix(args[0], "authority-first") {
		fail(fakeAuthority(args))
		return
	}
	raw, err := os.ReadFile(args[2])
	fail(err)
	var c fakeConfig
	fail(json.Unmarshal(raw, &c))
	ready := filepath.Join(dir, "serving")
	if c.AllOrigin {
		c.Listen, c.Bytes = c.LabListen, labrunner.SmokeFormedBytes
		if c.LabLarge {
			c.Bytes = labrunner.SmokeFormedLarge
		}
	}
	switch args[0] {
	case "authority-install":
		raw, err := os.ReadFile(args[4])
		fail(err)
		fail(os.WriteFile(c.Authority, raw, 0o600))
		fail(os.WriteFile(filepath.Join(c.Control, "cluster.json"), nil, 0o600))
	case "replication-serve":
		c.replicate(dir, ready)
	case "volume-init":
		for _, d := range []string{"", "reservations", "source", "workspaces"} {
			fail(os.Mkdir(filepath.Join(c.Volume, d), 0o700))
		}
		fail(os.WriteFile(filepath.Join(c.Volume, "volume.json"), nil, 0o600))
		if _, err := os.Stat(filepath.Join(dir, "mirrors")); err == nil {
			fail(newMirror(dir, c))
		}
		fail(os.WriteFile(filepath.Join(c.Volume, "source/data"), nil, 0o600))
		fallthrough
	case "inspect":
		if c.AllOrigin {
			_, err := os.Stat(c.Authority)
			fail(err)
		}
		at := admin.Position{Generation: "g"}
		if raw, err := os.ReadFile(filepath.Join(dir, "position")); err == nil {
			fail(json.Unmarshal(raw, &at))
		}
		fmt.Printf("{\"node_id\":%q,\"volume_id\":%q,\"generation\":%q}\n", c.NodeID, c.VolumeID, at.Generation)
	case "nfs-serve":
		c.serve(dir, ready)
	default:
		_, err := os.Stat(ready)
		fail(err)
		_, none := os.Stat(filepath.Join(dir, "is-b"))
		if args[0] == "status" {
			if none == nil {
				fail(io.ErrUnexpectedEOF) // B shows no volume, and the command wants one
			}
			start, err := os.ReadFile(filepath.Join(dir, "restarted"))
			if err != nil {
				start = []byte("at-start")
			}
			status := labStatus
			if at, err := os.ReadFile(filepath.Join(dir, "position")); err == nil {
				i, j := strings.Index(status, `{"volume":"v"`), strings.Index(status, `,"backing_slots"`)
				status = status[:i] + string(at) + status[j:]
			}
			fmt.Println(strings.NewReplacer("at-start", string(start), `"node_id":"n"`, `"node_id":"`+c.NodeID+`"`, `"volume_id":"v"`, `"volume_id":"`+c.VolumeID+`"`, `"volume":"v"`, `"volume":"`+c.VolumeID+`"`).Replace(status))
			return
		}
		connections, err := os.ReadFile(filepath.Join(dir, "connections"))
		if err != nil {
			connections = []byte("0")
		}
		root, err := os.ReadFile(filepath.Join(dir, "root"))
		if err != nil {
			root = []byte("1")
		}
		program, err := os.ReadFile(os.Args[0])
		fail(err)
		facts, _ := os.ReadFile(filepath.Join(dir, "facts")) // what an earlier daemon does not say
		if none == nil {
			fmt.Printf("{\"enabled\":false,\"listen\":%q,\"epoch\":0,\"serving\":false,\"domain_closed\":false,\"root_file_id\":0,\"logical_bytes\":%d,\"open_connections\":0%s}\n", c.Listen, c.Bytes, facts)
			return
		}
		fmt.Printf("{\"enabled\":true,\"listen\":%q,\"epoch\":1,\"serving\":true,\"domain_closed\":false,\"root_file_id\":%s,\"logical_bytes\":%d,\"open_connections\":%s,\"binary_sha256\":%q%s}\n", c.Listen, root, c.Bytes, connections, digest(string(program)), facts)
	}
}

// serve holds the volume's lock like the daemon and leaves what it leaves.
func (c fakeConfig) serve(dir, ready string) {
	if _, err := os.Stat(filepath.Join(dir, "dies")); err == nil {
		fail(io.ErrUnexpectedEOF)
	}
	lock, err := os.Open(filepath.Join(c.Volume, "volume.json"))
	fail(err)
	fail(syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
	fail(os.WriteFile(filepath.Join(c.Control, "admin-"+c.VolumeID+".audit.jsonl"), nil, 0o600))
	end := make(chan os.Signal, 1)
	signal.Notify(end, syscall.SIGTERM)
	fail(os.WriteFile(ready, nil, 0o600))
	fmt.Println("serving")
	<-end
	_ = os.Remove(ready)
	fmt.Println("closed")
}
