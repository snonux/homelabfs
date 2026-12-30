package smokeadapter

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// formedVMs are three FreeBSD VMs and a Rocky VM on which no volume of this run is yet, and the
// plan's volume on them. The etcd is that of internal/daemoncli, whose test starts the ones here.
type formedVMs struct {
	trial    vmTrial
	volume   labrunner.SmokeVolume
	known    string
	probe    string
	kernel   string // of the guest
	packages string // likewise
	look     *Transport
}

func newFormedVMs(t *testing.T) formedVMs {
	t.Helper()
	file, vms := os.Getenv("HFS_SMOKE_FORMATION"), os.Getenv("HFS_SMOKE_VMS")
	if file == "" {
		t.Skip("HFS_SMOKE_FORMATION names no VMs: run tools/cloud/three-nodes.sh -run 'TestLab(Smoke|Whole)ThreeVMs'")
	}
	var f formedVMs
	must(t, labrunner.ReadJSON(file, &f.trial))
	trial := f.trial
	socket, known, machines := vmAccess(t, vms, trial)
	t.Setenv("SSH_AUTH_SOCK", socket)
	id := "hfs-smoke-" + trial.RunID + "-" + trial.Owner
	v := labrunner.SmokeVolume{ID: id, Guest: trial.Guest, Owner: trial.Owner, Epoch: 1, GuestMount: guestRoot + "/" + id, HostDir: labrunner.SmokeHostDir(trial.RunID, id),
		Export: "/", NFSServer: trial.Addresses[trial.Owner], NFSPort: trial.Port, NFSClient: trial.Addresses[trial.Guest], MaxBytes: labrunner.SmokeFormedLarge,
		GuestSSH: machines[trial.Guest], HostSSH: machines[trial.Owner], Formation: &labrunner.SmokeFormation{Port: 7640, Etcd: trial.Etcd}}
	for name := range machines {
		if name != trial.Guest {
			v.Replicas = append(v.Replicas, name)
		}
	}
	slices.Sort(v.Replicas)
	for _, name := range v.Replicas {
		v.ReplicaSSH = append(v.ReplicaSSH, machines[name])
		v.Formation.Addresses = append(v.Formation.Addresses, trial.Addresses[name])
	}
	f.volume, f.known = v, known
	// The candidate is what is installed on the VMs: this test installs nothing.
	f.look = vmTransport(t, vms, trial, labrunner.SmokeRequest{PlanHash: sum([]byte(trial.RunID)), Volume: id, Plan: labrunner.Plan{RunID: trial.RunID, StateDir: t.TempDir(), Live: &labrunner.LivePlan{Volumes: []labrunner.SmokeVolume{v}}}})
	lines := strings.SplitAfter(f.read(t, Guest, packageQuery), "\n")
	lines = lines[:len(lines)-1]
	slices.Sort(lines)
	packages := sha256.Sum256([]byte(strings.Join(lines, "")))
	f.packages, f.kernel = "sha256:"+hex.EncodeToString(packages[:]), strings.TrimSpace(f.read(t, Guest, "uname -r"))
	probe, err := os.ReadFile("../../tools/lab/smoke-probe.py")
	must(t, err)
	f.probe = string(probe)
	return f
}

func (f formedVMs) read(t *testing.T, m Machine, line string) string {
	t.Helper()
	out, err := f.look.read(within(t, 2*time.Minute), m, "look", line)
	must(t, err)
	return out
}

