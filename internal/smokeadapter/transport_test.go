package smokeadapter

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// writeProgram writes a script that a test then starts. No other test of this process may
// fork while the file is open for writing: its child would have a copy of the file until it
// executes its own program, and the kernel refuses to start a program that is open for
// writing ("text file busy").
func writeProgram(path, script string) error {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	return os.WriteFile(path, []byte(script), 0o700)
}

func wantRefused(t *testing.T, err error, text string) {
	t.Helper()
	if err == nil || isUncertain(err) || !strings.Contains(err.Error(), text) {
		t.Fatalf("%v, want a refusal with %q", err, text)
	}
}

func wantUncertain(t *testing.T, err error, text string) {
	t.Helper()
	if !isUncertain(err) || !strings.Contains(err.Error(), text) {
		t.Fatalf("%v, want uncertain with %q", err, text)
	}
}

// hostKey is a public key line without its name. The key is made from n and belongs
// to nothing.
func hostKey(n byte) string {
	public := ed25519.NewKeyFromSeed([]byte(strings.Repeat(string(rune('a'+n)), 32))).Public().(ed25519.PublicKey)
	return "ssh-ed25519 " + base64.StdEncoding.EncodeToString(append([]byte("\x00\x00\x00\x0bssh-ed25519\x00\x00\x00\x20"), public...))
}

func testRequest(t *testing.T, operation string) labrunner.SmokeRequest {
	t.Helper()
	return labrunner.SmokeRequest{Protocol: "hfs-live-v2", PlanHash: strings.Repeat("a", 64), Operation: operation, Volume: "vol",
		Step: labrunner.Step{ID: operation + "-0", TimeoutSeconds: 30}, Plan: labrunner.Plan{StateDir: t.TempDir()}}
}

func testMachines() map[Machine]labrunner.SmokeSSH {
	return map[Machine]labrunner.SmokeSSH{
		Guest: {Address: "192.0.2.10", Port: 22, User: "probe", HostKeyAlias: "r0"},
		Host:  {Address: "192.0.2.20", Port: 2222, User: "operator", HostKeyAlias: "f0"},
	}
}

// fakeAgent is a socket that a fake ssh never opens.
func fakeAgent(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "hfs-agent-") // t.TempDir can be too long for a socket
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	l, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l.Addr().String()
}

// fake is a transport whose ssh is a shell script. The script notes its arguments,
// one per line, and then runs body; "$remote" is the remote command line.
type fake struct {
	*Transport
	log string
}

func newFake(t *testing.T, operation, body string) fake {
	t.Helper()
	dir := t.TempDir()
	f := fake{log: filepath.Join(dir, "calls")}
	script := "#!/bin/sh\n{ echo CALL; printf '%s\\n' \"$@\"; env | sort | sed 's/^/ENV /'; } >> '" + f.log + "'\nfor remote; do :; done\n" + body + "\n"
	path := filepath.Join(dir, "ssh")
	if err := writeProgram(path, script); err != nil {
		t.Fatal(err)
	}
	tr, err := open(path, fakeAgent(t), []byte("pinned"), []byte("print()"), testMachines(), testRequest(t, operation))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tr.Close() })
	// As after CheckSystem, which has its own tests.
	tr.checked[Guest], tr.checked[Host] = true, true
	f.Transport = tr
	return f
}

func (f fake) calls(t *testing.T) [][]string {
	t.Helper()
	raw, err := os.ReadFile(f.log)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var calls [][]string
	for _, call := range strings.Split(string(raw), "CALL\n")[1:] {
		calls = append(calls, strings.Split(strings.TrimSuffix(call, "\n"), "\n"))
	}
	return calls
}

func within(t *testing.T, d time.Duration) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), d)
	t.Cleanup(cancel)
	return ctx
}

var testCommand = command{name: "change", line: "change-it", ends: []int{0, 3}, effects: true}

