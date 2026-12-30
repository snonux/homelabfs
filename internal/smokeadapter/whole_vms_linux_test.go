package smokeadapter

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// nothingDone is the executor of the made-up Stage 1: every step passes at once.
type nothingDone struct{}

func (nothingDone) Execute(context.Context, labrunner.Plan, labrunner.Step, string) error { return nil }

// madeUpStage1 writes the plan and the report of a Stage 1 in which NOTHING RAN. The driver and
// the adapter want such a pair for their candidate, and there is no passed Stage 1 yet. So a run
// with this pair says how the smoke steps work, and nothing about the candidate's Stage 1.
func madeUpStage1(t *testing.T, dir string, candidate labrunner.Artifact) (plan, report string) {
	t.Helper()
	const run = "made-up-for-a-trial-in-vms"
	script := filepath.Join(dir, "vms.sh") // for the plan's form; nothing starts it
	must(t, os.WriteFile(script, []byte("exit 1\n"), 0o600))
	helper := labrunner.Artifact{ID: "vms-helper", Path: script, Version: "made-up", SHA256: digest("exit 1\n")}
	p := labrunner.Plan{Schema: 1, RunID: run, Stage: "stage1", Created: time.Now().Add(-time.Minute), Expires: time.Now().Add(time.Hour), Profile: "made-up", PreparedGuests: true,
		Artifacts: []labrunner.Artifact{candidate, helper}, StateDir: filepath.Join(dir, "stage1-state"), EvidenceDir: filepath.Join(dir, "stage1-evidence"), PreserveFailures: true,
		Tests:     []labrunner.Selection{{Name: "nothing", Seed: 1}},
		Resources: []labrunner.Resource{{Name: "payload", Kind: "directory", Target: "hfs-test0", Location: "/var/tmp/hfs-run-" + run, MaxBytes: 1 << 20}},
		Budget:    labrunner.Budget{GuestMemoryBytes: 6 << 30, HostHeadroomBytes: 4 << 30, CPUs: 6, DiskBytes: 1 << 30, IOBytes: 1 << 20, ArtifactBytes: 1 << 20, RetentionHours: 1, RuntimeSeconds: 60, CleanupSeconds: 30, RestorationSeconds: 10}}
	for _, name := range []string{"hfs-test0", "hfs-test1", "hfs-test2", "rocky", "freebsd"} {
		p.Targets = append(p.Targets, labrunner.Target{Name: name, Host: "f3", Address: "made-up", InitialState: "Stopped", Kernel: "made-up", Packages: "made-up"})
	}
	p.Steps = []labrunner.Step{
		{ID: "preflight", Phase: "setup", Action: "driver", Artifact: candidate.ID, Contract: "prepared-lab-preflight-v1", Effects: "read-only"},
		{ID: "lab-start", Phase: "setup", Action: "start-lab", Artifact: "vms-helper", Contract: "vm-lifecycle-v1", Effects: "lifecycle"},
		{ID: "nothing", Phase: "test", Test: "nothing", Action: "driver", Artifact: candidate.ID, Args: []string{"nothing"}, Contract: "run-owned-driver-v1", Effects: "run-owned"},
		{ID: "collect", Phase: "collect", Action: "driver", Artifact: candidate.ID, Args: []string{"collect"}, Contract: "evidence-v1", Effects: "read-only"},
		{ID: "data-clean", Phase: "cleanup", Action: "driver", Artifact: candidate.ID, Args: []string{"cleanup"}, Contract: "preserve-failed-data-v1", Effects: "run-owned", Idempotent: true, AppliesAfter: []string{"nothing"}},
		{ID: "lab-stop", Phase: "cleanup", Action: "stop-lab", Artifact: "vms-helper", Contract: "vm-lifecycle-v1", Effects: "lifecycle", Idempotent: true, AppliesAfter: []string{"lab-start"}},
	}
	for i := range p.Steps {
		p.Steps[i].TimeoutSeconds, p.Steps[i].MaxAttempts = 5, 2
	}
	r, err := (labrunner.Runner{Executor: nothingDone{}, Now: time.Now}).Run(t.Context(), p, approvedByTest(t, p), false, nil)
	must(t, err)
	plan, report = filepath.Join(dir, "stage1-plan"), filepath.Join(dir, "stage1-report")
	must(t, labrunner.WriteJSON(plan, p))
	must(t, labrunner.WriteJSON(report, r))
	return plan, report
}

