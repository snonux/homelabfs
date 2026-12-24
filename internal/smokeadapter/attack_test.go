package smokeadapter

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// Tests of the review of slice A1 (cw3). A name that ends in Today holds a finding
// as it is now: turn it round when the finding is fixed.

// sshKeys are the keys that OpenSSH itself finds for name in a known_hosts file.
func sshKeys(t *testing.T, file, name string) []string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(path, []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _ := exec.Command("/usr/bin/ssh-keygen", "-F", name, "-f", path).Output() // status 1: none
	var keys []string
	for line := range strings.Lines(string(out)) {
		if i := strings.LastIndex(line, "ssh-ed25519 "); i >= 0 && !strings.HasPrefix(line, "#") {
			keys = append(keys, strings.Fields(line[i:])[1])
		}
	}
	return keys
}

func keyOf(n byte) string { return strings.Fields(hostKey(n))[1] }

func needKeygen(t *testing.T) {
	t.Helper()
	if _, err := os.Stat("/usr/bin/ssh-keygen"); err != nil {
		missing(t, err.Error())
	}
}

// smuggled is a file that names f0 once for checkKnownHosts. ssh ends a name only at a
// space or a tab, so with another white space at gap its name list is longer.
func smuggled(gap, good, second string) string {
	return "r0 " + hostKey(0) + "\nf0 " + good + "\nx" + gap + strings.ReplaceAll(hostKey(2), " ", gap) + gap + ",f0 " + second + "\n"
}

// REVIEW A1, finding C1: ssh takes a second host key for f0 that the check never sees.
func TestKnownHostsOddSpaceHidesASecondKeyToday(t *testing.T) {
	needKeygen(t)
	for _, gap := range []string{"\v", "\f", "\r", "\u0085", "\u00a0", "\u2003"} {
		file := smuggled(gap, hostKey(1), hostKey(3))
		if err := checkKnownHosts([]byte(file), "r0", "f0"); err != nil {
			t.Errorf("%q is refused now: %v", gap, err)
		}
		if got, want := sshKeys(t, file, "f0"), []string{keyOf(1), keyOf(3)}; !slices.Equal(got, want) {
			t.Errorf("%q: ssh finds %q, want %q", gap, got, want)
		}
	}
}

// With nothing but spaces and tabs between fields, a file that the check accepts has
// for ssh no more than the one key for each alias that the check saw.
func TestKnownHostsCheckAgreesWithSSH(t *testing.T) {
	needKeygen(t)
	rng := rand.New(rand.NewPCG(1, 4))
	pick := func(from ...string) string { return from[rng.IntN(len(from))] }
	accepted := 0
	for range 4000 {
		var b strings.Builder
		b.WriteString("r0 " + hostKey(0) + pick("\n", "\r\n", " c\n"))
		for range 1 + rng.IntN(3) {
			b.WriteString(pick("", "", "", "", "#", " ", "\t", "@revoked ", "\ufeff", "\x00", "!") +
				pick("f0", "f0", "F0", "f0,x", "x,f0", "x,,f0", ",f0", "f0,", "xf0", "f0.", "f0\x00", "f*", "?0", "[f0]:22", "!f0", "x", "f0,f0", "x\\,f0", "\"f0\"") +
				pick(" ", " ", "\t", "  ", " \t", "\n") + pick(hostKey(1), hostKey(1), hostKey(2), strings.ToUpper(hostKey(1)), strings.TrimSuffix(hostKey(1), "=")) +
				pick("", "", " f0", "\t#", "\\", "\x00", ",f0") + pick("\n", "\n", "\r\n", "\\\n", "\n\n", ""))
		}
		file := b.String()
		if checkKnownHosts([]byte(file), "r0", "f0") != nil {
			continue
		}
		accepted++
		if accepted > 400 {
			break
		}
		// A NUL ends a line for ssh: then it finds nothing, and connects to nothing.
		if got := sshKeys(t, file, "f0"); len(got) > 1 || len(got) == 0 && !strings.Contains(file, "\x00") {
			t.Fatalf("accepted, but ssh finds %q in %q", got, file)
		}
		if got := sshKeys(t, file, "r0"); !slices.Equal(got, []string{keyOf(0)}) {
			t.Fatalf("accepted, but ssh finds %q for r0 in %q", got, file)
		}
	}
	if accepted < 100 {
		t.Fatalf("only %d files accepted", accepted)
	}
}

