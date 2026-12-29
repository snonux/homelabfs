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
}

// vmTransport is a real one, to the VMs' ports on the loopback, with an agent that has their keys.
func vmTransport(t *testing.T, vms string, trial vmTrial, req labrunner.SmokeRequest) *Transport {
	t.Helper()
	dir := t.TempDir()
	socket := filepath.Join(dir, "agent")
	agent := exec.Command("ssh-agent", "-D", "-a", socket) //nolint:gosec // the test's own directory
	must(t, agent.Start())
	t.Cleanup(func() { _ = agent.Process.Kill(); _ = agent.Wait() })
	for range 100 {
		if _, err := os.Stat(socket); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	var known strings.Builder
	machines := map[Machine]labrunner.SmokeSSH{}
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
				known.WriteString(name + " " + key)
			}
		}
		m := machineOf(req.Plan.Live.Volumes[0], name)
		if name == trial.Guest {
			m = Guest
		}
		machines[m] = labrunner.SmokeSSH{Address: "127.0.0.1", Port: port, User: "root", HostKeyAlias: name}
	}
	probe, err := os.ReadFile("../../tools/lab/smoke-probe.py")
	must(t, err)
	tr, err := open(sshProgram, socket, []byte(known.String()), probe, machines, req)
	must(t, err)
	t.Cleanup(func() { _ = tr.Close() })
	for m := range machines {
		must(t, tr.CheckSystem(within(t, time.Minute), m))
	}
	return tr
}

// L07 and L08 against three real daemons, after the real probe's L02 to L05 on a kernel
// mount with the options of the deployed profile. L06 does not fit in the volume. What the
// steps begin with is not tried: replication-serve has no nfs-status, and create made nothing here.
func TestReplicasThreeVMs(t *testing.T) {
	file := os.Getenv("HFS_SMOKE_TRIAL")
	if file == "" {
		t.Skip("HFS_SMOKE_TRIAL names no volume: run tools/cloud/three-nodes.sh -run TestLabInspectThreeVMs")
	}
	var trial vmTrial
	must(t, labrunner.ReadJSON(file, &trial))
	steps := []string{"L02", "L03", "L04", "L05"}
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
	for _, name := range steps {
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
	// The daemon does not say the inode of its root (nfs-status), so here the guest does.
	inode, err := strconv.ParseUint(strings.Fields(root)[2], 10, 64)
	must(t, err)
	served := admin.NFS{Listen: net.JoinHostPort(trial.Server, strconv.Itoa(trial.Port)), RootFileID: inode}
	for i, name := range steps {
		tr.req.Step, tr.req.Operation = req.Plan.Steps[i], name
		tr.ledger = ledgerOf(tr.req) // the adapter is a new process for each step
		must(t, labrunner.WriteJSON(operationPath(tr.req), operationOf(tr.req, tr.probe, served.RootFileID)))
		began := time.Now()
		report, err := tr.mountedProbe(within(t, 4*time.Minute), v, served, mounts[0].Device, probeChecks[name])
		if err != nil {
			t.Fatalf("%s: %+v, %v", name, report, err)
		}
		t.Logf("%s passed on the kernel mount in %v: %q", name, time.Since(began).Round(time.Second), report.Checks)
	}
	tree, err := expectedTree(tr.req, steps)
	must(t, err)
	volume, err := fsapi.ParseUUID(trial.VolumeID)
	must(t, err)
	want, m := expected{volume, tree}, made{VolumeID: trial.VolumeID, NodeID: trial.Nodes[v.Owner], Nodes: trial.Nodes}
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
	if !l07.Success || len(l07.Replicas) != 3 || l07.Checkpoint < 25 {
		t.Fatalf("L07: %s", l07.Evidence)
	}
	tr.req.Checkpoint, tr.req.OracleDigest = l07.Checkpoint, l07.OracleDigest
	if r := step("L08", 5*time.Minute, a.compareOf); !r.Success || len(r.Replicas) != 3 {
		t.Fatalf("L08: %s", r.Evidence)
	}
	// One change that no step made: the checkpoint of before is still there on every node, and
	// a new L07 finds that the volume is not what the steps left.
	_, err = tr.read(within(t, time.Minute), Guest, "a foreign change", "chmod 640 "+v.GuestMount+"/hfs-smoke-"+trial.RunID+"-L05/locked")
	must(t, err)
	if r := step("L08", 5*time.Minute, a.compareOf); !r.Success {
		t.Errorf("L08 after a later change: %s", r.Evidence)
	}
	if r := step("L07", 90*time.Second, a.catchUpOf); r.Success || r.Checkpoint != 0 || !strings.Contains(r.Message, "the records of the steps give") {
		t.Errorf("L07 after a foreign change: %+v", r)
	}
}