// The driver and the adapter take the made-up pair, for its own candidate only.
func TestMadeUpStage1(t *testing.T) {
	dir := t.TempDir()
	must(t, os.WriteFile(filepath.Join(dir, "candidate"), []byte("daemon"), 0o600))
	c := labrunner.Artifact{ID: "candidate", Path: filepath.Join(dir, "candidate"), Version: "v1", SHA256: digest("daemon")}
	plan, report := madeUpStage1(t, dir, c)
	p := labrunner.Plan{Live: &labrunner.LivePlan{Candidate: "candidate", Stage1Plan: "plan", Stage1Evidence: "report"}, Artifacts: []labrunner.Artifact{c}}
	for id, path := range map[string]string{"plan": plan, "report": report} {
		raw, err := os.ReadFile(path) //nolint:gosec // this test's own files
		must(t, err)
		p.Artifacts = append(p.Artifacts, labrunner.Artifact{ID: id, Path: path, Version: "made-up", SHA256: digest(string(raw))})
	}
	must(t, p.VerifyStage1())
	p.Artifacts[0].SHA256 = digest("another daemon")
	if p.VerifyStage1() == nil {
		t.Error("it is good for another candidate")
	}
}

// approvedByTest is the approval of a plan for throwaway VMs. No person stands behind it.
func approvedByTest(t *testing.T, p labrunner.Plan) labrunner.Approval {
	t.Helper()
	h, err := p.Hash()
	must(t, err)
	return labrunner.Approval{PlanHash: h, Operator: "TestWholeRunThreeVMs", ApprovedAt: time.Now(), Statement: "I approve this exact plan"}
}

// A whole smoke run on three FreeBSD VMs and a Rocky VM, as an operator starts it: the runner
// with the built driver and the built adapter does preflight, create, L01 to L09, collect and
// the clean L10, which removes the volume from all three nodes. Only the Stage 1 is made up.
func TestWholeRunThreeVMs(t *testing.T) {
	vms := newFormedVMs(t)
	v, dir := vms.volume, t.TempDir()
	v.GuestSSH = byWireAddress(t, v.GuestSSH, vms.trial.Addresses[v.Guest])
	for i, name := range v.Replicas {
		v.ReplicaSSH[i] = byWireAddress(t, v.ReplicaSSH[i], vms.trial.Addresses[name])
		if name == v.Owner {
			v.HostSSH = v.ReplicaSSH[i]
		}
	}
	places := "ls -d " + labrunner.SmokeHostRoot + "/* " + labrunner.SmokeFormedRoot + "/*"
	before := map[Machine]string{}
	nodes := []Machine{Host}
	for name := range otherReplicas(v) {
		nodes = append(nodes, replicaOn(name))
	}
	for _, m := range nodes {
		before[m] = vms.read(t, m, places)
	}

	p := labrunner.Plan{Schema: 1, RunID: vms.trial.RunID, Stage: "stage2", Profile: "live-smoke", PreserveFailures: true, StateDir: filepath.Join(dir, "state"), EvidenceDir: filepath.Join(dir, "evidence"),
		Created: time.Now().Add(-time.Minute), Expires: time.Now().Add(4 * time.Hour),
		Budget:    labrunner.Budget{IOBytes: 16 << 20, HostHeadroomBytes: 256 << 20, DiskBytes: 32 << 20, ArtifactBytes: 64 << 20, RetentionHours: 1, RuntimeSeconds: 6 * 3600, CleanupSeconds: 3600},
		Targets:   []labrunner.Target{{Name: v.Guest, Host: v.Owner, Address: v.GuestSSH.Address, InitialState: "Running", Kernel: vms.kernel, Packages: vms.packages}},
		Resources: []labrunner.Resource{{Name: v.ID, Kind: "smoke-volume", Target: v.Guest, Location: v.GuestMount, MaxBytes: v.MaxBytes}},
		Live: &labrunner.LivePlan{Driver: "driver", Adapter: "adapter", Probe: "probe", Candidate: "candidate", KnownHosts: "keys", Stage1Plan: "stage1-plan", Stage1Evidence: "stage1-report", DeploymentEvidence: "deployment",
			Volumes: []labrunner.SmokeVolume{v}, MaxOperations: 1000, MinFreeBytes: 256 << 20, UID: 21001, GID: 21001, DeniedUID: 21002, GuestWrites: true, FailedRun: true, ReplicaInspect: true, DaemonFacts: true}}
	for i := range 9 {
		p.Tests = append(p.Tests, labrunner.Selection{Name: "L0" + string(rune('1'+i)), Seed: int64(i + 1)})
	}
	pin := func(id, path, version string) {
		raw, err := os.ReadFile(path) //nolint:gosec // this test's own files
		must(t, err)
		p.Artifacts = append(p.Artifacts, labrunner.Artifact{ID: id, Path: path, Version: version, SHA256: digest(string(raw))})
	}
	version := strings.TrimSpace(vms.read(t, Host, daemonBinary+" -version"))
	pin("candidate", vms.trial.Candidate, version)
	stage1, report := madeUpStage1(t, dir, p.Artifacts[0])
	pin("stage1-plan", stage1, "made-up")
	pin("stage1-report", report, "made-up")
	for id, text := range map[string]string{"keys": vms.known, "probe": vms.probe} {
		must(t, os.WriteFile(filepath.Join(dir, id), []byte(text), 0o600))
		pin(id, filepath.Join(dir, id), "v1")
	}
	for _, id := range []string{"driver", "adapter"} {
		if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", filepath.Join(dir, id), "../../cmd/hfs-smoke-"+id).CombinedOutput(); err != nil { //nolint:gosec // two fixed names
			t.Fatalf("%v\n%s", err, out)
		}
		pin(id, filepath.Join(dir, id), "v1")
	}
	machines, err := authorizedMachines(p)
	must(t, err)
	must(t, labrunner.WriteJSON(filepath.Join(dir, "deployment"), authorization{authorizationSchema, p.RunID, candidate(p).SHA256, machines}))
	pin("deployment", filepath.Join(dir, "deployment"), "v1")
	p.Steps = labrunner.SmokeSteps(p, 900) // the VMs are emulated
	must(t, os.Mkdir(p.StateDir, 0o700))

	got, err := (labrunner.Runner{Executor: labrunner.ProcessExecutor{}, Now: time.Now}).Run(t.Context(), p, approvedByTest(t, p), false, nil)
	for _, s := range got.Results {
		r := lastReceipt(t, filepath.Join(p.EvidenceDir, s.ID+".log"))
		t.Logf("%s %s in %v: %q %s %s", s.ID, s.Status, s.Finished.Sub(s.Started).Round(time.Second), r.Checks, r.Message, s.Message)
		if s.Status != "passed" {
			t.Logf("%s", r.Evidence)
		}
		if strings.HasPrefix(s.ID, "L10") && (!r.VolumeDeleted || !r.NoResidue || !r.ClientsStopped) {
			t.Errorf("the clean L10 left something: %+v", r)
		}
	}
	if err != nil || !got.Success || !got.Complete || len(got.Results) != len(p.Steps) {
		t.Fatalf("the run: %v, %s", err, got.Summary)
	}
	for _, m := range nodes { // the volume is gone, and all that was there before is not
		after := strings.Fields(vms.read(t, m, places))
		for _, old := range strings.Fields(before[m]) {
			if !slices.Contains(after, old) {
				t.Errorf("%v: %s is gone too", m, old)
			}
		}
		if text := strings.Join(after, " "); strings.Contains(text, v.ID) || strings.Contains(text, labrunner.SmokeControlDir(p.RunID, v.ID)) {
			t.Errorf("%v still has the volume: %s", m, text)
		}
	}
}