func TestSSHTakesNothingFromTheOperator(t *testing.T) {
	t.Setenv("HOME", "/nonexistent-home")
	t.Setenv("SSH_ASKPASS", "/nonexistent-askpass")
	f := newFake(t, "L02", "cat >/dev/null; echo FreeBSD")
	if err := f.CheckSystem(within(t, time.Minute), Host); err != nil {
		t.Fatal(err)
	}
	call := f.calls(t)[0]
	i := slices.Index(call, "--")
	if i < 0 || len(call) < i+3 || call[i+1] != "192.0.2.20" || !strings.HasPrefix(call[i+2], "timeout -k 5 ") || !strings.HasSuffix(call[i+2], " uname -s") {
		t.Fatalf("destination and command: %q", call)
	}
	options := " " + strings.Join(call[:i], " ") + " "
	for _, want := range []string{"-F none", "-a", "-x", "-T", "-p 2222", "-l operator", "-o HostKeyAlias=f0", "-o UserKnownHostsFile=" + f.knownHosts(),
		"-o GlobalKnownHostsFile=none", "-o StrictHostKeyChecking=yes", "-o BatchMode=yes", "-o IdentityFile=none", "-o ProxyJump=none", "-o ProxyCommand=none",
		"-o ControlPath=none", "-o ClearAllForwardings=yes", "-o UpdateHostKeys=no", "-o PreferredAuthentications=publickey", "-o ConnectionAttempts=1"} {
		if !strings.Contains(options, " "+want+" ") {
			t.Errorf("ssh has no %q", want)
		}
	}
	for _, line := range call[i+3:] {
		if strings.Contains(line, "HOME") || strings.Contains(line, "ASKPASS") {
			t.Errorf("ssh inherited %q", line)
		}
	}
	if raw, err := os.ReadFile(f.knownHosts()); err != nil || string(raw) != "pinned" {
		t.Errorf("known hosts: %q, %v", raw, err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(f.dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the private directory is left: %v", err)
	}
}

func TestSwappedMachinesAreNoticed(t *testing.T) {
	f := newFake(t, "L02", "echo Linux")
	if err := f.CheckSystem(within(t, time.Minute), Guest); err != nil {
		t.Fatal(err)
	}
	wantRefused(t, f.CheckSystem(within(t, time.Minute), Host), "Linux")
}

// Whatever ssh does but report one of the command's own statuses, the end of the
// command is unknown, the command is not sent again and no other follows it.
// remoteSeconds rounds the local deadline down and needs a whole second: the case of that
// name has one, and nine tenths more for the time until run looks at it.
func TestUnknownEndIsUncertainAndNothingFollows(t *testing.T) {
	for name, tc := range sample(t, 3, map[string]struct {
		body, want string
		limit      time.Duration
	}{
		"lost connection":       {"exit 255", "status 255", time.Minute},
		"remote deadline":       {"exit 124", "status 124", time.Minute},
		"remote kill":           {"exit 137", "status 137", time.Minute},
		"command not found":     {"exit 127", "status 127", time.Minute},
		"unlisted status":       {"exit 1", "status 1", time.Minute},
		"ssh is killed":         {"kill -9 $$", "killed", time.Minute},
		"local deadline":        {"exec sleep 60", "deadline exceeded", reserveSeconds*time.Second + 1900*time.Millisecond},
		"too much output":       {"head -c 300000 /dev/zero; exec sleep 60", "bytes of output", time.Minute},
		"too much on stderr":    {"head -c 300000 /dev/zero >&2; exit 0", "bytes of output", time.Minute},
		"output pipe held open": {"sleep 20 & exit 0", "WaitDelay", time.Minute},
	}) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFake(t, "L02", tc.body)
			_, err := f.run(within(t, tc.limit), Guest, testCommand, nil)
			wantUncertain(t, err, tc.want)
			_, err = f.run(within(t, time.Minute), Guest, testCommand, nil)
			wantUncertain(t, err, "earlier command is unknown")
			// A later process with another step, L10 included, is stopped as well.
			later := *f.Transport
			later.ledger.step = "L10-0"
			_, err = later.run(within(t, time.Minute), Host, command{name: "other", line: "x", ends: []int{0}, effects: true}, nil)
			wantUncertain(t, err, "earlier command is unknown")
			if n := len(f.calls(t)); n != 1 {
				t.Fatalf("ssh ran %d times", n)
			}
		})
	}
}

func TestKnownEndIsRecordedAndNotSentAgain(t *testing.T) {
	f := newFake(t, "L02", "cat; exit 3")
	r, err := f.run(within(t, time.Minute), Guest, testCommand, []byte("in"))
	if err != nil || r.Exit != 3 || string(r.Stdout) != "in" {
		t.Fatalf("%+v, %v", r, err)
	}
	_, err = f.run(within(t, time.Minute), Guest, testCommand, nil)
	wantRefused(t, err, "not sent again")
	other := testCommand
	other.name = "other"
	if _, err := f.run(within(t, time.Minute), Guest, other, nil); err != nil {
		t.Fatal(err)
	}
	if n := len(f.calls(t)); n != 2 {
		t.Fatalf("ssh ran %d times", n)
	}
}

