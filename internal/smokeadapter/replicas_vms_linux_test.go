package smokeadapter

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/guestmount"
	"git.buetow.org/homelabfs/internal/labrunner"
)

// vmTrial is what TestLabInspectThreeVMs of internal/daemoncli says of the volume that it
// serves from three FreeBSD VMs and mounted in a Rocky VM.
type vmTrial struct {
	RunID    string `json:"run_id"`
	VolumeID string `json:"volume_id"`
	Server   string `json:"server"`
	Port     int    `json:"port"`
	Guest    string `json:"guest"`
	Owner    string `json:"owner"`
	// Nodes and SSH are by the names of the VMs, the guest's too in SSH.
	Nodes map[string]string `json:"nodes"`
	SSH   map[string]int    `json:"ssh"`
	// Addresses of all VMs among each other and Etcd are only for formedVMs.
	Addresses map[string]string   `json:"addresses,omitempty"`
	Etcd      labrunner.SmokeEtcd `json:"etcd,omitzero"`
	// Candidate is the daemon installed on the VMs, as a file here.
	Candidate string `json:"candidate,omitempty"`
}

// vmAccess are the ways to the VMs' ports on the loopback, by name, with an agent that has
// their keys and the known hosts under their names.
func vmAccess(t *testing.T, vms string, trial vmTrial) (socket, known string, machines map[string]labrunner.SmokeSSH) {
	t.Helper()
	dir := t.TempDir()
	socket = filepath.Join(dir, "agent")
	agent := exec.Command("ssh-agent", "-D", "-a", socket) //nolint:gosec // the test's own directory
	must(t, agent.Start())
	t.Cleanup(func() { _ = agent.Process.Kill(); _ = agent.Wait() })
	for range 100 {
		if _, err := os.Stat(socket); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	machines = map[string]labrunner.SmokeSSH{}
	for name, port := range trial.SSH {
		add := exec.Command("ssh-add", "-q", filepath.Join(vms, name, "key")) //nolint:gosec // a key that vm.sh made
		add.Env = []string{"SSH_AUTH_SOCK=" + socket}
		if out, err := add.CombinedOutput(); err != nil {
			t.Fatalf("ssh-add: %v: %s", err, out)
		}
		raw, err := os.ReadFile(filepath.Join(vms, name, "known_hosts")) //nolint:gosec // what vm.sh saw
		must(t, err)
		for line := range strings.Lines(string(raw)) {
			if _, key, ok := strings.Cut(line, " "); ok {
				known += name + " " + key
			}
		}
		machines[name] = labrunner.SmokeSSH{Address: "127.0.0.1", Port: port, User: "root", HostKeyAlias: name}
	}
	return socket, known, machines
}

func vmTransport(t *testing.T, vms string, trial vmTrial, req labrunner.SmokeRequest) *Transport {
	t.Helper()
	socket, known, all := vmAccess(t, vms, trial)
	machines := map[Machine]labrunner.SmokeSSH{}
	for name, e := range all {
		m := machineOf(req.Plan.Live.Volumes[0], name)
		if name == trial.Guest {
			m = Guest
		}
		machines[m] = e
	}
	probe, err := os.ReadFile("../../tools/lab/smoke-probe.py")
	must(t, err)
	tr, err := open(sshProgram, socket, []byte(known), probe, machines, req)
	must(t, err)
	t.Cleanup(func() { _ = tr.Close() })
	for m := range machines {
		must(t, tr.CheckSystem(within(t, time.Minute), m))
	}
	return tr
}

// L07 and L08 against three real daemons, after the real probe's L02 to L05 on a kernel
// mount with the options of the deployed profile. L06 does not fit in this volume. What the
// steps begin with is not tried, since create made nothing here: see TestFormationThreeVMs.
func TestReplicasThreeVMs(t *testing.T) {
	file := os.Getenv("HFS_SMOKE_TRIAL")
	if file == "" {
		t.Skip("HFS_SMOKE_TRIAL names no volume: run tools/cloud/three-nodes.sh -run TestLabInspectThreeVMs")
	}
	var trial vmTrial
	must(t, labrunner.ReadJSON(file, &trial))
	id := "hfs-smoke-" + trial.RunID + "-" + trial.Owner
	v := labrunner.SmokeVolume{ID: id, Guest: trial.Guest, Owner: trial.Owner, Epoch: 1, GuestMount: guestRoot + "/" + id, HostDir: labrunner.SmokeHostDir(trial.RunID, id),
		Export: "/", NFSServer: trial.Server, NFSPort: trial.Port, MaxBytes: 64 << 10} // the volume of the lab mount
	for name := range trial.Nodes {
		v.Replicas = append(v.Replicas, name)
	}
	slices.Sort(v.Replicas)
	req := labrunner.SmokeRequest{Protocol: "hfs-live-v2", PlanHash: sum([]byte(trial.RunID)), Volume: id, Plan: labrunner.Plan{Schema: 1, RunID: trial.RunID, Stage: "stage2", Profile: "live-smoke",
		StateDir: t.TempDir(), Budget: labrunner.Budget{IOBytes: 16 << 20},
		Live: &labrunner.LivePlan{Volumes: []labrunner.SmokeVolume{v}, MaxOperations: 1000, UID: 21001, GID: 21001, DeniedUID: 21002}}}
	for _, name := range vmSteps {
		req.Plan.Steps = append(req.Plan.Steps, labrunner.Step{ID: name + "-0", Test: name, Contract: "live-smoke-v1:" + name + ":" + id, TimeoutSeconds: 200})
	}
	tr := vmTransport(t, os.Getenv("HFS_SMOKE_VMS"), trial, req)
	root, err := tr.readLine(within(t, time.Minute), Guest, "root", rootQuery+v.GuestMount+" "+guestRoot)
	must(t, err)
	t.Logf("the guest's root: %s", root)
	table, err := tr.read(within(t, time.Minute), Guest, "mounts", "cat /proc/self/mountinfo")
	must(t, err)
	mounts, err := guestmount.MountsAt(table, v.GuestMount)
	must(t, err)
	if len(mounts) != 1 {
		t.Fatalf("%d mounts at %s", len(mounts), v.GuestMount)
	}
	// No daemon is asked for the inode of its root here, so the guest says it.
	inode, err := strconv.ParseUint(strings.Fields(root)[2], 10, 64)
	must(t, err)
	served := admin.NFS{Listen: net.JoinHostPort(trial.Server, strconv.Itoa(trial.Port)), RootFileID: inode}
	writeAndCompare(t, tr, v, served, mounts[0].Device, made{VolumeID: trial.VolumeID, NodeID: trial.Nodes[v.Owner], Nodes: trial.Nodes}, vmSteps, 25)
}

// vmSteps are the steps whose changes fit in a volume of 64 KiB.
var vmSteps = []string{"L02", "L03", "L04", "L05"}

// writeAndCompare runs steps with the real probe on the mount, which make at least so many
// changes, and then L07 and L08, all but what these two begin with, against the nodes in m.
func writeAndCompare(t *testing.T, tr *Transport, v labrunner.SmokeVolume, served admin.NFS, device string, m made, steps []string, changes uint64) {
	t.Helper()
	for _, name := range steps {
		tr.req.Step, tr.req.Operation = labrunner.Step{ID: name + "-0", Test: name, Contract: "live-smoke-v1:" + name + ":" + v.ID, TimeoutSeconds: 200}, name
		tr.ledger = ledgerOf(tr.req) // the adapter is a new process for each step
		planned := operationOf(tr.req, tr.probe, served.RootFileID)
		must(t, labrunner.WriteJSON(operationPath(tr.req), planned))
		began := time.Now()
		report, err := tr.mountedProbe(within(t, 4*time.Minute), v, served, device, probeChecks[name])
		if err != nil {
			t.Fatalf("%s: %+v, %v", name, report, err)
		}
		// What the step writes down once the owner's journal has said the same, which nothing asks here.
		if seen, err := report.readBack(planned); err != nil {
			t.Fatalf("%s: %v", name, err)
		} else if len(seen) != 0 {
			must(t, labrunner.WriteJSON(seenPath(tr.req), seenFiles{tr.req.PlanHash, tr.req.Step.ID, v.ID, seen}))
		}
		t.Logf("%s passed on the kernel mount in %v: %q", name, time.Since(began).Round(time.Second), report.Checks)
	}
	tree, err := expectedTree(tr.req, steps)
	must(t, err)
	volume, err := fsapi.ParseUUID(m.VolumeID)
	must(t, err)
	want := expected{volume, tree}
	must(t, m.nodesOf(v))
	a := adapter{pause: time.Second}
	step := func(operation string, d time.Duration, run func(context.Context, *Transport, labrunner.SmokeVolume, made, expected, findings, *labrunner.SmokeReceipt) error) labrunner.SmokeReceipt {
		t.Helper()
		tr.req.Operation, tr.req.Step = operation, labrunner.Step{ID: operation + "-0"}
		f := findings{needed: map[string][]string{}, observed: map[string]map[string]any{}, missing: map[string][]string{}}
		r := labrunner.RefusedSmokeReceipt(tr.req, "")
		began := time.Now()
		must(t, run(within(t, d), tr, v, m, want, f, &r))
		must(t, f.fill(tr.req, &r))
		t.Logf("%s in %v: success %v, checkpoint %d, digest %s, %+v %s", operation, time.Since(began).Round(time.Second), r.Success, r.Checkpoint, r.OracleDigest, r.Replicas, r.Message)
		return r
	}
	l07 := step("L07", 10*time.Minute, a.catchUpOf)
	if !l07.Success || len(l07.Replicas) != 3 || l07.Checkpoint < changes {
		t.Fatalf("L07: %s", l07.Evidence)
	}
	tr.req.Checkpoint, tr.req.OracleDigest = l07.Checkpoint, l07.OracleDigest
	if r := step("L08", 5*time.Minute, a.compareOf); !r.Success || len(r.Replicas) != 3 {
		t.Fatalf("L08: %s", r.Evidence)
	}
	// One change that no step made: the checkpoint of before is still there on every node, and
	// a new L07 finds that the volume is not what the steps left.
	_, err = tr.read(within(t, time.Minute), Guest, "a foreign change", "chmod 640 "+v.GuestMount+"/hfs-smoke-"+tr.req.Plan.RunID+"-L05/locked")
	must(t, err)
	if r := step("L08", 5*time.Minute, a.compareOf); !r.Success {
		t.Errorf("L08 after a later change: %s", r.Evidence)
	}
	if r := step("L07", 10*time.Minute, a.catchUpOf); r.Success || r.Checkpoint != 0 || !strings.Contains(r.Message, "the records of the steps give") {
		t.Errorf("L07 after a foreign change: %+v", r)
	}
}