// The same finding against a real server: its key is not the pinned one, the check
// passes, and the command runs there.
func TestHiddenKeyReachesAnotherServerToday(t *testing.T) {
	s := startSSHD(t)
	s.must(t, "/usr/bin/ssh-add", "-q", filepath.Join(s.dir, "login"))
	tr := s.transport(t, s.port, s.known)
	pinned, server := strings.TrimSpace(s.read(t, "other.pub")), strings.TrimSpace(s.known)
	honest := "r0 " + hostKey(0) + "\nlab " + pinned + "\n"
	hidden := strings.ReplaceAll(smuggled("\v", pinned, server), "f0", "lab")
	for file, runs := range map[string]bool{honest: false, hidden: true} {
		if err := checkKnownHosts([]byte(file), "r0", "lab"); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(tr.knownHosts(), []byte(file), 0o600); err != nil {
			t.Fatal(err)
		}
		c := s.touch(fmt.Sprintf("hidden%v", runs), "")
		c.effects = false
		if _, err := tr.run(within(t, time.Minute), Guest, c, nil); (err == nil) != runs || s.ran(c.name) != runs {
			t.Errorf("hidden key %v: ran %v, %v", runs, s.ran(c.name), err)
		}
	}
}

// ssh itself, asked what the adapter's arguments mean, names no source but ours.
func TestEffectiveSSHSettings(t *testing.T) {
	if _, err := os.Stat(sshProgram); err != nil {
		missing(t, err.Error())
	}
	f := newFake(t, "L02", "exit 0")
	e := f.machines[Host]
	e.HostKeyAlias = "none" // valid in a plan, and must stay a name
	args := append([]string{"-G"}, f.argv(e, "remote-line")...)
	cmd := exec.Command(sshProgram, args...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C", "SSH_AUTH_SOCK=" + f.agent}
	raw, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, raw)
	}
	got := map[string]string{}
	for line := range strings.Lines(string(raw)) {
		k, v, _ := strings.Cut(strings.TrimSpace(line), " ")
		got[k] = strings.TrimSpace(got[k] + " " + v)
	}
	for k, want := range map[string]string{
		"hostname": e.Address, "user": e.User, "port": "2222", "hostkeyalias": "none",
		"identityfile": "none", "globalknownhostsfile": "none", "userknownhostsfile": f.knownHosts(),
		"batchmode": "yes", "clearallforwardings": "yes", "forwardagent": "no", "forwardx11": "no", "enablesshkeysign": "no",
		"hostbasedauthentication": "no", "gssapiauthentication": "no", "preferredauthentications": "publickey",
		"connectionattempts": "1", "serveraliveinterval": "5", "loglevel": "ERROR", "sessiontype": "default",
		"nohostauthenticationforlocalhost": "no", "addkeystoagent": "false", "controlmaster": "false", "tunnel": "false",
		"stricthostkeychecking": "true", "updatehostkeys": "false", "verifyhostkeydns": "false", "canonicalizehostname": "false",
	} {
		if got[k] != want {
			t.Errorf("%s is %q, want %q", k, got[k], want)
		}
	}
	for _, k := range []string{"proxycommand", "proxyjump", "knownhostscommand", "pkcs11provider", "certificatefile", "revokedhostkeys", "identityagent",
		"localforward", "remoteforward", "dynamicforward", "sendenv", "setenv", "controlpath", "localcommand", "remotecommand", "bindaddress", "bindinterface", "include"} {
		if v, ok := got[k]; ok && v != "none" {
			t.Errorf("%s is set: %q", k, v)
		}
	}
}

// REVIEW A1, finding C2: begin looks and then writes. Two adapters with different
// commands can both look before either writes, and both then send to one volume.
func TestTwoAdaptersCanBothSendToday(t *testing.T) {
	for round := range 2000 {
		dir, start, results := t.TempDir(), make(chan struct{}), make(chan error, 2)
		for _, step := range []string{"L09-0", "L10-0"} {
			go func() {
				<-start
				results <- ledger{dir: dir, volume: "vol", step: step}.begin(sentRecord{Command: "change"})
			}()
		}
		close(start)
		if a, b := <-results, <-results; a == nil && b == nil {
			t.Logf("both were admitted in round %d", round)
			return
		}
	}
	t.Error("never both: is there a lock now?")
}