func TestCommandIsRecordedBeforeItIsSent(t *testing.T) {
	f := newFake(t, "L02", "exit 0")
	script := "#!/bin/sh\nls '" + f.ledger.dir + "'\n"
	if err := writeProgram(f.ssh, script); err != nil {
		t.Fatal(err)
	}
	r, err := f.run(within(t, time.Minute), Guest, testCommand, nil)
	if err != nil || string(r.Stdout) != "smoke-lock.vol\nsmoke-sent.vol.L02-0.change.json\n" {
		t.Fatalf("when ssh ran there was %q, %v", r.Stdout, err)
	}
	f.ledger.dir = filepath.Join(f.ledger.dir, "gone")
	_, err = f.run(within(t, time.Minute), Guest, testCommand, nil)
	wantRefused(t, err, "operation record")
}

func TestNothingIsSentWithoutTimeOrProgram(t *testing.T) {
	f := newFake(t, "L02", "exit 0")
	_, err := f.run(context.Background(), Guest, testCommand, nil)
	wantRefused(t, err, "deadline")
	_, err = f.run(within(t, reserveSeconds*time.Second), Guest, testCommand, nil)
	wantRefused(t, err, "deadline")
	f.ssh += "-none"
	_, err = f.run(within(t, time.Minute), Guest, testCommand, nil)
	wantRefused(t, err, "did not start")
	if len(f.calls(t)) != 0 {
		t.Fatal("ssh ran")
	}
	// It is known that this one did not run, so another may.
	f.ledger.step = "L03-0"
	f.ssh = strings.TrimSuffix(f.ssh, "-none")
	if _, err = f.run(within(t, time.Minute), Guest, testCommand, nil); err != nil {
		t.Fatal(err)
	}
}

// The fake runs the remote line in a local shell, so the loader and the time limit
// are the real ones.
func TestProbeRunsOnlyAsPinned(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Fatal(err)
	}
	const report = `print(json.dumps({"probe": "hfs-rocky-smoke-v2", "uncertain_children": %s, "root": r["root_file_id"], "limit": r["step"]["timeout_seconds"]}))`
	const start = "import json,sys\nr = json.loads(sys.stdin.buffer.read())\n"
	for name, tc := range map[string]struct {
		probe, body, want string
		exit              int
		uncertain         bool
	}{
		"passed":            {probe: start + fmt.Sprintf(report, "[]"), want: `"root": 7, "limit": 30`},
		"failed":            {probe: start + fmt.Sprintf(report, "[]") + "\nsys.exit(10)", exit: 10, want: `"root": 7`},
		"child left":        {probe: start + fmt.Sprintf(report, "[42]"), uncertain: true, want: "all its processes ended"},
		"no word of child":  {probe: `print('{"probe": "hfs-rocky-smoke-v2"}')`, uncertain: true, want: "all its processes ended"},
		"no report":         {probe: "pass", uncertain: true, want: "without a report"},
		"exit 1":            {probe: "raise SystemExit(1)", uncertain: true, want: "status 1"},
		"changed on arrive": {probe: "open(__file__)", body: `tr o 0 | sh -c "$remote"`, exit: probeRefused, want: "did not arrive"},
		"cut on arrive":     {probe: "open(__file__)", body: `head -c 5 | sh -c "$remote"`, exit: probeRefused, want: "did not arrive"},
		"request cut":       {probe: start, body: fmt.Sprintf(`head -c %d | sh -c "$remote"`, len(start)+20), uncertain: true, want: "status 1"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			body := tc.body
			if body == "" {
				body = `exec sh -c "$remote"`
			}
			f := newFake(t, "L02", body)
			f.probe = []byte(tc.probe)
			r, err := f.RunProbe(within(t, time.Minute), 7)
			switch {
			case tc.uncertain:
				wantUncertain(t, err, tc.want)
				f.ledger.step = "L03-0"
				_, err = f.RunProbe(within(t, time.Minute), 7)
				wantUncertain(t, err, "earlier command is unknown")
			case tc.exit == probeRefused:
				wantRefused(t, err, tc.want)
			case err != nil || r.Exit != tc.exit || !strings.Contains(string(r.Stdout), tc.want):
				t.Fatalf("%+v, %v", r, err)
			}
		})
	}
}

