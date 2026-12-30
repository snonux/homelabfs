package daemoncli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// The smoke adapter forms the volume by itself: TestFormationThreeVMs of internal/smokeadapter
// runs its create on three FreeBSD VMs. This side only does what the operator does before a
// run: the daemon is installed, the root of the host directories is there, and an etcd runs
// whose client files are on each node. Its policy is empty: the daemons only ask whether the
// volume has another authority.
func TestLabSmokeThreeVMs(t *testing.T) { smokeTrial(t, "TestFormationThreeVMs", "45m") }

// The same machines for TestWholeRunThreeVMs: every step of a smoke run, through the real
// runner, driver and adapter, up to the removal of the volume from all three nodes.
func TestLabWholeThreeVMs(t *testing.T) { smokeTrial(t, "TestWholeRunThreeVMs", "90m") }

func smokeTrial(t *testing.T, name, limit string) {
	t.Helper()
	v := newLabVMs(t, nil)
	v.build()
	e := startEtcdMembers(t, 1)
	ca, cert, key := e.pki.client(t)
	run := "vm" + strings.ReplaceAll(filepath.Base(v.dir), "-", "")[2:]
	ports, addresses := map[string]int{}, map[string]string{}
	for m, vm := range v.names {
		raw, err := os.ReadFile(filepath.Join(vmFolder(t), vm, "port"))
		if err != nil {
			t.Fatal(err)
		}
		if ports[vm], err = strconv.Atoi(strings.TrimSpace(string(raw))); err != nil {
			t.Fatal(err)
		}
		addresses[vm] = v.addresses[m]
		if m == 3 {
			continue
		}
		v.on(m, nil, "! pgrep -l homelabfs && umask 077 && mkdir -p "+v.dir+" "+labrunner.SmokeHostRoot)
		v.putFile(m, "homelabfs", filepath.Join(v.bin, "homelabfs"))
		v.on(m, nil, "umask 022 && mkdir -p /usr/local/bin && install -m 755 "+v.dir+"/homelabfs /usr/local/bin/homelabfs")
		for name, local := range map[string]string{"ca.pem": ca, "etcd.crt": cert, "etcd.key": key} {
			v.putFile(m, name, local)
		}
	}
	raw, err := json.Marshal(map[string]any{"run_id": run, "port": 20490, "guest": v.names[3], "owner": v.names[2], "ssh": ports, "addresses": addresses, "candidate": filepath.Join(v.bin, "homelabfs"),
		"etcd": labrunner.SmokeEtcd{Endpoints: []string{strings.Replace(e.endpoints[0], "127.0.0.1", hostFromVM, 1)}, CA: v.dir + "/ca.pem", Cert: v.dir + "/etcd.crt", Key: v.dir + "/etcd.key"}})
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "trial.json")
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	c := exec.CommandContext(t.Context(), "go", "test", "-count=1", "-timeout", limit, "-v", "-run", "^"+name+"$", "../smokeadapter")
	c.Env = append(os.Environ(), "HFS_SMOKE_FORMATION="+file, "HFS_SMOKE_VMS="+vmFolder(t))
	out, err := c.CombinedOutput()
	t.Logf("%s", out)
	if err != nil || !strings.Contains(string(out), "--- PASS: "+name) { // a skip is no pass
		t.Fatalf("the adapter: %v", err)
	}
	for m := range v.configs {
		v.on(m, nil, "! pgrep -l homelabfs")
	}
}
