package daemoncli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/guestmount"
	"git.buetow.org/homelabfs/internal/labrunner"
)

// The replica steps of the smoke adapter (L07 and L08) against real daemons: a Rocky VM mounts
// the shared volume from one of three FreeBSD VMs, with the options of the deployed profile,
// since there is only this one mount. Then TestReplicasThreeVMs of internal/smokeadapter runs
// the guest probe's L02 to L05 on it over ssh and asks the three nodes.
func TestLabInspectThreeVMs(t *testing.T) {
	for owner, at := range map[int]string{0: "at-A", 2: "at-C"} {
		t.Run(at, func(t *testing.T) { inspectThreeVMs(t, owner) })
	}
}

func inspectThreeVMs(t *testing.T, owner int) {
	v := startLabVMs(t, func(c *Config, listen string) { withLabMount(c, listen); withReplicaInspect(c) })
	v.form()
	v.logged(0, labReady)
	v.logged(2, labReady)
	v.logged(1, labIsB)
	run := "vm" + strings.ReplaceAll(filepath.Base(v.dir), "-", "")[2:]
	id := "hfs-smoke-" + run + "-" + v.names[owner]
	nodes, ports := map[string]string{}, map[string]int{}
	for m, name := range v.names {
		raw, err := os.ReadFile(filepath.Join(vmFolder(t), name, "port"))
		if err != nil {
			t.Fatal(err)
		}
		if ports[name], err = strconv.Atoi(strings.TrimSpace(string(raw))); err != nil {
			t.Fatal(err)
		}
		if m == 3 {
			continue
		}
		nodes[name] = v.configs[m].NodeID
		// Where create of the adapter has them.
		dir := labrunner.SmokeHostDir(run, id)
		v.on(m, nil, "umask 022 && mkdir -p /usr/local/bin && umask 077 && mkdir -p "+dir+" && cp "+v.dir+"/config.json "+dir+"/config.json && install -m 755 "+v.dir+"/homelabfs /usr/local/bin/homelabfs")
	}
	mount := "/mnt/hfs-smoke/" + id
	options := strings.Join(append(guestmount.WithPorts(20490, guestmount.FixedOptions), guestmount.NoPrivilege...), ",")
	v.on(3, nil, "umask 022 && mkdir -p "+mount+" && mount -t nfs -o "+options+" "+v.addresses[owner]+":/ "+mount)
	mounted := true
	defer func() {
		if mounted { // the test failed: free the VM for the next run
			_ = v.vm(t.Context(), "ssh", v.names[3], "umount -f -l "+mount).Run()
		}
	}()
	raw, err := json.Marshal(map[string]any{"run_id": run, "volume_id": v.configs[0].VolumeID, "server": v.addresses[owner], "port": 20490,
		"guest": v.names[3], "owner": v.names[owner], "nodes": nodes, "ssh": ports})
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "trial.json")
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	c := exec.CommandContext(t.Context(), "go", "test", "-count=1", "-timeout", "25m", "-v", "-run", "^TestReplicasThreeVMs$", "../smokeadapter")
	c.Env = append(os.Environ(), "HFS_SMOKE_TRIAL="+file, "HFS_SMOKE_VMS="+vmFolder(t))
	out, err := c.CombinedOutput()
	t.Logf("%s", out)
	if err != nil || !strings.Contains(string(out), "--- PASS: TestReplicasThreeVMs") { // a skip is no pass
		t.Fatalf("the adapter's side: %v", err)
	}
	mounted = false
	v.on(3, nil, "umount "+mount)
	v.notOver(0)
	v.notOver(2)
	v.term(1)
	v.term(2)
	v.term(0)
}

// vmFolder is where tools/cloud/vm.sh keeps the VMs.
func vmFolder(t *testing.T) string {
	t.Helper()
	if dir := os.Getenv("HFS_VMS"); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(home, "hfs-vms")
}
