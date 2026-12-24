package sshexec

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"git.buetow.org/homelabfs/internal/fencebroker/filestore"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker"
)

// cliRig runs the real command line against the simulated host.
type cliRig struct {
	*host
	work string
	out  bytes.Buffer
}

func newCLI(t *testing.T) *cliRig {
	t.Helper()
	r := &cliRig{host: newHost(t), work: t.TempDir()}
	cfg := testConfig()
	known, err := filepath.Abs("../../../docs/lab/f3-host-known_hosts")
	if err != nil {
		t.Fatal(err)
	}
	cfg.SSH.KnownHosts = known
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.file("config"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *cliRig) file(name string) string { return filepath.Join(r.work, name) }

func (r *cliRig) cli(c fencebroker.Clock, args ...string) error {
	r.out.Reset()
	return cli{out: &r.out, clock: c, client: func(SSH) *Client { return r.client }}.run(r.t.Context(), args)
}

func (r *cliRig) preflight() {
	r.t.Helper()
	if err := r.cli(SystemClock{}, "preflight", "-config", r.file("config"), "-out", r.file("enrolment")); err != nil {
		r.t.Fatal(err)
	}
}

func (r *cliRig) exercise(c fencebroker.Clock, extra ...string) error {
	return r.cli(c, append([]string{"exercise", "-config", r.file("config"), "-enrolment", r.file("enrolment"), "-run", "s15-r1", "-target", "hfs-test0"}, extra...)...)
}

func (r *cliRig) result() (res ExerciseResult) {
	r.t.Helper()
	raw, err := os.ReadFile(r.file("ev/result.json"))
	if err != nil {
		r.t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		r.t.Fatal(err)
	}
	return res
}

func TestExerciseDryRunThenApply(t *testing.T) {
	t.Parallel()
	r := newCLI(t)
	r.preflight()
	if err := r.cli(SystemClock{}, "preflight", "-config", r.file("config"), "-out", r.file("enrolment")); !errors.Is(err, os.ErrExist) {
		t.Fatalf("enrolment overwritten: %v", err)
	}
	if err := r.exercise(SystemClock{}); err != nil || !strings.Contains(r.out.String(), "Nothing was changed") {
		t.Fatalf("dry run: %v %s", err, r.out.String())
	}
	r.wantNoStop()
	if err := r.exercise(SystemClock{}, "-apply", "-evidence", r.file("ev")); err != nil {
		t.Fatal(err)
	}
	if res := r.result(); res.Outcome != OutcomeStopped || res.FenceProof || res.Attempts != 1 || res.LaunchGuard != noGuard {
		t.Fatalf("result %+v", res)
	}
	journal, err := os.ReadFile(r.file("ev/journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	last := -1
	for _, step := range []string{`"arm"`, `"running"`, `"stop"`, `"observe"`, `"end-STOPPED"`} {
		i := bytes.Index(journal, []byte(`"step":`+step))
		if i <= last {
			t.Fatalf("step %s out of order in %s", step, journal)
		}
		last = i
	}
	if err := r.exercise(SystemClock{}, "-apply", "-evidence", r.file("ev")); !errors.Is(err, os.ErrExist) {
		t.Fatalf("evidence reused: %v", err)
	}
}

// The dry run rechecks the live guest: one that restarted, or is gone, since
// its enrolment must not be reported as matching.
func TestDryRunRefusesAChangedProcess(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*cliRig)
		want   string
	}{
		"other start": {func(r *cliRig) { r.put("lstart", "Tue Dec 22 10:11:13 2026\n") }, "changed since enrolment"},
		"other pid": {func(r *cliRig) {
			r.tamper = func(_, reply string) string { return strings.Replace(reply, "\nstate=4242\n", "\nstate=4343\n", 1) }
		}, "changed since enrolment"},
		"stopped": {func(r *cliRig) { r.put("vms/hfs-test0", stoppedRow) }, `"start" reported 0 times`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newCLI(t)
			r.preflight()
			c.change(r)
			err := r.exercise(SystemClock{})
			if !errors.Is(err, ErrPreflight) || !strings.Contains(err.Error(), c.want) || r.out.Len() != 0 {
				t.Fatalf("err %v, output %q", err, r.out.String())
			}
			r.wantNoStop()
		})
	}
}

