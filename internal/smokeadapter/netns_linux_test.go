package smokeadapter

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"golang.org/x/sys/unix"
)

// withAddress gives lo of its own network namespace the address of the plan and becomes
// the command.
func withAddress(command []string) error {
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return err
	}
	address, err := unix.NewIfreq("lo")
	if err != nil {
		return err
	}
	flags, err := unix.NewIfreq("lo")
	if err != nil {
		return err
	}
	flags.SetUint16(unix.IFF_UP)
	if err := errors.Join(address.SetInet4Addr([]byte{172, 31, 254, 1}), unix.IoctlIfreq(fd, unix.SIOCSIFADDR, address), unix.IoctlIfreq(fd, unix.SIOCSIFFLAGS, flags)); err != nil {
		return err
	}
	return unix.Exec(command[0], command, os.Environ())
}

// The same against the daemon as it is built. It wants a private address of its own, so it
// gets a network namespace. A skip is not a pass; HFS_REQUIRE_NETNS=1 cannot skip.
func TestCreateAndCleanupWithTheRealDaemon(t *testing.T) {
	t.Parallel()
	m := realDaemon(t)
	createAndCleanup(t, m, func() { realJournal(t, m) })
}

// realJournal reads the journal of the built daemon with the script of the probe's steps. Its
// first frames are not a step's, but they are of the volume that status names.
func realJournal(t *testing.T, m *machines) {
	t.Helper()
	config := m.path(volumeAt, "config.json")
	out, err := exec.Command(m.path("bin/homelabfs"), "status", "--config", config).Output()
	must(t, err)
	var status admin.Status
	must(t, json.Unmarshal(out, &status))
	to := status.Volumes[0].SourcePosition
	if to == nil || to.Sequence < 2 {
		t.Fatalf("position %+v", to)
	}
	c, err := script{name: "journal", body: journalBody, args: []string{m.req.Plan.Live.Volumes[0].HostDir, "100000"}}.command()
	must(t, err)
	calls, err := os.ReadFile(m.log) // of the adapter; this one is the test's
	must(t, err)
	out, err = exec.Command(m.adapter.ssh, "HostKeyAlias=f0", "timeout -k 5 20 "+c.line).Output()
	must(t, err)
	must(t, os.WriteFile(m.log, calls, 0o600))
	said, last := lastLine(string(out))
	from := *to
	from.Sequence = 1
	if _, err := replay([]byte(said), &from, to, operation{Directory: "none"}); last != "hfs-smoke journal done" || err == nil || !strings.Contains(err.Error(), "frame 2 is record.VolumeInit") {
		t.Errorf("%q, %v", last, err)
	}
}

// L10 after a failed run stops the built daemon, and its volume can be opened again.
func TestFailedRunWithTheRealDaemon(t *testing.T) {
	t.Parallel()
	m := realDaemon(t)
	m.mustCreate(t)
	m.preserves(t)
	m.withdrawn(t)
}

// realDaemon is a lab with the program as it is built.
func realDaemon(t *testing.T) *machines {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	unshare := "unshare -n"
	if os.Getuid() != 0 {
		unshare = "unshare -r -n"
	}
	try := exec.Command("sh", "-c", unshare+" "+self+" with-address /bin/true")
	try.Env = append(os.Environ(), daemonEnv+"=/")
	if out, err := try.CombinedOutput(); err != nil {
		if os.Getenv("HFS_REQUIRE_NETNS") != "" {
			t.Fatalf("%v: %s", err, out)
		}
		t.Skipf("NOT TESTED against the real daemon: %v: %s", err, out)
	}
	program := t.TempDir() + "/homelabfs"
	if out, err := exec.Command("go", "build", "-o", program, "../../cmd/homelabfs").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	version, err := exec.Command(program, "-version").Output()
	if err != nil {
		t.Fatal(err)
	}
	m := newMachines(t, labWithAgent(t, "create"), program, "exec "+unshare+" "+self+" with-address")
	for i := range m.req.Plan.Artifacts {
		if m.req.Plan.Artifacts[i].ID == "candidate" {
			m.req.Plan.Artifacts[i].Version = string(version[:len(version)-1])
		}
	}
	return m
}

// withDaemonFacts is a run that asks the built daemon for its use and its host. The file system
// is the machine's own, and other tests fill it meanwhile (1.3 GB in one full suite): so the
// budget is far beyond what they can take. What is over a budget is tested with played facts.
func withDaemonFacts(t *testing.T) *machines {
	t.Helper()
	m := realDaemon(t)
	m.req.Plan.Budget.DiskBytes = 1 << 40
	m.req.Plan.Live.DaemonFacts, m.req.Plan.Live.MinFreeBytes, m.adapter.health, m.adapter.pause = true, 1, nil, 2*time.Second
	return m
}

// Both ends of a run with what the built daemon really says of its use and its host.
func TestDaemonFactsWithTheRealDaemon(t *testing.T) {
	t.Parallel()
	t.Run("clean", func(t *testing.T) {
		t.Parallel()
		m := withDaemonFacts(t)
		createAndCleanup(t, m)
	})
	t.Run("failed", func(t *testing.T) {
		t.Parallel()
		m := withDaemonFacts(t)
		m.mustCreate(t)
		m.preserves(t)
		m.keptWith(t, 0)
	})
}