// byWireAddress makes a VM's ssh port, which QEMU forwards from the loopback, reachable at the
// VM's own address on the wire between the VMs, which this machine is not on. A plan must name
// one address for each machine, and none of the controller's loopback.
func byWireAddress(t *testing.T, e labrunner.SmokeSSH, address string) labrunner.SmokeSSH {
	t.Helper()
	behind := net.JoinHostPort(e.Address, strconv.Itoa(e.Port))
	if out, err := exec.CommandContext(t.Context(), "ip", "address", "add", address+"/32", "dev", "lo").CombinedOutput(); err != nil { //nolint:gosec // an address of vm.sh
		t.Fatalf("%s: %v: %s", address, err, out)
	}
	t.Cleanup(func() { _ = exec.Command("ip", "address", "del", address+"/32", "dev", "lo").Run() }) //nolint:gosec // the one above
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", net.JoinHostPort(address, strconv.Itoa(e.Port)))
	must(t, err)
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			from, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = from.Close() }()
				to, err := net.Dial("tcp", behind)
				if err != nil {
					return
				}
				defer func() { _ = to.Close() }()
				go func() {
					_, _ = io.Copy(to, from)
					_ = to.(*net.TCPConn).CloseWrite()
				}()
				_, _ = io.Copy(from, to)
			}()
		}
	}()
	e.Address = address
	return e
}

// lastReceipt is the last receipt in a step's log, which begins with the driver's JSON.
func lastReceipt(t *testing.T, path string) labrunner.SmokeReceipt {
	t.Helper()
	raw, err := os.ReadFile(path) //nolint:gosec // this test's own file
	if err != nil {
		return labrunner.SmokeReceipt{} // the step did not begin
	}
	var last labrunner.SmokeReceipt
	for line := range strings.Lines(string(raw)) {
		var r labrunner.SmokeReceipt
		if json.Unmarshal([]byte(line), &r) == nil {
			last = r
		}
	}
	return last
}
