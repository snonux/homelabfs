package labrunner

import (
	"encoding/json"
	"strings"
	"testing"
)

// formedPlan is a valid plan whose one volume is on three nodes.
func formedPlan(t *testing.T) Plan {
	t.Helper()
	p, _, _ := liveFixture(t)
	p.Live.ReplicaInspect, p.Live.FailedRun = true, true
	v := &p.Live.Volumes[0]
	v.Epoch, v.MaxBytes, p.Resources[0].MaxBytes = 1, SmokeFormedBytes, SmokeFormedBytes
	v.ReplicaSSH = []SmokeSSH{v.HostSSH, {Address: "192.0.2.21", Port: 22, User: "operator", HostKeyAlias: "f1"}, {Address: "192.0.2.22", Port: 22, User: "operator", HostKeyAlias: "f2"}}
	v.Formation = &SmokeFormation{Addresses: []string{v.NFSServer, "172.31.254.2", "172.31.254.3"}, Port: 7640,
		Etcd: SmokeEtcd{Endpoints: []string{"https://172.31.254.20:2379"}, CA: "/etc/hfs/ca.pem", Cert: "/etc/hfs/etcd.crt", Key: "/etc/hfs/etcd.key"}}
	p.Steps = SmokeSteps(p, SmokeFormedSeconds)
	p.Budget.RuntimeSeconds, p.Budget.CleanupSeconds = 86400, 86400
	return p
}

// A formation is off unless the plan has it, changes the hash, and goes only with what its
// daemons can do.
func TestSmokeFormationKey(t *testing.T) {
	plain, _, _ := liveFixture(t)
	if raw, err := json.Marshal(plain); err != nil || strings.Contains(string(raw), "formation") {
		t.Fatalf("the key is in a plan that does not set it: %v", err)
	}
	p := formedPlan(t)
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	before := mustHash(p)
	p.Live.Volumes[0].MaxBytes, p.Resources[0].MaxBytes = SmokeFormedLarge, SmokeFormedLarge
	if err := p.Validate(); err != nil || mustHash(p) == before {
		t.Fatalf("the larger volume: %v", err)
	}
	p, before = formedPlan(t), mustHash(formedPlan(t))
	p.Live.Volumes[0].Formation.Port++
	if err := p.Validate(); err != nil || mustHash(p) == before {
		t.Fatalf("another port: %v", err)
	}
	p, before = formedPlan(t), mustHash(formedPlan(t))
	p.Live.DaemonFacts, p.Live.MinFreeBytes = true, 1<<30
	if err := p.Validate(); err != nil || mustHash(p) == before {
		t.Fatalf("daemon facts: %v", err)
	}
	for name, tc := range map[string]struct {
		set  func(*Plan, *SmokeVolume)
		want string
	}{
		"nothing ends its daemons": {func(p *Plan, _ *SmokeVolume) { p.Live.FailedRun = false }, "live.failed_run"},
		"no way to the nodes":      {func(p *Plan, v *SmokeVolume) { p.Live.ReplicaInspect, v.ReplicaSSH = false, nil }, "live.replica_inspect"},
		"facts, not preserved":     {func(p *Plan, _ *SmokeVolume) { p.Live.DaemonFacts, p.Live.FailedRun = true, false }, "live.failed_run"},
		"two nodes": {func(_ *Plan, v *SmokeVolume) {
			v.Replicas, v.ReplicaSSH, v.Formation.Addresses = v.Replicas[:2], v.ReplicaSSH[:2], v.Formation.Addresses[:2]
		}, "three replicas"},
		"no address":           {func(_ *Plan, v *SmokeVolume) { v.Formation.Addresses = v.Formation.Addresses[:2] }, "an address each"},
		"the size of one node": {func(p *Plan, v *SmokeVolume) { v.MaxBytes, p.Resources[0].MaxBytes = 16<<20, 16<<20 }, "has 65536 or 524288 bytes"},
		"a later epoch":        {func(_ *Plan, v *SmokeVolume) { v.Epoch = 2 }, "has epoch 1"},
		"the NFS port":         {func(_ *Plan, v *SmokeVolume) { v.Formation.Port = v.NFSPort }, "not the NFS port"},
		"a public address":     {func(_ *Plan, v *SmokeVolume) { v.Formation.Addresses[1] = "192.0.2.21" }, "plain private IPv4"},
		"one address twice":    {func(_ *Plan, v *SmokeVolume) { v.Formation.Addresses[2] = v.Formation.Addresses[1] }, "plain private IPv4"},
		"the guest's address":  {func(_ *Plan, v *SmokeVolume) { v.Formation.Addresses[1] = v.NFSClient }, "none of them the guest's"},
		"swapped addresses": {func(_ *Plan, v *SmokeVolume) {
			a := v.Formation.Addresses
			a[0], a[1] = a[1], a[0]
		}, "is the owner's address"},
		"no etcd":            {func(_ *Plan, v *SmokeVolume) { v.Formation.Etcd.Endpoints = nil }, "etcd endpoints"},
		"etcd without TLS":   {func(_ *Plan, v *SmokeVolume) { v.Formation.Etcd.Endpoints[0] = "http://172.31.254.20:2379" }, "must be https://"},
		"etcd with a user":   {func(_ *Plan, v *SmokeVolume) { v.Formation.Etcd.Endpoints[0] = "https://a:b@172.31.254.20:2379" }, "must be https://"},
		"a path for a shell": {func(_ *Plan, v *SmokeVolume) { v.Formation.Etcd.Key = "/etc/hfs/$(id)" }, "plain absolute paths"},
		"one file for all":   {func(_ *Plan, v *SmokeVolume) { v.Formation.Etcd.Cert = v.Formation.Etcd.Key }, "must be three files"},
		"no time for create": {func(p *Plan, _ *SmokeVolume) { p.Steps[1].TimeoutSeconds-- }, "needs at least 300 s, not 299"},
		"no time for L10":    {func(p *Plan, _ *SmokeVolume) { p.Steps[len(p.Steps)-1].TimeoutSeconds = 60 }, "needs at least 300 s, not 60"},
		"a key in the run":   {func(_ *Plan, v *SmokeVolume) { v.Formation.Etcd.Key = v.HostDir + "/key" }, "outside the volumes'"},
	} {
		p := formedPlan(t)
		tc.set(&p, &p.Live.Volumes[0])
		if err := p.Validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The control directory of a formed volume has the journals, so it is not where a boot empties.
func TestFormedControlDir(t *testing.T) {
	v := SmokeVolume{ID: "hfs-smoke-run-f0"}
	if got := v.ControlDir("run"); got != SmokeControlDir("run", v.ID) {
		t.Errorf("of one node: %s", got)
	}
	v.Formation = &SmokeFormation{}
	if got := v.ControlDir("run"); !strings.HasPrefix(got, "/var/db/hfs-smoke/") || len(got) != len("/var/db/hfs-smoke/")+12 {
		t.Errorf("of three nodes: %s", got)
	}
}
