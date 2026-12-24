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

// Tests of the review of slice A1 (cw3). Those of its findings were turned
// round when these were cured.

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

// smuggled is a file that has name once for checkKnownHosts. ssh ends a name only at a
// space or a tab, so with another white space at gap its name list is longer.
func smuggled(name, gap, good, second string) string {
	return "r0 " + hostKey(0) + "\n" + name + " " + good + "\nx" + gap + strings.ReplaceAll(hostKey(2), " ", gap) + gap + "," + name + " " + second + "\n"
}

// Review 1 of A1, finding C1, cured: ssh takes a second host key for f0, so the check
// refuses the file.
func TestKnownHostsOddSpaceIsRefused(t *testing.T) {
	needKeygen(t)
	for _, gap := range []string{"\v", "\f", "\r", "\u0085", "\u00a0", "\u2003"} {
		file := smuggled("f0", gap, hostKey(1), hostKey(3))
		if err := checkKnownHosts([]byte(file), "r0", "f0"); err == nil || !strings.Contains(err.Error(), "line 3") {
			t.Errorf("%q: %v", gap, err)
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
	for range 6000 { // files with control characters are refused since C1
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
		if got := sshKeys(t, file, "f0"); len(got) != 1 {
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

// The same finding against a real server whose key is not the pinned one: with the
// hidden line ssh would run the command there, so the check must refuse that file.
func TestHiddenKeyOfAnotherServerIsRefused(t *testing.T) {
	s := startSSHD(t)
	s.must(t, "/usr/bin/ssh-add", "-q", filepath.Join(s.dir, "login"))
	tr := s.transport(t, s.port, s.known)
	pinned, server := strings.TrimSpace(s.read(t, "other.pub")), strings.TrimSpace(s.known)
	honest := "r0 " + hostKey(0) + "\nlab " + pinned + "\n"
	hidden := smuggled("lab", "\v", pinned, server) // no replacing: a key may have any two letters
	for file, runs := range map[string]bool{honest: false, hidden: true} {
		if err := checkKnownHosts([]byte(file), "r0", "lab"); (err != nil) != runs {
			t.Errorf("hidden key %v: the check says %v", runs, err)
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

// Review 1 of A1, finding C2, cured: begin looks and then writes, under a lock that is
// held until the end is recorded. Of two adapters with different commands one is
// admitted, and the other knows that nothing of its own was sent.
func TestOnlyOneOfTwoAdaptersIsAdmitted(t *testing.T) {
	for round := range 500 {
		dir, start := t.TempDir(), make(chan struct{})
		type answer struct {
			s   *sending
			err error
		}
		results := make(chan answer, 2)
		for _, step := range []string{"L09-0", "L10-0"} {
			go func() {
				<-start
				s, err := ledger{dir: dir, volume: "vol", step: step}.begin(sentRecord{Command: "change"})
				results <- answer{s, err}
			}()
		}
		close(start)
		a, b := <-results, <-results
		if a.err != nil {
			a, b = b, a
		}
		if a.err != nil || b.err == nil {
			t.Fatalf("round %d: %v, %v", round, a.err, b.err)
		}
		wantRefused(t, b.err, "another adapter is sending")
		a.s.release() // as if it died: its command has no end
		wantUncertain(t, begin(ledger{dir: dir, volume: "vol", step: "L08-0"}, sentRecord{Command: "change"}), "earlier command is unknown")
	}
}

// One command in one step is sent once, also by many adapters at once.
func TestOneCommandIsAdmittedOnce(t *testing.T) {
	for range 50 {
		l, results := ledger{dir: t.TempDir(), volume: "vol", step: "L02-0"}, make(chan error, 8)
		for range cap(results) {
			go func() { results <- begin(l, sentRecord{Command: "change"}) }()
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
	wantUncertain(t, begin(l, sentRecord{Command: "change"}), "earlier command is unknown")
	put("smoke-ended.vol2.L02-0.change.json")
	put("smoke-ended.vol.L02-0.change.json.tmp")
	put("smoke-ended.vol.L02-0.CHANGE.json")
	wantUncertain(t, begin(l, sentRecord{Command: "change"}), "earlier command is unknown")
	other := ledger{dir: dir, volume: "vol-2", step: "L03-0"}
	if err := begin(other, sentRecord{Command: "change"}); err != nil {
		t.Fatalf("another volume is stopped: %v", err)
	}
	put("smoke-ended.vol.L02-0.change.json") // created, not yet written
	wantUncertain(t, begin(l, sentRecord{Command: "change"}), "earlier command is unknown")
	if err := os.WriteFile(filepath.Join(dir, "smoke-ended.vol.L02-0.change.json"), []byte(itDid), 0o600); err != nil {
		t.Fatal(err)
	}
	l.step = "L02-0"
	wantRefused(t, begin(l, sentRecord{Command: "change"}), "sent already")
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

// Review 1 of A1, finding N1, cured: two answers that prove nothing.
func TestProbeAnswersThatNeedMoreProof(t *testing.T) {
	const probe = `{"probe":"hfs-rocky-smoke-v2",`
	// Go matches names without regard to case, and the last one wins.
	for _, two := range []string{`"uncertain_children":[42],"Uncertain_Children":[]}`, `"Uncertain_Children":[42],"uncertain_children":[]}`,
		`"uncertain_children":[42],"uncertain_children":[]}`, `"uncertain_children":[],"\u0075ncertain_children":[42]}`, `"Uncertain_Children":[]}`} {
		if probeEnded(Result{Stdout: []byte(probe + two)}) == nil {
			t.Errorf("%s proves an end", two)
		}
	}
	if err := probeEnded(Result{Stdout: []byte(probe + `"uncertain_children":[]}` + "\n")}); err != nil {
		t.Error(err)
	}
	// Status 97 means "did not run" only in the loader's own words.
	f := newFake(t, "L02", `exec sh -c "$remote"`)
	f.probe = []byte(`import subprocess, sys
subprocess.Popen(["sleep", "3"], stdin=-3, stdout=-3, stderr=-3)
print("child left")
sys.exit(97)`)
	r, err := f.RunProbe(within(t, time.Minute), 7)
	wantUncertain(t, err, "without the loader's own words")
	if string(r.Stdout) != "child left\n" {
		t.Fatalf("the probe did not run: %q %s", r.Stdout, r.Stderr)
	}
}

// Review 1 of A1, finding C3, cured: the probe, which writes, goes only to a machine
// that said it was the guest, and a later failed look takes that back.
func TestProbeNeedsALookAtTheSystem(t *testing.T) {
	system := filepath.Join(t.TempDir(), "system")
	say := func(name string) {
		if err := os.WriteFile(system, []byte(name+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f := newFake(t, "L02", `case "$remote" in *uname*) cat '`+system+`';; *) exec sh -c "$remote";; esac`)
	f.probe = []byte(`print('{"probe": "hfs-rocky-smoke-v2", "uncertain_children": []}')`)
	f.checked = map[Machine]bool{}
	stopped := func(calls int) {
		t.Helper()
		_, err := f.RunProbe(within(t, time.Minute), 7)
		wantRefused(t, err, "has not passed the look")
		if n := len(f.calls(t)); n != calls {
			t.Fatalf("ssh ran %d times, want %d", n, calls)
		}
	}
	stopped(0)
	say("FreeBSD")
	wantRefused(t, f.CheckSystem(within(t, time.Minute), Guest), "FreeBSD")
	stopped(1)
	// The other machine's look is not this one's.
	if err := f.CheckSystem(within(t, time.Minute), Host); err != nil {
		t.Fatal(err)
	}
	stopped(2)
	say("Linux")
	if err := f.CheckSystem(within(t, time.Minute), Guest); err != nil {
		t.Fatal(err)
	}
	say("FreeBSD")
	wantRefused(t, f.CheckSystem(within(t, time.Minute), Guest), "FreeBSD")
	stopped(4)
	say("Linux")
	if err := f.CheckSystem(within(t, time.Minute), Guest); err != nil {
		t.Fatal(err)
	}
	if _, err := f.RunProbe(within(t, time.Minute), 7); err != nil {
		t.Fatal(err)
	}
}

// No text of the request reaches the command line, for any probe operation.
func TestRequestTextNeverReachesTheCommandLine(t *testing.T) {
	const evil = `$(touch x)';"` + "`id`\n|&"
	for _, operation := range probeOperations {
		f := newFake(t, operation, "echo '"+probeRefusal+"'; exit 97")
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
