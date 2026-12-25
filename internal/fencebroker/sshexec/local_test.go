package sshexec

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Every test of the host helper, the broker over it and its refusals holds over
// the local runner too: a child of this test binary runs them again with it.
func TestTheHostTestsHoldLocally(t *testing.T) {
	if overLocal {
		return
	}
	t.Parallel()
	const tests = "^(TestHelper.*|TestStop.*|TestArm.*|TestObserveIs.*|TestPreflight.*|TestRocky.*|TestReplacement.*|TestUnrelated.*|" +
		"TestKilled.*|TestFailed.*|TestBroker.*|TestClaimed.*|TestAnOpened.*|TestOnlyAnEnrolment.*|TestAForgotten.*|TestAStart.*|" +
		"TestThePermit.*|TestALeft.*|TestALate.*|TestOneIdentity.*|TestExercise.*|TestDryRun.*)$"
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.v", "-test.run="+tests) //nolint:gosec // this test
	cmd.Env = append(os.Environ(), "HFS_FENCE_LOCAL=1")
	out, err := cmd.CombinedOutput()
	if n := strings.Count("\n"+string(out), "\n--- PASS: "); err != nil || n < 30 || strings.Contains(string(out), "--- SKIP") {
		t.Fatalf("%d passed, %v:\n%s", n, err, out)
	}
}

// fakeHelper is a runner whose pinned helper is this script.
func fakeHelper(t *testing.T, body string) localHelper {
	t.Helper()
	path := filepath.Join(t.TempDir(), "hfs-fence-host")
	writeProgram(t, path, body, 0o600)
	sum := sha256.Sum256([]byte(body))
	return localHelper{path: path, digest: hex.EncodeToString(sum[:])}
}

// The helper gets the command line as one argument, so its own checks see it
// whole, and an environment, directory and session that are not the broker's.
func TestLocalRunnerCallsTheHelperAsTheForcedCommandDoes(t *testing.T) {
	t.Setenv("ENV", "/nonexistent")
	l := fakeHelper(t, `echo "$#|$1|$(pwd)|$(ps -o sid= -p $$ | tr -d ' ')=$$"; env; tr '\0' '|' </proc/$$/cmdline`)
	out, err := l.Run(t.Context(), "inspect x  hfs-test0;*")
	if err != nil {
		t.Fatal(err)
	}
	line, rest, _ := strings.Cut(string(out), "\n")
	f := strings.Split(line, "|")
	if len(f) != 4 || f[0] != "1" || f[1] != "inspect x  hfs-test0;*" || f[2] != "/" {
		t.Errorf("%q", line)
	} else if sid, pid, _ := strings.Cut(f[3], "="); sid != pid {
		t.Errorf("session %s of process %s", sid, pid)
	}
	if !strings.Contains(rest, "PATH=/usr/bin:/bin\n") || strings.Contains(rest, "ENV=") || strings.Contains(rest, "HOME=") {
		t.Errorf("environment %q", rest)
	}
	// The helper leaves out the processes whose line has its path as a word.
	if !strings.HasSuffix(rest, "/bin/sh|"+l.path+"|inspect x  hfs-test0;*|") {
		t.Errorf("command line %q", rest)
	}
}

// Nothing but the pinned bytes is run, not even once.
func TestLocalRunnerNeverStartsAnotherHelper(t *testing.T) {
	ran := filepath.Join(t.TempDir(), "ran")
	l := fakeHelper(t, "echo >"+ran+"\n")
	old := 0
	swap := func(change func() error) func() error {
		return func() error {
			old++
			return errors.Join(os.Rename(l.path, l.path+strings.Repeat(".old", old)), change())
		}
	}
	for _, c := range []struct {
		what string
		do   func() error
	}{
		{"one byte more", func() error { return os.WriteFile(l.path, []byte("echo >"+ran+"\n\n"), 0o600) }},
		{"huge", func() error {
			return os.WriteFile(l.path, []byte("echo >"+ran+"\n"+strings.Repeat("#", maxHelper)), 0o600)
		}},
		{"symlink to the pinned bytes", swap(func() error {
			return errors.Join(os.WriteFile(l.path+".real", []byte("echo >"+ran+"\n"), 0o600), os.Symlink(l.path+".real", l.path))
		})},
		{"directory", swap(func() error { return os.Mkdir(l.path, 0o700) })},
		{"fifo", swap(func() error { return syscall.Mkfifo(l.path, 0o600) })},
		{"nothing", swap(func() error { return nil })},
	} {
		if err := c.do(); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		if out, err := l.Run(ctx, "inspect"); err == nil || out != nil || ctx.Err() != nil {
			t.Errorf("%s: %q %v", c.what, out, err)
		}
		cancel()
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("a helper ran")
	}
}

