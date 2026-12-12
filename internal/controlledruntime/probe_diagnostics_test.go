//go:build linux || freebsd

package controlledruntime

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/guestbridge"
)

// exitError returns a real *exec.ExitError with the given status.
func exitError(t *testing.T, status int) error {
	t.Helper()
	err := exec.CommandContext(t.Context(), "/bin/sh", "-c", "exit "+strconv.Itoa(status)).Run()
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		t.Fatalf("no exit error: %v", err)
	}
	return err
}

// A failed phase probe (zq3-r31 R31-1) must say why: its exit status and the
// last stderr line reach the error text, and its closed reason reaches the
// refused cell's class. UNSTABLE is retried once (task cy4); when the retry
// fails too the admission still fences for good, with the retry's class, and
// the next refresh is Unavailable without another probe.
func TestPhaseProbeFailureCarriesStatusStderrAndClass(t *testing.T) {
	stderr := []byte("Traceback (most recent call last):\n  File \"<string>\", line 75\nValueError: unstable observation\n")
	failure := probeFailure(exitError(t, 1), false, stderr)
	var probes atomic.Int32
	a := &Admission{probe: func(context.Context) (installedObservation, error) {
		probes.Add(1)
		return installedObservation{}, failure
	}, pause: func(context.Context, time.Duration) error { return nil }}
	err := a.Refresh(t.Context())
	if err == nil {
		t.Fatal("failed probe admitted")
	}
	for _, part := range []string{"exit status 1", `"ValueError: unstable observation"`, "GUEST_PROBE:UNSTABLE:RETRY"} {
		if !strings.Contains(err.Error(), part) {
			t.Fatalf("probe error %q lacks %q", err, part)
		}
	}
	if got := guestbridge.ErrorClass(err); got != "GUEST_PROBE:UNSTABLE:RETRY" {
		t.Fatalf("refused cell class %q", got)
	}
	// Negative: diagnostics do not soften the fail-closed rule.
	if !a.fenced {
		t.Fatal("failed probe did not fence the admission")
	}
	if err = a.Refresh(t.Context()); !errors.Is(err, fsapi.Unavailable) || probes.Load() != 2 {
		t.Fatalf("fenced admission refreshed again: %v after %d probes", err, probes.Load())
	}
	if got := guestbridge.ErrorClass(err); got != "UNAVAILABLE" {
		t.Fatalf("fenced refresh class %q", got)
	}
}

func TestProbeFailureReasons(t *testing.T) {
	cases := []struct {
		name     string
		cause    error
		timedOut bool
		stderr   string
		reason   string
		status   int
	}{
		{"unstable", exitError(t, 1), false, "ValueError: unstable observation\n", guestbridge.GuestProbeUnstable, 1},
		{"refused", exitError(t, 1), false, "ValueError: running kernel mismatch\n", guestbridge.GuestProbeRefused, 1},
		{"ssh", exitError(t, 255), false, "Connection reset by peer\r\n", guestbridge.GuestProbeSSH, 255},
		{"exit", exitError(t, 3), false, "", guestbridge.GuestProbeExit, 3},
		{"timeout", exitError(t, 1), true, "", guestbridge.GuestProbeTimeout, 1},
		{"start", errors.New("fork/exec /dev/fd/3: permission denied"), false, "", guestbridge.GuestProbeStart, -1},
	}
	for _, c := range cases {
		var failure *guestbridge.GuestProbeError
		if !errors.As(probeFailure(c.cause, c.timedOut, []byte(c.stderr)), &failure) {
			t.Fatalf("%s: not a probe failure", c.name)
		}
		if failure.Reason != c.reason || failure.Status != c.status || failure.Stderr != strings.TrimSpace(c.stderr) {
			t.Fatalf("%s: %+v", c.name, failure)
		}
	}
}