func TestExerciseEndsUnknown(t *testing.T) {
	for name, c := range map[string]struct {
		file  string
		calls int
	}{"hung guest": {"hang", 1}, "stop fails": {"stop-fails", 3}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newCLI(t)
			r.preflight()
			r.put(c.file, "")
			if err := r.exercise(&fastClock{}, "-apply", "-evidence", r.file("ev")); !errors.Is(err, ErrUnknownOutcome) {
				t.Fatalf("err %v", err)
			}
			if res := r.result(); res.Outcome != OutcomeUnknown || res.FenceProof || res.Attempts != c.calls {
				t.Fatalf("result %+v", res)
			}
			if got := r.get("calls"); got != strings.Repeat("vm stop hfs-test0\n", c.calls) {
				t.Fatalf("calls %q", got)
			}
		})
	}
}

// Everything that is not the enrolled, running guest stops the exercise
// before the first signal.
func TestExerciseRefusesBeforeTheFirstStop(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*cliRig)
		args   []string
		want   string
	}{
		"target rocky":    {args: []string{"-target", "rocky"}},
		"target host":     {args: []string{"-target", "f3"}},
		"not enrolled":    {args: []string{"-target", "hfs-test1"}},
		"changed process": {change: func(r *cliRig) { r.put("lstart", "Tue Dec 22 10:11:13 2026\n") }},
		// The negative control: a broken observer is noticed on the running guest.
		"observer lost continuity":   {change: lie("continuous=yes", "continuous=no"), want: "running guest observed"},
		"observer sees no domain":    {change: lie("no_domain=no", "no_domain=yes"), want: "running guest observed"},
		"observer sees no VM":        {change: lie("no_replacement=no", "no_replacement=yes"), want: "running guest observed"},
		"observer sees an exit":      {change: lie("exited=no\ncontinuous=yes\nstatus=-\nstopped=0", "exited=yes\ncontinuous=yes\nstatus=1\nstopped=1"), want: "running guest observed"},
		"zq3 launch without vm list": {change: func(r *cliRig) { r.put("processes", " 5100 4: hfs-zq3-r2 (4)\n"); r.put("vmm/hfs-zq3-r2", "") }},
		"autostart enabled":          {change: func(r *cliRig) { r.put("vms/hfs-test0", "hfslab bhyveload 2 2G - Yes [1] Running (4242)") }, want: "autostart"},
		"rocky started":              {change: func(r *cliRig) { r.put("vms/rocky", "default uefi 4 12G - No Running (70196)") }},
		"host key changed": {change: func(r *cliRig) {
			raw, err := os.ReadFile(r.file("config"))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(r.file("hosts"), []byte("f3 ssh-ed25519 AAAA\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			var cfg Config
			if err := json.Unmarshal(raw, &cfg); err != nil {
				t.Fatal(err)
			}
			cfg.SSH.KnownHosts = r.file("hosts")
			if raw, err = json.Marshal(cfg); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(r.file("config"), raw, 0o600); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newCLI(t)
			r.preflight()
			if c.change != nil {
				c.change(r)
			}
			err := r.exercise(&fastClock{}, append([]string{"-apply", "-evidence", r.file("ev")}, c.args...)...)
			if err == nil || errors.Is(err, ErrUnknownOutcome) || c.want != "" && !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err %v", err)
			}
			r.wantNoStop()
		})
	}
	r := newCLI(t)
	r.preflight()
	if err := r.exercise(SystemClock{}, "-apply"); err == nil {
		t.Fatal("-apply without -evidence accepted")
	}
}

// lie changes one fact in every observe reply.
func lie(from, to string) func(*cliRig) {
	return func(r *cliRig) {
		r.tamper = func(command, reply string) string {
			if strings.HasPrefix(command, "observe ") {
				return strings.Replace(reply, "\n"+from+"\n", "\n"+to+"\n", 1)
			}
			return reply
		}
	}
}