// The real probe refuses a request without a volume before it touches anything.
func TestLoaderRunsTheRealProbe(t *testing.T) {
	probe, err := os.ReadFile("../../tools/lab/smoke-probe.py")
	if err != nil {
		t.Fatal(err)
	}
	f := newFake(t, "L01", `exec sh -c "$remote"`)
	f.probe = probe
	r, err := f.RunProbe(within(t, time.Minute), 7)
	wantUncertain(t, err, "status 1")
	if !strings.Contains(string(r.Stdout), `"probe": "hfs-rocky-smoke-v2"`) {
		t.Fatalf("not the probe's own report: %s %s", r.Stdout, r.Stderr)
	}
}

func TestProbeRefusals(t *testing.T) {
	f := newFake(t, "L07", "exit 0")
	_, err := f.RunProbe(within(t, time.Minute), 7)
	wantRefused(t, err, "no probe for L07")
	f.req.Operation = "L02"
	_, err = f.RunProbe(within(t, time.Minute), 0)
	wantRefused(t, err, "root inode 0")
	_, err = f.RunProbe(within(t, (reserveSeconds+3)*time.Second), 7)
	wantRefused(t, err, "too short")
	if len(f.calls(t)) != 0 {
		t.Fatal("ssh ran")
	}
	if strings.ContainsAny(loader, "'\\!\n`$") {
		t.Error("the loader has a character that a login shell can change")
	}
}