func TestProbeStderrExcerptIsBoundedAndEscaped(t *testing.T) {
	if got := probeStderrExcerpt([]byte("first\nValueError: bad \x1b[31m\xff\"x\"\n\n")); got != `ValueError: bad \x1b[31m\xff\x22x\x22` {
		t.Fatalf("excerpt %q", got)
	}
	long := probeStderrExcerpt([]byte(strings.Repeat("\x01", 1000)))
	if len(long) > probeStderrLimit || !strings.HasPrefix(long, `\x01`) || strings.HasSuffix(long, `\`) {
		t.Fatalf("unbounded or split excerpt %q (%d bytes)", long, len(long))
	}
	// One printable byte first puts the 4-byte escapes off the 256-byte grid,
	// so the last escape that would overrun the bound must be dropped whole.
	offset := probeStderrExcerpt([]byte("a" + strings.Repeat("\x01", 1000)))
	if len(offset) > probeStderrLimit || offset != "a"+strings.Repeat(`\x01`, (probeStderrLimit-1)/4) {
		t.Fatalf("unbounded or split offset excerpt %q (%d bytes)", offset, len(offset))
	}
	if got := probeStderrExcerpt(nil); got != "" {
		t.Fatalf("empty stderr excerpt %q", got)
	}
	var tail probeStderrTail
	for range 100 {
		_, _ = tail.Write([]byte(strings.Repeat("x", 100) + "\n"))
	}
	_, _ = tail.Write([]byte("ValueError: unstable observation\n"))
	if tail.Len() > probeStderrTailBytes || probeStderrExcerpt(tail.Bytes()) != "ValueError: unstable observation" {
		t.Fatalf("tail kept %d bytes, excerpt %q", tail.Len(), probeStderrExcerpt(tail.Bytes()))
	}
}

// os/exec copies stderr in writes of up to 32 KiB, so one write can exceed the
// tail bound on its own: only its last probeStderrTailBytes are kept, and
// nothing written before it.
func TestProbeStderrTailKeepsTailOfOneLargeWrite(t *testing.T) {
	var tail probeStderrTail
	_, _ = tail.Write([]byte("earlier\n"))
	last := "ValueError: running kernel mismatch\n"
	large := strings.Repeat("y", 32<<10) + "\n" + last
	if n, err := tail.Write([]byte(large)); n != len(large) || err != nil {
		t.Fatalf("large write returned %d, %v", n, err)
	}
	if tail.Len() > probeStderrTailBytes || !strings.HasSuffix(large, tail.String()) || !strings.HasSuffix(tail.String(), last) {
		t.Fatalf("large write kept %d bytes ending %q", tail.Len(), tail.String()[max(0, tail.Len()-64):])
	}
	if got := probeStderrExcerpt(tail.Bytes()); got != "ValueError: running kernel mismatch" {
		t.Fatalf("excerpt %q", got)
	}
}

// When execProbe's bounded context really ends before the run finishes, the
// reason is TIMEOUT, not the killed process's exit or a start failure.
func TestRunProbeReportsTimeoutWhenItsContextEnds(t *testing.T) {
	observer := scriptedSSHObserver(t, "import sys,time\nsys.stderr.write('waiting\\n')\nsys.stderr.flush()\ntime.sleep(30)\n")
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	started := time.Now()
	_, err := observer.observePhase(ctx)
	var failure *guestbridge.GuestProbeError
	if !errors.As(err, &failure) || failure.Reason != guestbridge.GuestProbeTimeout || guestbridge.ErrorClass(err) != "GUEST_PROBE:TIMEOUT" {
		t.Fatalf("expired probe: %v", err)
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("expired probe took %v", elapsed)
	}
}

// runProbe captures the real primitive's stderr and exit status (the SSH
// executable is the only substituted boundary, as in the observer tests).
func TestRunProbeReportsExitStatusAndStderr(t *testing.T) {
	cases := []struct {
		status int
		stderr string
		reason string
	}{
		{1, "Traceback (most recent call last):\nValueError: unstable observation\n", guestbridge.GuestProbeUnstable},
		{255, "kex_exchange_identification: Connection closed by remote host\n", guestbridge.GuestProbeSSH},
	}
	for _, c := range cases {
		observer := failingSSHObserver(t, c.status, c.stderr)
		_, err := observer.observePhase(t.Context())
		var failure *guestbridge.GuestProbeError
		if !errors.As(err, &failure) || failure.Reason != c.reason || failure.Status != c.status {
			t.Fatalf("status %d: %v", c.status, err)
		}
		lines := strings.Split(strings.TrimSpace(c.stderr), "\n")
		if failure.Stderr != lines[len(lines)-1] || !strings.Contains(err.Error(), "exit status "+strconv.Itoa(c.status)) {
			t.Fatalf("status %d: lost diagnostics: %v", c.status, err)
		}
	}
}

func failingSSHObserver(t *testing.T, status int, stderr string) GuestObserver {
	t.Helper()
	quoted, _ := json.Marshal(stderr)
	return scriptedSSHObserver(t, "import sys\nsys.stderr.write("+string(quoted)+")\nsys.exit("+strconv.Itoa(status)+")\n")
}

// scriptedSSHObserver pins a Python fixture with body as its ssh executable.
func scriptedSSHObserver(t *testing.T, body string) GuestObserver {
	t.Helper()
	directory := t.TempDir()
	script := "#!" + fixturePython(t) + "\n" + body
	path := filepath.Join(directory, "ssh-primitive")
	require(t, os.WriteFile(path, []byte(script), 0500))
	hosts, identity := filepath.Join(directory, "known_hosts"), filepath.Join(directory, "identity")
	require(t, os.WriteFile(hosts, []byte("pinned fixture host\n"), 0600))
	require(t, os.WriteFile(identity, []byte("fixture key"), 0600))
	return GuestObserver{SSH: path, SSHHash: sha256.Sum256([]byte(script)), KnownHosts: hosts, KnownHostsHash: sha256.Sum256([]byte("pinned fixture host\n")), Identity: identity, Host: "guest.test", ManifestHash: sha256.Sum256([]byte("manifest"))}
}

// installedProbeRoot is a disposable guest root for running the actual
// maintained probe in phase mode. admission_v1 reads are sequenced: the n-th
// open of it reads admission_v1.<n> when that file exists, else admission_v1,
// so a test can make the double read change between reads. run prints the
// probe's stdout and, on stderr, its traceback plus "opens <path> <count>"
// lines for every opened path.
type installedProbeRoot struct {
	t         *testing.T
	directory string
	note      []byte
}

func newInstalledProbeRoot(t *testing.T) *installedProbeRoot {
	r := &installedProbeRoot{t: t, directory: t.TempDir()}
	r.note = make([]byte, 36)
	binary.LittleEndian.PutUint32(r.note, 4)
	binary.LittleEndian.PutUint32(r.note[4:], 20)
	binary.LittleEndian.PutUint32(r.note[8:], 3)
	copy(r.note[12:], []byte("GNU\x00"))
	for i := 16; i < len(r.note); i++ {
		r.note[i] = 0xab
	}
	buildID := strings.Repeat("ab", 20)
	r.write("sys/kernel/notes", r.note)
	r.write("sys/module/hfs_provider/notes/.note.gnu.build-id", r.note)
	r.write("proc/modules", []byte("hfs_provider 100 0 - Live 0x0\n"))
	r.write("proc/sys/kernel/random/boot_id", []byte(testUUID(1).String()+"\n"))
	manifest, err := canonicalJSON(map[string]any{"version": "homelabfs-installed-artifacts/1", "kernel": map[string]any{"path": "/boot/kernel", "sha256": hashBytes([]byte("k")), "build_id": buildID}, "modules": map[string]any{"hfs_provider": map[string]any{"path": "/lib/modules/hfs_provider.ko", "sha256": hashBytes([]byte("m")), "build_id": buildID}}, "abi": physicalContract})
	require(t, err)
	r.write("etc/homelabfs/installed-admission-v1.json", manifest)
	r.write("sys/kernel/homelabfs/admission_v1", r.admission(1))
	return r
}

func (r *installedProbeRoot) write(name string, data []byte) {
	r.t.Helper()
	name = filepath.Join(r.directory, name)
	require(r.t, os.MkdirAll(filepath.Dir(name), 0700))
	require(r.t, os.WriteFile(name, data, 0600))
}

// admission returns a valid kernel admission document whose nonce differs by n.
func (r *installedProbeRoot) admission(n byte) []byte {
	raw, err := canonicalJSON(kernelAdmission{Version: "homelabfs-kernel-admission/1", BootID: testUUID(1).String(), ProviderNonce: testUUID(n + 1).String(), PhysicalContract: physicalContract, Protocols: map[string]guestbridge.Protocol{}})
	require(r.t, err)
	return raw
}

func (r *installedProbeRoot) run() (stdout, stderr string, err error) {
	root, _ := json.Marshal(r.directory)
	source, _ := json.Marshal(installedProbe)
	wrapper := "import atexit,builtins,collections,os,sys,types\nroot=" + string(root) + "\nreal_open=builtins.open\nreal_stat=os.stat\nopens=collections.Counter()\n" +
		"def exists(q):\n try:\n  real_stat(q)\n except OSError:\n  return False\n return True\n" +
		"def mapped(p):\n p=str(p)\n if not p.startswith('/'):\n  return p\n n=opens[p]\n opens[p]+=1\n seq=root+p+'.'+str(n)\n return seq if exists(seq) else root+p\n" +
		"def opened(p,*a,**k):\n return real_open(mapped(p),*a,**k)\n" +
		"def observed_stat(p,*a,**k):\n s=real_stat(root+str(p),*a,**k)\n return types.SimpleNamespace(st_mode=s.st_mode,st_uid=0,st_size=s.st_size)\n" +
		"atexit.register(lambda: [sys.stderr.write('opens %s %d\\n' % kv) for kv in sorted(opens.items())])\n" +
		"builtins.open=opened\nos.stat=observed_stat\nos.geteuid=lambda:0\nexec(compile(" + string(source) + ",'installed.py','exec'))\n"
	command := exec.CommandContext(r.t.Context(), fixturePython(r.t), "-I", "-c", wrapper, "phase")
	var out, errOut strings.Builder
	command.Stdout, command.Stderr = &out, &errOut
	err = command.Run()
	return out.String(), errOut.String(), err
}

// opens returns how often the probe opened path, from run's stderr.
func opens(stderr, path string) int {
	for _, line := range strings.Split(stderr, "\n") {
		if rest, ok := strings.CutPrefix(line, "opens "+path+" "); ok {
			n, _ := strconv.Atoi(rest)
			return n
		}
	}
	return 0
}

// During an ALL-scope recall both domains rewrite admission_v1 almost at
// once, so one double read can differ (R31-1). The probe retries the whole
// observation a bounded number of times and then reports exactly what it
// observed; its output format is unchanged.
func TestInstalledProbeRetriesUnstableObservation(t *testing.T) {
	r := newInstalledProbeRoot(t)
	r.write("sys/kernel/homelabfs/admission_v1.0", r.admission(1))
	r.write("sys/kernel/homelabfs/admission_v1.1", r.admission(2)) // changed under the first double read
	stdout, stderr, err := r.run()
	if err != nil {
		t.Fatalf("one unstable double read ended the probe: %v\n%s", err, stderr)
	}
	var observed installedObservation
	require(t, strictJSON([]byte(stdout), &observed))
	if observed.Admission.ProviderNonce != testUUID(2).String() || observed.BootID != testUUID(1).String() {
		t.Fatalf("retried observation %+v", observed.Admission)
	}
	if n := opens(stderr, "/sys/kernel/homelabfs/admission_v1"); n != 4 {
		t.Fatalf("admission_v1 read %d times, want two double reads", n)
	}
}

func TestInstalledProbeStillRefusesPersistentlyUnstableObservation(t *testing.T) {
	r := newInstalledProbeRoot(t)
	for n := range 12 {
		r.write("sys/kernel/homelabfs/admission_v1."+strconv.Itoa(n), r.admission(byte(n+1)))
	}
	_, stderr, err := r.run()
	if err == nil || !strings.Contains(stderr, "ValueError: unstable observation") {
		t.Fatalf("persistently unstable observation accepted: %v\n%s", err, stderr)
	}
	if n := opens(stderr, "/sys/kernel/homelabfs/admission_v1"); n != 6 {
		t.Fatalf("admission_v1 read %d times, want three bounded double reads", n)
	}
}

// Kernel, module and boot identity mismatches are not transient: they fail on
// the first read, with no retry.
func TestInstalledProbeIdentityMismatchFailsWithoutRetry(t *testing.T) {
	r := newInstalledProbeRoot(t)
	note := append([]byte(nil), r.note...)
	note[len(note)-1] ^= 1
	r.write("sys/kernel/notes", note)
	_, stderr, err := r.run()
	if err == nil || !strings.Contains(stderr, "ValueError: running kernel mismatch") || opens(stderr, "/sys/kernel/notes") != 1 || opens(stderr, "/sys/kernel/homelabfs/admission_v1") != 0 {
		t.Fatalf("kernel mismatch: %v\n%s", err, stderr)
	}
	r = newInstalledProbeRoot(t)
	r.write("sys/module/hfs_provider/notes/.note.gnu.build-id", note)
	_, stderr, err = r.run()
	if err == nil || !strings.Contains(stderr, "ValueError: loaded module mismatch") || opens(stderr, "/sys/module/hfs_provider/notes/.note.gnu.build-id") != 1 {
		t.Fatalf("module mismatch: %v\n%s", err, stderr)
	}
	r = newInstalledProbeRoot(t)
	r.write("proc/modules", []byte("hfs_provider 100 0 - Live 0x0\nforeign 1 0 - Live 0x0\n"))
	_, stderr, err = r.run()
	if err == nil || !strings.Contains(stderr, "ValueError: incomplete loaded module inventory") || opens(stderr, "/proc/modules") != 1 {
		t.Fatalf("inventory mismatch: %v\n%s", err, stderr)
	}
}

// A boot ID or module inventory that changes between the two reads is a
// reboot or module transition, not recall churn: it fails at once.
func TestInstalledProbeBootOrInventoryChangeFailsWithoutRetry(t *testing.T) {
	r := newInstalledProbeRoot(t)
	r.write("proc/sys/kernel/random/boot_id.1", []byte(testUUID(9).String()+"\n"))
	_, stderr, err := r.run()
	if err == nil || !strings.Contains(stderr, "ValueError: unstable observation") || opens(stderr, "/proc/sys/kernel/random/boot_id") != 2 {
		t.Fatalf("boot change: %v\n%s", err, stderr)
	}
	r = newInstalledProbeRoot(t)
	r.write("proc/modules.1", []byte("hfs_provider 100 0 - Live 0x0\nforeign 1 0 - Live 0x0\n"))
	_, stderr, err = r.run()
	if err == nil || !strings.Contains(stderr, "ValueError: unstable observation") || opens(stderr, "/proc/modules") != 2 {
		t.Fatalf("inventory change: %v\n%s", err, stderr)
	}
}