// The guest's process exited but its vmm context stays: not STOPPED.
func TestExerciseIsUnknownWhileADomainRemains(t *testing.T) {
	t.Parallel()
	r := newCLI(t)
	r.preflight()
	r.put("keep-context", "")
	if err := r.exercise(&fastClock{}, "-apply", "-evidence", r.file("ev")); !errors.Is(err, ErrUnknownOutcome) {
		t.Fatalf("err %v", err)
	}
	journal, err := os.ReadFile(r.file("ev/journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(journal, []byte(`"exited":true`)) || r.result().Outcome != OutcomeUnknown {
		t.Fatalf("result %+v\n%s", r.result(), journal)
	}
}

// A complete positive reply that arrives after the 120 s does not count.
func TestExerciseIgnoresALatePositiveReply(t *testing.T) {
	t.Parallel()
	r := newCLI(t)
	r.preflight()
	c := &fastClock{}
	late := false
	r.tamper = func(command, reply string) string {
		if strings.HasPrefix(command, "observe ") && strings.Contains(reply, "\nexited=yes\n") {
			c.skew += fencebroker.TotalBudget
			late = true
		}
		return reply
	}
	if err := r.exercise(c, "-apply", "-evidence", r.file("ev")); !errors.Is(err, ErrUnknownOutcome) || !late {
		t.Fatalf("err %v, late reply seen: %v", err, late)
	}
}

// The check reports every finding, fails when one does and changes nothing.
func TestStoreCheckCommand(t *testing.T) {
	var out bytes.Buffer
	c := cli{out: &out, host: filestore.Host{
		Mount:      func(string) (filestore.Mount, error) { return filestore.Mount{}, errors.New("no dataset") },
		Properties: func(context.Context, string, []string) (map[string]string, error) { return nil, errors.New("no zfs") },
	}}
	dir := t.TempDir()
	if err := c.run(t.Context(), []string{"store-check", "-store", dir, "-copy", dir + "/copy"}); !errors.Is(err, filestore.ErrInstall) {
		t.Errorf("empty directory: %v", err)
	}
	for _, line := range []string{"FAIL  store: directory guard: ", "FAIL  copy: root directory: ", "FAIL  store: own dataset (): no dataset", "FAIL  records: readable: "} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("no %q in:\n%s", line, &out)
		}
	}
	if names, err := os.ReadDir(dir); err != nil || len(names) != 0 {
		t.Errorf("created %v, %v", names, err)
	}
	for _, args := range [][]string{{"store-check"}, {"store-check", "-store", dir}, {"store-check", "-store", dir, "-copy", dir, "-install"}} {
		if err := c.run(t.Context(), args); err == nil || errors.Is(err, filestore.ErrInstall) {
			t.Errorf("%q: %v", args, err)
		}
	}
}

// The check prints what is installed: no other look does after the installation.
func TestStoreCheckShowsTheProgramsDigests(t *testing.T) {
	t.Parallel()
	helper, err := os.ReadFile("hfs-fence-host.sh")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("a build"))
	build := "ok    program bin/hfs-fence: SHA-256 " + hex.EncodeToString(sum[:]) + "\n"
	for name, c := range map[string]struct {
		helper, program []byte
		differs         bool
		want            string
	}{
		"nothing yet":    {nil, nil, false, "none  program bin/hfs-fence-host: not installed\nnone  program bin/hfs-fence: not installed\n"},
		"this one":       {helper, []byte("a build"), false, "ok    program bin/hfs-fence-host: SHA-256 " + HelperSHA256() + "\n" + build},
		"another helper": {[]byte("a build"), []byte("a build"), true, "FAIL  program bin/hfs-fence-host: SHA-256 " + hex.EncodeToString(sum[:]) + ", this program's helper is " + HelperSHA256() + "\n" + build},
	} {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, "bin"), 0o700); err != nil {
			t.Fatal(err)
		}
		for file, b := range map[string][]byte{"hfs-fence-host": c.helper, "hfs-fence": c.program} {
			if b != nil {
				writeProgram(t, filepath.Join(dir, "bin", file), string(b), 0o500)
			}
		}
		var out bytes.Buffer
		if differs, err := (cli{out: &out}).programs(dir); err != nil || differs != c.differs || out.String() != c.want {
			t.Errorf("%s: %v %v\n%s", name, differs, err, &out)
		}
	}
}