// One command in one step is sent once, also by many adapters at once.
func TestOneCommandIsAdmittedOnce(t *testing.T) {
	for range 50 {
		l, results := ledger{dir: t.TempDir(), volume: "vol", step: "L02-0"}, make(chan error, 8)
		for range cap(results) {
			go func() { results <- l.begin(sentRecord{Command: "change"}) }()
		}
		admitted := 0
		for range cap(results) {
			if <-results == nil {
				admitted++
			}
		}
		if admitted != 1 {
			t.Fatalf("%d adapters were admitted", admitted)
		}
	}
}

// Whatever a crash leaves of the two files, a command without a complete start or
// end is never sent again, and volumes with similar names stay apart.
func TestLedgerAfterACrash(t *testing.T) {
	dir := t.TempDir()
	put := func(name string) {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put("smoke-sent.vol.L02-0.change.json") // created, not yet written
	l := ledger{dir: dir, volume: "vol", step: "L03-0"}
	wantUncertain(t, l.begin(sentRecord{Command: "change"}), "earlier command is unknown")
	put("smoke-ended.vol2.L02-0.change.json")
	put("smoke-ended.vol.L02-0.change.json.tmp")
	put("smoke-ended.vol.L02-0.CHANGE.json")
	wantUncertain(t, l.begin(sentRecord{Command: "change"}), "earlier command is unknown")
	other := ledger{dir: dir, volume: "vol-2", step: "L03-0"}
	if err := other.begin(sentRecord{Command: "change"}); err != nil {
		t.Fatalf("another volume is stopped: %v", err)
	}
	put("smoke-ended.vol.L02-0.change.json")
	l.step = "L02-0"
	wantRefused(t, l.begin(sentRecord{Command: "change"}), "sent already")
}

// An end is certified only when ssh ended by itself with a listed status and all it
// printed was kept, whatever else happened on the way.
func TestAlmostKnownEnds(t *testing.T) {
	for name, tc := range map[string]struct{ body, want string }{
		"listed status, too much output":     {"head -c 300000 /dev/zero; exit 3", "bytes of output"},
		"listed status in a killed ssh":      {"(sleep 0.2; kill -9 $$) & exec sleep 9", "killed"},
		"terminated ssh":                     {"kill -15 $$; sleep 5", "terminated"},
		"status 0 with stdin left":           {"exec 0<&-; exit 255", "status 255"},
		"status beyond a byte":               {"exit 259", ""}, // 259 is 3
		"status 125: timeout itself failed":  {"exit 125", "status 125"},
		"status 126: remote shell said no":   {"exit 126", "status 126"},
		"status 143: remote command stopped": {"exit 143", "status 143"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFake(t, "L02", tc.body)
			_, err := f.run(within(t, time.Minute), Guest, testCommand, []byte(strings.Repeat("x", 1<<20)))
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			wantUncertain(t, err, tc.want)
			if _, err := os.Stat(filepath.Join(f.ledger.dir, "smoke-ended.vol.L02-0.change.json")); err == nil {
				t.Error("its end is on record")
			}
		})
	}
}

func TestProbeReportsThatProveNothing(t *testing.T) {
	const probe = `"probe":"hfs-rocky-smoke-v2"`
	for _, out := range []string{
		`{` + probe + `,"uncertain_children":null}`, `{` + probe + `,"uncertain_children":[null]}`, `{` + probe + `,"uncertain_children":[0]}`,
		`{` + probe + `,"uncertain_children":{}}`, `{` + probe + `,"uncertain_children":""}`, `{` + probe + `,"uncertain_children":["7"]}`,
		`{` + probe + `,"nfs":{"uncertain_children":[]}}`, `{"probe":"hfs-rocky-smoke-v1","uncertain_children":[]}`, `{"uncertain_children":[]}`,
		`{` + probe + `,"uncertain_children":[]}{}`, `{` + probe + `,"uncertain_children":[]} x`, `motd {` + probe + `,"uncertain_children":[]}`,
		`[{` + probe + `,"uncertain_children":[]}]`, `{` + probe + `,"uncertain_children":[]`, `null`, ``,
	} {
		for _, exit := range []int{0, 10} {
			if probeEnded(Result{Stdout: []byte(out), Exit: exit}) == nil {
				t.Errorf("status %d with %s proves an end", exit, out)
			}
		}
	}
}