func TestKnownHostsFile(t *testing.T) {
	a, b := hostKey(0), hostKey(1)
	good := "# lab\n\nr0,other " + a + " note\nf0 " + b + "\n"
	if err := checkKnownHosts([]byte(good), "r0", "f0"); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct{ file, want string }{
		"missing":       {"r0 " + a, "no key for f0"},
		"twice":         {good + "f0 " + hostKey(2), "f0 twice"},
		"other case":    {good + "F0 " + hostKey(2), "f0 twice"},
		"one key":       {"r0 " + a + "\nf0 " + a, "the same host key"},
		"authority":     {good + "@cert-authority * " + a, "line 5"},
		"revoked":       {good + "@revoked f0 " + b, "line 5"},
		"hashed":        {good + "|1|x|y " + a, "line 5"},
		"pattern":       {good + "f* " + a, "line 5"},
		"with port":     {good + "[f0]:22 " + a, "line 5"},
		"not a key":     {good + "x ssh-ed25519 AAAA", "line 5"},
		"another type":  {good + "x ssh-rsa " + strings.Fields(a)[1], "line 5"},
		"leading space": {good + " f0 " + a, "line 5"},
	} {
		if err := checkKnownHosts([]byte(tc.file), "r0", "f0"); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
}

func TestOpenUsesThePlanAndTheAgentOnly(t *testing.T) {
	dir := t.TempDir()
	req := testRequest(t, "L02")
	m := testMachines()
	req.Plan.Live = &labrunner.LivePlan{KnownHosts: "keys", Probe: "probe", Volumes: []labrunner.SmokeVolume{{ID: "vol", GuestSSH: m[Guest], HostSSH: m[Host]}}}
	pin := func(id, data string) {
		path := filepath.Join(dir, id)
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		sum, err := exec.Command("sha256sum", path).Output()
		if err != nil {
			t.Fatal(err)
		}
		req.Plan.Artifacts = append(req.Plan.Artifacts, labrunner.Artifact{ID: id, Path: path, SHA256: string(sum[:64])})
	}
	pin("keys", "r0 "+hostKey(0)+"\nf0 "+hostKey(1)+"\n")
	pin("probe", "pass")
	t.Setenv("SSH_AUTH_SOCK", "")
	_, err := Open(req)
	wantRefused(t, err, "no SSH agent")
	t.Setenv("SSH_AUTH_SOCK", filepath.Join(dir, "probe"))
	_, err = Open(req)
	wantRefused(t, err, "no SSH agent")
	t.Setenv("SSH_AUTH_SOCK", fakeAgent(t))
	tr, err := Open(req)
	if err != nil {
		t.Fatal(err)
	}
	if tr.ssh != "/usr/bin/ssh" || tr.machines[Host] != m[Host] || string(tr.probe) != "pass" {
		t.Errorf("%+v", tr)
	}
	if err := tr.Close(); err != nil {
		t.Fatal(err)
	}
	third := req.Plan.Live.Volumes[0]
	third.ID, third.HostSSH.HostKeyAlias = "vol2", "f1"
	req.Plan.Live.Volumes = append(req.Plan.Live.Volumes, third)
	_, err = Open(req)
	wantRefused(t, err, "no key for f1")
	req.Volume = "all"
	_, err = Open(req)
	wantRefused(t, err, "not about one volume")
}

// begin is ledger.begin for a caller that dies before it records an end.
func begin(l ledger, r sentRecord) error {
	s, err := l.begin(r)
	if err == nil {
		s.release()
	}
	return err
}

// While one adapter's command runs, another adapter sends nothing to the volume and
// knows that it did not. After the recorded end it may.
func TestSecondAdapterWaitsForTheRecordedEnd(t *testing.T) {
	f := newFake(t, "L09", "")
	hold := filepath.Join(t.TempDir(), "hold")
	script := "#!/bin/sh\necho CALL >> '" + f.log + "'\nwhile [ ! -e '" + hold + "' ]; do sleep 0.05; done\n"
	if err := writeProgram(f.ssh, script); err != nil {
		t.Fatal(err)
	}
	second := *f.Transport
	second.ledger.step = "L10-0"
	done := make(chan error, 1)
	ctx := within(t, time.Minute)
	go func() { _, err := f.run(ctx, Guest, testCommand, nil); done <- err }()
	for len(f.calls(t)) == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	_, err := second.run(ctx, Guest, testCommand, nil)
	wantRefused(t, err, "another adapter is sending")
	if err := os.WriteFile(hold, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := second.run(ctx, Guest, testCommand, nil); err != nil {
		t.Fatal(err)
	}
	if n := len(f.calls(t)); n != 2 {
		t.Fatalf("ssh ran %d times", n)
	}
}

// A busy answer is a known end that changed nothing: a new attempt has its own
// records. Any other end stops the command for good.
func TestBusyMayBeTriedAgainWithItsOwnNumber(t *testing.T) {
	unmount := command{name: "unmount", line: "x", ends: []int{0, 32}, effects: true,
		busy: func(r Result) bool { return r.Exit == 32 && string(r.Stdout) == "busy\n" }}
	for name, tc := range map[string]struct {
		third, want string
		uncertain   bool
	}{
		"done":          {"exit 0", "sent already", false},
		"other failure": {"echo no; exit 32", "sent already", false},
		"lost":          {"echo busy; exit 255", "earlier command is unknown", true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t, "L10", "echo busy; exit 32")
			for n := 1; n <= 2; n++ {
				if r, err := f.run(within(t, time.Minute), Guest, unmount, nil); err != nil || r.Exit != 32 {
					t.Fatalf("attempt %d: %+v, %v", n, r, err)
				}
			}
			if err := writeProgram(f.ssh, "#!/bin/sh\necho CALL >> '"+f.log+"'\n"+tc.third+"\n"); err != nil {
				t.Fatal(err)
			}
			_, _ = f.run(within(t, time.Minute), Guest, unmount, nil)
			_, err := f.run(within(t, time.Minute), Guest, unmount, nil)
			if tc.uncertain {
				wantUncertain(t, err, tc.want)
			} else {
				wantRefused(t, err, tc.want)
			}
			if n := len(f.calls(t)); n != 3 {
				t.Fatalf("ssh ran %d times", n)
			}
			for _, file := range []string{"unmount", "unmount.2", "unmount.3"} {
				if _, err := os.Stat(filepath.Join(f.ledger.dir, "smoke-sent.vol.L10-0."+file+".json")); err != nil {
					t.Error(err)
				}
			}
		})
	}
}

func TestBusyIsTriedOnlySoOften(t *testing.T) {
	l := ledger{dir: t.TempDir(), volume: "vol", step: "L10-0"}
	for n := 1; ; n++ {
		s, err := l.begin(sentRecord{Command: "unmount"})
		if n > maxAttempts {
			wantRefused(t, err, "tried 20 times")
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := s.end(endedRecord{Sent: true, Exit: 32, Busy: true}); err != nil {
			t.Fatal(err)
		}
		s.release()
	}
}