// As over ssh: a failure, too much output or no time is no answer, and nothing
// that came before it is returned.
func TestLocalRunnerFailuresAreNoAnswer(t *testing.T) {
	t.Parallel()
	for name, body := range map[string]string{
		"fails after output": "echo complete; exit 4",
		"killed":             "echo complete; kill -9 $$",
		"oversized":          "head -c 20000 /dev/zero",
		"hangs":              "echo complete; sleep 3",
		"hangs with a child": "echo complete; sleep 3 & sleep 3",
		"child keeps output": "echo complete; sleep 3 &",
	} {
		ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
		began := time.Now()
		out, err := fakeHelper(t, body).Run(ctx, "observe")
		cancel()
		if err == nil || out != nil || time.Since(began) > 2*time.Second {
			t.Errorf("%s: %q %v after %v", name, out, err, time.Since(began))
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	ran := filepath.Join(t.TempDir(), "ran")
	if _, err := fakeHelper(t, "echo >"+ran).Run(ctx, "stop"); !errors.Is(err, context.Canceled) {
		t.Errorf("ended before the call: %v", err)
	}
	time.Sleep(300 * time.Millisecond) // one that was started all the same shows by then
	if _, err := os.Stat(ran); err == nil {
		t.Error("a call without time ran")
	}
}

// The end of the caller's time does not cut an arm in two: the helper goes on
// with its lock held, and the same arm asked again finds it done. The helper
// stands still until its lock is seen: it may take it after the caller's time.
func TestLocalRunnerLeavesALateHelperAlone(t *testing.T) {
	t.Parallel()
	h := newHost(t)
	g := h.enrol().Guests[0]
	h.put("slow-sync", "")
	h.put("hold-sync", "")
	h.client.run = h.here()
	if err := h.client.arm(t.Context(), replyMargin+500*time.Millisecond, g); !errors.Is(err, ErrNoAnswer) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("arm without time: %v", err)
	}
	f, err := os.Open(filepath.Join(h.dir, "root/lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	until(t, "the helper has its lock", func() bool {
		if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
			return true
		}
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_UN); err != nil {
			t.Fatal(err)
		}
		return false
	})
	h.remove("hold-sync")
	if err := h.client.arm(t.Context(), rpc, g); err != nil {
		t.Fatalf("the same arm again: %v", err)
	}
	if err := h.client.stop(t.Context(), rpc, g, request, 1); err != nil {
		t.Fatal(err)
	}
	if o, err := h.settled(g); err != nil || !o.positive() {
		t.Errorf("%+v %v", o, err)
	}
	if got := h.get("calls"); got != "vm stop hfs-test0\n" {
		t.Errorf("calls %q", got)
	}
}

// The local executor needs root, this host's enrolled key and, as the one over
// ssh, a valid enrolment with a guard. It calls the installed helper only.
func TestNewLocalRefusals(t *testing.T) {
	blob := []byte("a key")
	sum := sha256.Sum256(blob)
	keyFile := func(text string) string {
		p := filepath.Join(t.TempDir(), "key.pub")
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	line := hostKeyAlg + " " + base64.StdEncoding.EncodeToString(blob)
	good := keyFile(line + " root@f3\n")
	e := testEnrolment()
	e.HostKeySHA256 = hex.EncodeToString(sum[:])
	l := localHelper{path: installedHelper, digest: HelperSHA256()}
	x, err := newLocal(l, 0, good, &clock{}, e)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(x.client, &Client{run: l, helper: HelperSHA256()}) {
		t.Errorf("client %+v", x.client)
	}
	unguarded := e
	unguarded.Guests = []Guest{testGuest()}
	unguarded.Guests[0].LaunchGuard = noGuard
	other := e
	other.HelperSHA256 = testGuard
	for name, c := range map[string]struct {
		uid  int
		key  string
		e    Enrolment
		want error
	}{
		"not root":        {1001, good, e, ErrConfig},
		"no key":          {0, good + "x", e, ErrConfig},
		"another host":    {0, good, testEnrolment(), ErrConfig},
		"another key":     {0, keyFile(hostKeyAlg + " AAAA\n"), e, ErrConfig},
		"another kind":    {0, keyFile(strings.Replace(line, hostKeyAlg, "ssh-rsa", 1)), e, ErrConfig},
		"two keys":        {0, keyFile(line + "\n" + line + "\n"), e, ErrConfig},
		"broken key":      {0, keyFile(hostKeyAlg + " !\n"), e, ErrConfig},
		"empty":           {0, keyFile(""), e, ErrConfig},
		"no guard":        {0, good, unguarded, ErrUnguarded},
		"another helper":  {0, good, other, ErrConfig},
		"empty enrolment": {0, good, Enrolment{HostKeySHA256: e.HostKeySHA256}, ErrConfig},
	} {
		if _, err := newLocal(l, c.uid, c.key, &clock{}, c.e); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := newLocal(l, 0, good, nil, e); !errors.Is(err, ErrConfig) {
		t.Errorf("no clock: %v", err)
	}
	// The real one reads this machine's key, which is not the enrolled one.
	if _, err := NewLocal(&clock{}, e); !errors.Is(err, ErrConfig) {
		t.Errorf("NewLocal: %v", err)
	}
}
