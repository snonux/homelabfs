package labrunner

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The built adapter, started as the driver starts it, fails every step of a valid
// plan with a terminal receipt: nothing is sent and nothing passes.
func TestBuiltAdapterRefusesEveryStep(t *testing.T) {
	p, _, _ := liveFixture(t)
	path := buildAdapter(t, p)
	// An agent that must not be used: the file is no socket.
	t.Setenv("SSH_AUTH_SOCK", path)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for _, s := range p.Steps {
		// Not smokeRequest: it wants the checkpoint that an earlier step left.
		parts := strings.Split(s.Contract, ":")
		req := SmokeRequest{Protocol: smokeProtocol, PlanHash: mustHash(p), Plan: p, Step: s, Operation: parts[1], Volume: parts[2]}
		want := "is not built"
		if contains([]string{"preflight", "create", "L01", "collect", "L10"}, req.Operation) {
			want = "not proven" // the fixture has no authorization, and there is no agent
		} else if contains([]string{"L02", "L03", "L04", "L05", "L06", "L09"}, req.Operation) {
			want = "is off: the plan does not set live.guest_writes" // built; TestGuestWritesKey has it on
		} else if contains([]string{"L07", "L08"}, req.Operation) {
			want = "is off: the plan does not set live.replica_inspect" // built; TestReplicaInspectKey has it on
		}
		r, err := (ProcessSmokeAdapter{}).Invoke(ctx, req)
		if err != nil || !r.Terminal || r.Success || r.Protocol != req.Protocol || r.PlanHash != req.PlanHash || r.Step != s.ID || r.Volume != req.Volume || !strings.Contains(r.Message, want) {
			t.Errorf("%s: %+v, %v", s.ID, r, err)
		}
	}
	cmd := exec.CommandContext(ctx, path)
	cmd.Stdin = strings.NewReader("{}")
	if out, err := cmd.Output(); err == nil || len(out) != 0 {
		t.Errorf("an invalid request got %q, %v", out, err)
	}
}

// buildAdapter builds the adapter and pins it in p.
func buildAdapter(t *testing.T, p Plan) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "adapter")
	if out, err := exec.Command("go", "build", "-o", path, "../../cmd/hfs-smoke-adapter").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for i := range p.Artifacts {
		if p.Artifacts[i].ID == p.Live.Adapter {
			p.Artifacts[i].Path, p.Artifacts[i].SHA256 = path, fmt.Sprintf("%x", sha256.Sum256(raw))
		}
	}
	return path
}