// REVIEW A1, finding N1: two answers that the check believes and need not. The
// pinned probe gives neither.
func TestProbeAnswersBelievedWithoutProofToday(t *testing.T) {
	// Go matches names without regard to case, and the last one wins.
	two := `{"probe":"hfs-rocky-smoke-v2","uncertain_children":[42],"Uncertain_Children":[]}`
	if probeEnded(Result{Stdout: []byte(two)}) != nil {
		t.Error("a second list no longer hides the first")
	}
	// Status 97 means "did not run", also when the output says that it did.
	f := newFake(t, "L02", `exec sh -c "$remote"`)
	f.probe = []byte(`import subprocess, sys
subprocess.Popen(["sleep", "3"], stdin=-3, stdout=-3, stderr=-3)
print("child left")
sys.exit(97)`)
	r, err := f.RunProbe(within(t, time.Minute), 7)
	wantRefused(t, err, "did not run")
	if string(r.Stdout) != "child left\n" {
		t.Fatalf("the probe did not run: %q %s", r.Stdout, r.Stderr)
	}
}

// REVIEW A1, finding C3: nothing makes a caller compare the system first. The probe,
// which writes, goes to a machine that never said it was the guest.
func TestProbeIsSentWithoutLookingAtTheSystemToday(t *testing.T) {
	f := newFake(t, "L02", `case "$remote" in *uname*) echo FreeBSD;; *) exit 0;; esac`)
	_, err := f.RunProbe(within(t, time.Minute), 7)
	wantUncertain(t, err, "without a report")
	if calls := f.calls(t); len(calls) != 1 || strings.Contains(strings.Join(calls[0], " "), "uname") {
		t.Fatalf("%q", calls)
	}
	f = newFake(t, "L03", `case "$remote" in *uname*) echo FreeBSD;; *) exit 0;; esac`)
	wantRefused(t, f.CheckSystem(within(t, time.Minute), Guest), "FreeBSD")
	if _, err := f.RunProbe(within(t, time.Minute), 7); !isUncertain(err) || len(f.calls(t)) != 2 {
		t.Errorf("a failed look stops the probe now: %v", err)
	}
}

// No text of the request reaches the command line, for any probe operation.
func TestRequestTextNeverReachesTheCommandLine(t *testing.T) {
	const evil = `$(touch x)';"` + "`id`\n|&"
	for _, operation := range probeOperations {
		f := newFake(t, operation, "exit 97")
		f.req.PlanHash, f.req.OracleDigest, f.req.Plan.RunID, f.req.Step.Contract = evil, evil, evil, evil
		f.req.Step.Args = []string{evil}
		f.req.Plan.Live = &labrunner.LivePlan{Volumes: []labrunner.SmokeVolume{{ID: evil, GuestMount: evil, Owner: evil}}}
		_, err := f.RunProbe(within(t, time.Minute), 7)
		wantRefused(t, err, "did not run")
		line := strings.Join(f.calls(t)[0], "\n")
		if strings.Contains(line, "touch x") || strings.Contains(line, "`id`") {
			t.Errorf("%s: %s", operation, line)
		}
		raw, err := os.ReadFile(filepath.Join(f.ledger.dir, "smoke-sent.vol."+operation+"-0.probe.json"))
		if operation == "L01" {
			if err == nil {
				t.Error("the read L01 is on record as a command with effects")
			}
			continue
		}
		var sent sentRecord
		if err != nil || json.Unmarshal(raw, &sent) != nil || sent.Machine != "guest" || len(sent.StdinSHA256) != 64 {
			t.Errorf("%s: %s, %v", operation, raw, err)
		}
	}
}
