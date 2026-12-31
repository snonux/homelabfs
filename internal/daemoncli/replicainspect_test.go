package daemoncli

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/labrunner/treedigest"
)

// replicaViewBuilt says that normalnode.CatchUp.replicaView is no stub. Set it with the merge
// of the rebuild: then TestReplicaInspectThreeDaemons wants the digests.
const replicaViewBuilt = true

func withReplicaInspect(c *Config) { c.AllOriginReplicaInspect = true }

// The key goes with the lab exports, and not with what the rebuild cannot serve. The refusal
// names the key.
func TestReplicaInspectKey(t *testing.T) {
	clientIO := func(c *Config) { withRetention(c); c.AllOriginClientIO = true }
	checkpoints := func(c *Config) { clientIO(c); c.AllOriginCheckpoints = true }
	takes := map[string]func(*Config){
		"client io":   clientIO,
		"checkpoints": checkpoints,
		"retirement":  func(c *Config) { checkpoints(c); c.AllOriginRetirement = true },
		"resync":      withReplicaResync,
		"a mount that goes on": func(c *Config) {
			withLabMount(c, "127.0.0.1:20490")
			c.AllOriginRetention, c.AllOriginCheckpoints, c.AllOriginRetirement = true, true, true
		},
		"takeover": func(c *Config) {
			withEtcd(c)
			checkpoints(c)
			c.AllOriginRetirement, c.AllOriginReadiness, c.AllOriginTakeover = true, true, true
		},
		"the lab export": func(c *Config) { withLabNFS(c, "127.0.0.1:20490") },
		"the lab mount":  func(c *Config) { withLabMount(c, "127.0.0.1:20490") },
	}
	refuses := map[string]func(*Config){
		"no catch-up":          func(c *Config) { c.AllOriginAdmin = true },
		"no client io":         withRetention,
		"no admin socket":      func(c *Config) { clientIO(c); c.AllOriginAdmin = false },
		"nameless end":         func(c *Config) { checkpoints(c); c.AllOriginRetirement, c.AllOriginNamelessEnd = true, true },
		"snapshot holder":      func(c *Config) { clientIO(c); c.AllOriginSnapshotHolder = "h" },
		"snapshot checkpoints": func(c *Config) { withSnapshotCheckpoints(c); c.AllOriginClientIO = true },
		"trim":                 func(c *Config) { clientIO(c); c.Trim = true },
		"transition": func(c *Config) {
			withEtcd(c)
			clientIO(c)
			c.AllOriginReadiness, c.AllOriginTransition = true, true
		},
		"accept loss": func(c *Config) { clientIO(c); c.AllOriginAcceptLoss = true },
		"emergency":   func(c *Config) { clientIO(c); c.AllOriginEmergency, c.AllOriginAdminPolicy = true, "/policy.json" },
	}
	made := func(sets ...func(*Config)) (Config, error) {
		c, file := fixtureConfig(t)
		c.AllOrigin, c.AllOriginAuthority = true, c.ControlDir+"/authority"
		for _, set := range sets {
			set(&c)
		}
		writeAllOrigin(t, file, c)
		_, err := loadStatusConfig(t.Context(), file)
		return c, err
	}
	for name, set := range takes {
		if _, err := made(set, withReplicaInspect); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, set := range refuses {
		c, err := made(set, withReplicaInspect)
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
		// An older rule may refuse the configuration first; this key's own names the key.
		if err := checkReplicaInspect(c); name != "no admin socket" && (err == nil || !strings.Contains(err.Error(), "all_origin_replica_inspect ")) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// inspect runs the command for daemon m, again while the slot may still be on its way.
func (x *labMounts) inspect(m int, slot string) (admin.ReplicaInspection, error) {
	x.t.Helper()
	var out bytes.Buffer
	args := []string{"replica-inspect", "--config", configName(x.configs[m]), "--volume", x.auth.Volumes[0].Volume.String(), "--slot", slot}
	err := Run(x.t.Context(), args, &out, io.Discard)
	for end := time.Now().Add(20 * time.Second); err != nil && replicaViewBuilt && time.Now().Before(end); {
		time.Sleep(50 * time.Millisecond)
		err = Run(x.t.Context(), args, &out, io.Discard)
	}
	var got admin.ReplicaInspection
	if err != nil {
		if out.Len() != 0 {
			x.t.Errorf("daemon %d printed %q beside %v", m, out.String(), err)
		}
		return got, err
	}
	return got, json.Unmarshal(out.Bytes(), &got)
}

// Two clients write through A and C. Then each of the three daemons, B too, tells the digest of
// its own replica at the last slot. The expected tree is what the client wrote and sees.
func TestReplicaInspectThreeDaemons(t *testing.T) {
	x := startLabMounts(t, withReplicaInspect)
	file := x.create(0, "file") // slot 2: C's own first change is slot 1
	if st := x.write(2, file, "content"); st != 0 {
		t.Fatalf("WRITE: %d", st)
	}
	object := func(kind fsapi.Kind, handle []byte, name string) treedigest.Object {
		t.Helper()
		st, a := x.nfs(0, 1, opaque(nil, handle))
		if st != 0 {
			t.Fatalf("GETATTR of %q: %d", name, st)
		}
		field := func(n int) uint32 { return binary.BigEndian.Uint32(a[4*n:]) }
		return treedigest.Object{Names: []string{name}, Kind: kind, Mode: uint16(field(1)), UID: field(3), GID: field(4)}
	}
	root, f := object(fsapi.Directory, x.root, ""), object(fsapi.Regular, file, "file")
	f.Size, f.SHA256 = 7, sha256.Sum256([]byte("content"))
	want, err := treedigest.Digest(x.auth.Volumes[0].Volume, 3, []treedigest.Object{root, f})
	if err != nil {
		t.Fatal(err)
	}
	for m := range x.configs {
		got, err := x.inspect(m, "3")
		if !replicaViewBuilt {
			if err == nil || !strings.Contains(err.Error(), "cannot rebuild a replica's view") {
				t.Errorf("daemon %d: %+v, %v", m, got, err)
			}
			continue
		}
		if err != nil || got.Digest != want || got.Node != x.configs[m].NodeID || got.Objects != 2 || got.Bytes != 7 {
			t.Errorf("daemon %d: %+v, %v; want %s", m, got, err, want)
		}
		// The smoke adapter finds the newest slot by these words (notPublished in
		// internal/smokeadapter): any other error tells it nothing.
		args := []string{"replica-inspect", "--config", configName(x.configs[m]), "--volume", x.auth.Volumes[0].Volume.String(), "--slot", "4"}
		if err := Run(t.Context(), args, io.Discard, io.Discard); err == nil || !strings.HasPrefix(err.Error(), "replica inspection: normalnode: A has not published this slot") {
			t.Errorf("daemon %d, the slot behind the newest: %v", m, err)
		}
	}
}

// Without the key the request is refused, and the command prints nothing.
func TestReplicaInspectWithoutTheKey(t *testing.T) {
	s := newServeCluster(t)
	startSolo(t, s, 0, retentionServeOptions, withRetention)
	var out bytes.Buffer
	args := []string{"replica-inspect", "--config", configName(s.configs[0]), "--volume", uuidN(7).String(), "--slot", "1"}
	if err := Run(t.Context(), args, &out, io.Discard); err == nil || err.Error() != "invalid request" || out.Len() != 0 {
		t.Fatalf("%q, %v", out.String(), err)
	}
}

// B asks A for its newest slot when it is told to inspect one that it has not heard of. That is
// B's word, not C's: A goes on passing the calls of its clients to C.
func TestReplicaInspectAtBLeavesTheMount(t *testing.T) {
	x := startLabMounts(t, withReplicaInspect)
	x.create(0, "file") // slot 2
	args := []string{"replica-inspect", "--config", configName(x.configs[1]), "--volume", x.auth.Volumes[0].Volume.String(), "--slot", "9"}
	if err := Run(t.Context(), args, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "A has not published this slot") {
		t.Fatalf("B: %v", err)
	}
	if st, _ := x.nfs(0, 1, opaque(nil, x.root)); st != 0 {
		t.Errorf("GETATTR at A: %d", st)
	}
	if st := x.write(0, x.create(0, "another"), "content"); st != 0 {
		t.Errorf("WRITE at A: %d", st)
	}
}
