package sshexec

import (
	"bytes"
	"encoding/json"
	"errors"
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
	}{
		"target rocky":    {args: []string{"-target", "rocky"}},
		"target host":     {args: []string{"-target", "f3"}},
		"not enrolled":    {args: []string{"-target", "hfs-test1"}},
		"changed process": {change: func(r *cliRig) { r.put("lstart", "Tue Dec 22 10:11:13 2026\n") }},
		"rocky started":   {change: func(r *cliRig) { r.put("vms/rocky", "default uefi 4 12G - No Running (70196)") }},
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
			err := r.exercise(SystemClock{}, append([]string{"-apply", "-evidence", r.file("ev")}, c.args...)...)
			if err == nil || errors.Is(err, ErrUnknownOutcome) {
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