// The adapter itself forms a volume on three FreeBSD VMs with the real daemon and mounts it in
// a Rocky VM: create, L01 and L10 as whole steps, and between them the real probe's L02 to L06
// with L07 and L08. The plan has no daemon_facts, so the clean L10 keeps the volume, and the
// L10 after it, that of a failed run, ends it. TestWholeRunThreeVMs does the steps as the runner does.
func TestFormationThreeVMs(t *testing.T) {
	vms := newFormedVMs(t)
	trial, v, id, read := vms.trial, vms.volume, vms.volume.ID, func(m Machine, line string) string { return vms.read(t, m, line) }
	hash := sum([]byte(trial.RunID))

	l := &lab{adapter: adapter{ssh: filepath.Join(t.TempDir(), "unused"), stage1: func(labrunner.Plan) error { return nil }}}
	l.req = labrunner.SmokeRequest{Protocol: "hfs-live-v2", PlanHash: hash, Volume: id, Plan: labrunner.Plan{Schema: 1, RunID: trial.RunID, Stage: "stage2", Profile: "live-smoke",
		StateDir: t.TempDir(), EvidenceDir: t.TempDir(), Created: time.Now().Add(-time.Minute), Expires: time.Now().Add(2 * time.Hour),
		Budget:  labrunner.Budget{IOBytes: 16 << 20, HostHeadroomBytes: 1, DiskBytes: 1 << 20, RetentionHours: 1},
		Targets: []labrunner.Target{{Name: trial.Guest, Host: trial.Owner, Kernel: vms.kernel, Packages: vms.packages}},
		Live: &labrunner.LivePlan{KnownHosts: "keys", Probe: "probe", Candidate: "candidate", DeploymentEvidence: "deployment", Volumes: []labrunner.SmokeVolume{v},
			MaxOperations: 1000, UID: 21001, GID: 21001, DeniedUID: 21002, FailedRun: true, ReplicaInspect: true}}}
	for _, name := range treeSteps {
		l.req.Plan.Steps = append(l.req.Plan.Steps, labrunner.Step{ID: name + "-0", Test: name, Contract: "live-smoke-v1:" + name + ":" + id, TimeoutSeconds: 200})
	}
	// The runner's journal of a run in which no step failed: here no runner writes one.
	must(t, labrunner.WriteJSON(filepath.Join(l.req.Plan.StateDir, journalName), labrunner.State{PlanHash: hash}))
	l.pin(t, "keys", vms.known)
	l.pin(t, "probe", vms.probe)
	l.req.Plan.Artifacts = append(l.req.Plan.Artifacts, labrunner.Artifact{ID: "candidate", Version: strings.TrimSpace(read(Host, daemonBinary+" -version")), SHA256: strings.TrimSpace(read(Host, "sha256 -q "+daemonBinary))})
	l.authorize(t)
	l.adapter.ssh, l.adapter.pause = sshProgram, 2*time.Second
	step := func(operation string, d time.Duration) labrunner.SmokeReceipt {
		t.Helper()
		l.req.Operation, l.req.Step = operation, labrunner.Step{ID: operation + "-0", TimeoutSeconds: int(d.Seconds())}
		began := time.Now()
		r, err := l.adapter.handle(within(t, d), l.req)
		if err != nil {
			t.Fatalf("%s after %v: %v", operation, time.Since(began), err)
		}
		t.Logf("%s in %v: success %v, proven %q, %s", operation, time.Since(began).Round(time.Second), r.Success, r.Checks, r.Message)
		return r
	}
	if r := step("create", 20*time.Minute); !r.Success {
		t.Fatalf("create: %s", r.Evidence)
	}
	kept := false
	defer func() {
		if !kept { // end what create started, whatever failed
			l.req.PreserveFailedData = true
			step("L10", 10*time.Minute)
		}
	}()
	if r := step("L01", 5*time.Minute); !slices.Equal(r.Checks, []string{"live-mount-chain", "nfs-mount-options", "owner-ready", "replicas-ready", "versions"}) {
		t.Errorf("L01: %s", r.Evidence)
	}

	m, err := readMade(l.req)
	must(t, err)
	tr, err := openVolume(sshProgram, l.req, id)
	must(t, err)
	defer func() { _ = tr.Close() }()
	for _, machine := range []Machine{Guest, Host} {
		must(t, tr.CheckSystem(within(t, time.Minute), machine))
	}
	f := findings{needed: map[string][]string{}, observed: map[string]map[string]any{}, missing: map[string][]string{}}
	r := labrunner.RefusedSmokeReceipt(l.req, "")
	if err := l.adapter.nodesReady(within(t, 5*time.Minute), tr, v, m, f, &r); err != nil || len(f.missing) != 0 {
		t.Fatalf("what L07 begins with: %v, %v", f.missing, err)
	}
	daemon, err := tr.daemon(within(t, time.Minute), v)
	must(t, err)
	writeAndCompare(t, tr, v, daemon.NFS, m.Device, m, treeSteps, 100)

	if r := step("L10", 10*time.Minute); r.VolumeDeleted || !strings.Contains(r.Message, "another check is not proven") {
		t.Errorf("a clean L10: %+v", r)
	}
	l.req.PreserveFailedData = true
	kept = true
	if r := step("L10", 10*time.Minute); !r.PreservedFailedData || !r.ClientsStopped {
		t.Errorf("L10 after a failed run: %s", r.Evidence)
	}
}