// A plan that leaves guest_writes out, or says false, is the plan of before; one that sets it
// is valid and has another hash. Also then the adapter wants the authorization first.
func TestGuestWritesKey(t *testing.T) {
	p, _, _ := liveFixture(t)
	path := buildAdapter(t, p)
	t.Setenv("SSH_AUTH_SOCK", path)
	raw, err := json.Marshal(p)
	if err != nil || strings.Contains(string(raw), "guest_writes") {
		t.Fatalf("the key is in a plan that does not set it: %v", err)
	}
	before := mustHash(p)
	live := *p.Live
	live.GuestWrites = true
	p.Live = &live
	if err := p.Validate(); err != nil || mustHash(p) == before {
		t.Fatalf("not another valid plan: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for _, s := range p.Steps {
		parts := strings.Split(s.Contract, ":")
		if !contains([]string{"L02", "L03", "L04", "L05", "L06", "L09"}, parts[1]) {
			continue
		}
		r, err := (ProcessSmokeAdapter{}).Invoke(ctx, SmokeRequest{Protocol: smokeProtocol, PlanHash: mustHash(p), Plan: p, Step: s, Operation: parts[1], Volume: parts[2]})
		if err != nil || !r.Terminal || r.Success || !strings.Contains(r.Message, "not proven") {
			t.Errorf("%s: %+v, %v", s.ID, r, err)
		}
	}
}

// The same for failed_run, the switch of L10 after a failed run.
func TestFailedRunKey(t *testing.T) {
	p, _, _ := liveFixture(t)
	path := buildAdapter(t, p)
	t.Setenv("SSH_AUTH_SOCK", path)
	raw, err := json.Marshal(p)
	if err != nil || strings.Contains(string(raw), "failed_run") {
		t.Fatalf("the key is in a plan that does not set it: %v", err)
	}
	before := mustHash(p)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	last := p.Steps[len(p.Steps)-1]
	parts := strings.Split(last.Contract, ":")
	if parts[1] != "L10" {
		t.Fatalf("the last step is %s", last.Contract)
	}
	for _, on := range []bool{false, true} {
		live := *p.Live
		live.FailedRun = on
		p.Live = &live
		if err := p.Validate(); err != nil || (mustHash(p) != before) != on {
			t.Fatalf("failed_run %v: %v", on, err)
		}
		want := map[bool]string{false: "is off: the plan does not set live.failed_run", true: "not proven"}[on]
		r, err := (ProcessSmokeAdapter{}).Invoke(ctx, SmokeRequest{Protocol: smokeProtocol, PlanHash: mustHash(p), Plan: p, Step: last, Operation: "L10", Volume: parts[2], PreserveFailedData: true})
		if err != nil || !r.Terminal || r.Success || !strings.Contains(r.Message, want) {
			t.Errorf("failed_run %v: %+v, %v", on, r, err)
		}
	}
}

// daemon_facts and min_free_bytes, too, are in no hash of a plan that does not set them.
func TestDaemonFactsKey(t *testing.T) {
	p, _, _ := liveFixture(t)
	raw, err := json.Marshal(p)
	if err != nil || strings.Contains(string(raw), "daemon_facts") || strings.Contains(string(raw), "min_free_bytes") {
		t.Fatalf("a key is in a plan that does not set it: %v", err)
	}
	live := *p.Live
	live.DaemonFacts = true
	p.Live = &live
	if err := p.Validate(); err == nil || !strings.Contains(err.Error(), "live.daemon_facts needs live.failed_run") {
		t.Fatalf("daemon_facts without failed_run: %v", err)
	}
	live.DaemonFacts, live.FailedRun = false, true
	before := mustHash(p)
	live.DaemonFacts = true
	if err := p.Validate(); err != nil || mustHash(p) == before {
		t.Fatalf("the key is not part of the hash: %v", err)
	}
	before, live.MinFreeBytes = mustHash(p), 1<<30
	if err := p.Validate(); err != nil || mustHash(p) == before {
		t.Fatalf("min_free_bytes is not part of the hash: %v", err)
	}
	if live.MinFreeBytes = -1; p.Validate() == nil {
		t.Fatal("a floor below nothing")
	}
}

// The same for replica_inspect, which comes with a way to every replica of every volume.
func TestReplicaInspectKey(t *testing.T) {
	p, _, _ := liveFixture(t)
	path := buildAdapter(t, p)
	t.Setenv("SSH_AUTH_SOCK", path)
	raw, err := json.Marshal(p)
	if err != nil || strings.Contains(string(raw), "replica_inspect") || strings.Contains(string(raw), "replica_ssh") {
		t.Fatalf("a key is in a plan that does not set it: %v", err)
	}
	before := mustHash(p)
	live := *p.Live
	live.Volumes = append([]SmokeVolume{}, live.Volumes...)
	p.Live = &live
	live.ReplicaInspect = true
	refused := func(name, want string) {
		t.Helper()
		if err := p.Validate(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	refused("no way to a replica", "replica_inspect and one replica_ssh")
	for i := range live.Volumes {
		v := &live.Volumes[i]
		for j, name := range v.Replicas {
			e := v.HostSSH
			if name != v.Owner {
				e = SmokeSSH{Address: fmt.Sprintf("192.0.2.%d", 100+10*i+j), Port: 22, User: "operator", HostKeyAlias: fmt.Sprintf("replica-%d-%d", i, j)}
				for _, other := range live.Volumes {
					if name == other.Owner {
						e = other.HostSSH
					}
				}
			}
			v.ReplicaSSH = append(v.ReplicaSSH, e)
		}
	}
	// A node that is in several volumes has one address.
	known := map[string]SmokeSSH{}
	for _, v := range live.Volumes {
		for j, name := range v.Replicas {
			if e, ok := known[name]; ok {
				v.ReplicaSSH[j] = e
			}
			known[name] = v.ReplicaSSH[j]
		}
	}
	if err := p.Validate(); err != nil || mustHash(p) == before {
		t.Fatalf("not another valid plan: %v", err)
	}
	v := &live.Volumes[0]
	last := len(v.Replicas) - 1
	good := v.ReplicaSSH[last]
	v.ReplicaSSH[last].Address = v.GuestSSH.Address
	refused("the guest's address", "have the same address")
	v.ReplicaSSH[last] = good
	owner := slices.Index(v.Replicas, v.Owner)
	v.ReplicaSSH[owner].Port++
	refused("another way to the owner", "two different SSH endpoints")
	v.ReplicaSSH[owner].Port--
	live.ReplicaInspect = false
	refused("a way to replicas that nobody asks", "replica_inspect and one replica_ssh")
	live.ReplicaInspect = true
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for _, s := range p.Steps {
		parts := strings.Split(s.Contract, ":")
		if parts[1] != "L07" && parts[1] != "L08" {
			continue
		}
		r, err := (ProcessSmokeAdapter{}).Invoke(ctx, SmokeRequest{Protocol: smokeProtocol, PlanHash: mustHash(p), Plan: p, Step: s, Operation: parts[1], Volume: parts[2]})
		if err != nil || !r.Terminal || r.Success || !strings.Contains(r.Message, "not proven") {
			t.Errorf("%s: %+v, %v", s.ID, r, err)
		}
	}
}
