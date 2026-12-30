package daemoncli

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// replicaResyncBuilt says that normalnode.CatchUp.RequestResync is no stub. Set it with the
// merge of the core: then TestReplicaResyncThreeDaemons wants the whole way.
const replicaResyncBuilt = true

func withReplicaResync(c *Config) {
	withRetention(c)
	c.AllOriginClientIO, c.AllOriginCheckpoints, c.AllOriginRetirement, c.AllOriginReplicaResync = true, true, true, true
}

// The key goes with what brings it, and with nothing that needs a replica's older frames or
// that nobody has shown to be harmless. The refusal names the key.
func TestReplicaResyncKey(t *testing.T) {
	for name, set := range map[string]func(*Config){
		"alone":           func(*Config) {},
		"inspection":      withReplicaInspect,
		"the etcd watch":  func(c *Config) { withEtcd(c); c.AllOriginEtcdWatch = true },
		"placement":       func(c *Config) { c.AllOriginPlacement = true },
		"an admin policy": func(c *Config) { c.AllOriginAdminPolicy = "/policy.json" },
		"the lab mount":   func(c *Config) { withLabMount(c, "127.0.0.1:20490") },
		"the larger one":  func(c *Config) { withLabMount(c, "127.0.0.1:20490"); withLabLarge(c) },
	} {
		if err := resyncConfigured(t, set); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, set := range map[string]func(*Config){
		"no retirement":   func(c *Config) { c.AllOriginRetirement = false },
		"no checkpoints":  func(c *Config) { c.AllOriginRetirement, c.AllOriginCheckpoints = false, false },
		"no admin socket": func(c *Config) { c.AllOriginAdmin = false },
		"the lab export":  func(c *Config) { withLabNFS(c, "127.0.0.1:20490") },
		"the lab restart": func(c *Config) { withLabMount(c, "127.0.0.1:20490"); c.AllOriginNFSLabRestart = true },
		"trim":            func(c *Config) { c.Trim = true },
		"readiness":       func(c *Config) { c.AllOriginReadiness = true },
		"transition":      func(c *Config) { c.AllOriginReadiness, c.AllOriginTransition = true, true },
		"takeover":        func(c *Config) { withEtcd(c); c.AllOriginReadiness, c.AllOriginTakeover = true, true },
		"accept loss":     func(c *Config) { c.AllOriginAcceptLoss = true },
		"emergency":       func(c *Config) { c.AllOriginEmergency, c.AllOriginAdminPolicy = true, "/policy.json" },
		"snapshot holder": func(c *Config) { c.AllOriginSnapshotHolder = "h" },
		"nameless end":    func(c *Config) { c.AllOriginNamelessEnd = true },
	} {
		if err := resyncConfigured(t, set); err == nil {
			t.Errorf("%s: accepted", name)
		}
		// An older rule may refuse the configuration first; this key's own names the key.
		var c Config
		withReplicaResync(&c)
		set(&c)
		if err := checkReplicaResync(c); err == nil || !strings.HasPrefix(err.Error(), "all_origin_replica_resync ") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// resyncConfigured loads a configuration with the key and what set adds.
func resyncConfigured(t *testing.T, set func(*Config)) error {
	t.Helper()
	c, file := fixtureConfig(t)
	c.AllOrigin, c.AllOriginAuthority = true, c.ControlDir+"/authority"
	withReplicaResync(&c)
	set(&c)
	writeAllOrigin(t, file, c)
	_, err := loadStatusConfig(t.Context(), file)
	return err
}

func resyncArgs(c Config, volume, replica string) []string {
	return []string{"replica-resync", "--config", configName(c), "--volume", volume, "--replica", replica}
}

// The command against a server with a fake hook: one JSON object, or an error and nothing.
func TestReplicaResyncCommand(t *testing.T) {
	s := newServeCluster(t)
	c, other := s.configs[0], s.configs[2].NodeID
	withReplicaResync(&c)
	writeAllOrigin(t, configName(c), c)
	var refusal error
	var events []string
	asked := 0
	server, err := admin.Listen(t.Context(), admin.Config{SocketPath: filepath.Join(c.ControlDir, serveAdminSocket), NodeID: c.NodeID, VolumeID: c.VolumeID, Generation: "g",
		Status: func(context.Context) (admin.Status, error) { return admin.Status{}, nil },
		Audit:  func(_ context.Context, e admin.Event) error { events = append(events, e.Outcome); return nil },
		RequestResync: func(_ context.Context, volume, replica string) (admin.ReplicaResync, error) {
			asked++
			if volume != c.VolumeID {
				t.Errorf("volume %s", volume)
			}
			return admin.ReplicaResync{Replica: replica, Checkpoint: strings.Repeat("a", 64), PolicySerial: 2, PolicySequence: 9, Already: true}, refusal
		}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = server.Close() }()
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := Run(t.Context(), args, &out, io.Discard)
		return out.String(), err
	}
	want := `{"replica":"` + other + `","checkpoint":"` + strings.Repeat("a", 64) + `","policy_serial":2,"policy_sequence":9,"already":true}` + "\n"
	if got, err := run(resyncArgs(c, c.VolumeID, other)...); err != nil || got != want {
		t.Fatalf("%q, %v", got, err)
	}
	refusal = fmt.Errorf("no checkpoint is published")
	if got, err := run(resyncArgs(c, c.VolumeID, other)...); err == nil || err.Error() != "replica resync: no checkpoint is published" || got != "" {
		t.Fatalf("%q, %v", got, err)
	}
	if asked != 2 || strings.Join(events, " ") != "requested unchanged requested rejected" {
		t.Fatal(asked, events)
	}
	for says, args := range map[string][]string{
		"requires --config":     {"replica-resync", "--config", configName(c), "--volume", c.VolumeID},
		"no positional":         append(resyncArgs(c, c.VolumeID, other), "now"),
		"--volume \"x\"":        resyncArgs(c, "x", other),
		"--replica \"C\"":       resyncArgs(c, c.VolumeID, "C"),
		"is not the one of":     resyncArgs(c, other, other),
		"run the command at A,": resyncArgs(c, c.VolumeID, c.NodeID),
		"needs all_origin_rep":  resyncArgs(s.configs[1], c.VolumeID, other),
	} {
		if got, err := run(args...); err == nil || !strings.Contains(err.Error(), says) || got != "" {
			t.Errorf("%s: %q, %v", says, got, err)
		}
	}
	if asked != 2 {
		t.Fatal("a request of a wrong command was sent")
	}
}

// Without the key a daemon refuses the request, and no role knows of it; with the key both do.
func TestReplicaResyncKeyReachesTheDaemon(t *testing.T) {
	for _, on := range []bool{false, true} {
		s := newServeCluster(t)
		serve := startSolo(t, s, 0, retentionServeOptions, func(c *Config) { withReplicaResync(c); c.AllOriginReplicaResync = on })
		if serve.roles.Resync != on {
			t.Errorf("key %v, role %v", on, serve.roles.Resync)
		}
		_, err := admin.CallReplicaResync(t.Context(), filepath.Join(s.configs[0].ControlDir, serveAdminSocket), admin.ReplicaResyncRequest{Volume: s.configs[0].VolumeID, Replica: s.configs[2].NodeID})
		if err == nil || (err.Error() == "invalid request") == on {
			t.Errorf("key %v: %v", on, err)
		}
		raw, err := os.ReadFile(filepath.Join(s.configs[0].ControlDir, serveAdminAudit))
		if n := strings.Count(string(raw), `"operation":"replica-resync"`); err != nil || n != map[bool]int{false: 0, true: 2}[on] {
			t.Errorf("key %v: %d audit lines, %v", on, n, err)
		}
	}
}

// heldCopies is a journal disk that makes no new file in the copies of other nodes' journals
// while it holds. A write of one waits, as on a slow disk.
type heldCopies struct {
	*vfs.OS
	hold *copyHold
}

type copyHold struct {
	on   atomic.Bool
	open chan struct{}
	once sync.Once
}

func (h *copyHold) release() { h.once.Do(func() { close(h.open) }) }

func (d heldCopies) wait(ctx context.Context, name string) error {
	if !d.hold.on.Load() || !strings.HasPrefix(name, "replica-v3/") {
		return nil
	}
	select {
	case <-d.hold.open:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (d heldCopies) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	if flag&os.O_CREATE != 0 {
		if err := d.wait(ctx, name); err != nil {
			return nil, err
		}
	}
	return d.OS.Open(ctx, name, flag, mode)
}

// heldEnds is A's journal disk. While it holds, A waits with the frame that ends an order: a
// replica that catches up by itself, from the journals, before it installs the checkpoint also
// completes its order. This test wants the install.
type heldEnds struct {
	*vfs.OS
	hold *copyHold
}

func (d heldEnds) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	f, err := d.OS.Open(ctx, name, flag, mode)
	if err != nil || flag&os.O_CREATE == 0 {
		return f, err
	}
	return heldEndFile{f, f.(vfs.Statter), d.hold}, nil
}

type heldEndFile struct {
	vfs.File
	vfs.Statter
	hold *copyHold
}

func (f heldEndFile) WriteAt(ctx context.Context, p []byte, at int64) (int, error) {
	if r, err := record.DecodeNormal(p); err == nil && f.hold.on.Load() {
		if policy, ok := r.Payload.(record.ReplicaPolicy); ok && policy.Policy == record.PolicyIncremental {
			<-f.hold.open
		}
	}
	return f.File.WriteAt(ctx, p, at)
}

// resyncCluster runs three daemons with the key. The copies of daemon m can be held back, and
// at A the end of an order.
func resyncCluster(t *testing.T, m int) (s *catchUpCluster, hold, end *copyHold, opts serveOptions) {
	t.Helper()
	s, hold, end, opts = newCheckpointCluster(t), &copyHold{open: make(chan struct{})}, &copyHold{open: make(chan struct{})}, everyFourSlots()
	for i := range s.configs {
		withReplicaResync(&s.configs[i])
		withReplicaInspect(&s.configs[i])
		writeAllOrigin(t, configName(s.configs[i]), s.configs[i])
	}
	opts.assemble = func(c Config, journal *vfs.OS, r *normalnode.ReplicationConfig) {
		switch c.NodeID {
		case s.configs[m].NodeID:
			r.Roles.Journals = normalnode.NewSharedJournals(heldCopies{journal, hold}, opts.journals)
		case s.configs[0].NodeID:
			r.Roles.Journals = normalnode.NewSharedJournals(heldEnds{journal, end}, opts.journals)
		}
	}
	s.run(opts)
	t.Cleanup(hold.release) // before the daemons stop
	t.Cleanup(end.release)
	return s, hold, end, opts
}

// policyFor is the newest policy for daemon m in A's own journal, or nil.
func (s *catchUpCluster) policyFor(m int) (got *record.ReplicaPolicy) {
	s.t.Helper()
	stream := s.own(0)
	j, err := s.serves[0].roles.Journals.(*normalnode.SharedJournals).Journal(s.t.Context(), stream)
	if err != nil {
		s.t.Fatal(err)
	}
	var frames [][]byte
	if err := j.Exclusive(s.t.Context(), func() error { frames = s.framesOf(0, stream); return nil }); err != nil {
		s.t.Fatal(err)
	}
	for _, raw := range frames {
		r, err := record.DecodeNormal(raw)
		if err != nil {
			s.t.Fatal(err)
		}
		if p, ok := r.Payload.(record.ReplicaPolicy); ok && p.Replica.String() == s.configs[m].NodeID {
			got = &p
		}
	}
	return got
}

// installed is the checkpoint that daemon m installed in place of older frames, or "".
func (s *catchUpCluster) installed(m int) string {
	s.t.Helper()
	disk := s.disk(m)
	defer func() { _ = disk.Close() }()
	d, _, ok, err := receiver.InstalledManifest(s.t.Context(), disk, s.auth)
	if err != nil {
		s.t.Fatal(err)
	}
	if !ok {
		return ""
	}
	return hex.EncodeToString(d[:])
}

// copied is how far daemon m confirmed its copy of the own journal of daemon of.
func (s *catchUpCluster) copied(of, m int) (through uint64) {
	o, _ := s.serves[of].catchUp.DeliveryObservation()
	for _, l := range o.Lag {
		if l.Stream == s.own(of) && l.Replica.Node.String() == s.configs[m].NodeID {
			through = l.Through
		}
	}
	return through
}

// fallBehind holds the copies of daemon m back while writer writes, until A has a checkpoint
// of what m does not have.
func (s *catchUpCluster) fallBehind(m, writer int, hold *copyHold) {
	s.t.Helper()
	s.must(writer, createCommand(s.root(writer), "before"))
	s.converged(writer, s.own(writer), s.lastResult(writer))
	hold.on.Store(true)
	before := s.checkpoints(0)
	for n := range 12 {
		s.must(writer, createCommand(s.root(writer), fmt.Sprint("away ", n)))
	}
	s.await("a checkpoint that the replica does not have", func() bool {
		o := s.checkpoints(0)
		return o.Published > before.Published && o.ProvenCut >= before.ProvenCut+8 && o.Err == nil
	})
	// Each of the 12 files is some frames of the writer's journal.
	if end, now := s.lastResult(writer), s.copied(writer, m); now+12 > end {
		s.t.Fatalf("the replica is not behind: it has %d of %d frames", now, end)
	}
}

// B or C has none of the newer frames when A publishes a checkpoint. The operator asks at A,
// by the real command, and the replica installs that checkpoint. A then ends the order, later
// writes reach the replica, and its restart goes as far as one does today.
func TestReplicaResyncThreeDaemons(t *testing.T) {
	for m, writer := range map[int]int{1: 2, 2: 1} {
		t.Run(map[int]string{1: "B", 2: "C"}[m], func(t *testing.T) {
			s, hold, end, opts := resyncCluster(t, m)
			s.fallBehind(m, writer, hold)
			end.on.Store(true)
			var out bytes.Buffer
			err := Run(t.Context(), resyncArgs(s.configs[0], s.configs[0].VolumeID, s.configs[m].NodeID), &out, io.Discard)
			hold.release()
			if !replicaResyncBuilt {
				if err == nil || !strings.Contains(err.Error(), "not built") || out.Len() != 0 {
					t.Fatalf("%q, %v", out.String(), err)
				}
				s.converged(writer, s.own(writer), s.lastResult(writer))
				t.Skip("the core of the resync is not here yet (replicaResyncBuilt)")
			}
			if err != nil {
				t.Fatal(err)
			}
			s.resynced(m, writer, out.Bytes(), end)
			s.inspectedAll(m)
			s.restartedAfter(m, writer, opts)
		})
	}
}

// resynced follows the order that the command printed to its end.
func (s *catchUpCluster) resynced(m, writer int, printed []byte, end *copyHold) {
	s.t.Helper()
	var order admin.ReplicaResync
	if err := json.Unmarshal(printed, &order); err != nil || order.Replica != s.configs[m].NodeID || order.Already {
		s.t.Fatalf("%s, %v", printed, err)
	}
	s.await("the installed checkpoint", func() bool { return s.installed(m) == order.Checkpoint })
	end.release()
	s.await("the end of the order", func() bool { return s.policyFor(m).Policy == record.PolicyIncremental })
	if p := s.policyFor(m); p.Serial != order.PolicySerial+1 || p.Reason != record.PolicyReasonResyncComplete {
		s.t.Fatalf("the order %+v ended by %+v", order, p)
	}
	for _, by := range []int{writer, m} {
		s.must(by, createCommand(s.root(by), fmt.Sprint("after, by ", by)))
		s.converged(by, s.own(by), s.lastResult(by))
	}
}

// inspectOnce runs replica-inspect for daemon m once.
func (s *catchUpCluster) inspectOnce(m int, slot uint64) (got admin.ReplicaInspection, err error) {
	s.t.Helper()
	var out bytes.Buffer
	args := []string{"replica-inspect", "--config", configName(s.configs[m]), "--volume", s.configs[m].VolumeID, "--slot", fmt.Sprint(slot)}
	if err := Run(s.t.Context(), args, &out, io.Discard); err != nil {
		if out.Len() != 0 {
			s.t.Errorf("daemon %d printed %q beside %v", m, out.String(), err)
		}
		return got, err
	}
	return got, json.Unmarshal(out.Bytes(), &got)
}

// inspectedAll is inspectedAt for the newest slot, which it looks for. Daemon m also has the view at
// the end of its checkpoint, and refuses a slot before that.
func (s *catchUpCluster) inspectedAll(m int) {
	s.t.Helper()
	newest := s.checkpoints(0).ProvenCut
	for ; ; newest++ {
		if _, err := s.inspectOnce(0, newest+1); err != nil {
			if !strings.Contains(err.Error(), "A has not published this slot") {
				s.t.Fatal(err)
			}
			break
		}
	}
	from := s.inspectedAt(m, newest, 14)
	if _, err := s.inspectOnce(m, from.Slot-1); err == nil || !strings.Contains(err.Error(), "below the cut") {
		s.t.Fatal(err)
	}
	if got, err := s.inspectOnce(m, from.Slot); err != nil || got.Checkpoint != from {
		s.t.Fatalf("%+v, %v", got, err)
	}
}

// inspectedAt is inspectedBy all three daemons.
func (s *catchUpCluster) inspectedAt(m int, newest uint64, objects int) admin.CheckpointOfView {
	s.t.Helper()
	return s.inspectedBy([]int{0, m, 3 - m}, m, newest, objects)
}

// inspectedBy wants one digest of the slot newest, with so many objects at least, from A and the
// other daemons in who. Daemon m begins its view at the checkpoint that it installed, and says so.
func (s *catchUpCluster) inspectedBy(who []int, m int, newest uint64, objects int) admin.CheckpointOfView {
	s.t.Helper()
	var answers [3]admin.ReplicaInspection
	var errs [3]error
	var asked sync.WaitGroup
	for _, n := range who {
		asked.Go(func() { // a replica may not have the newest frames yet
			for end := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
				if answers[n], errs[n] = s.inspectOnce(n, newest); errs[n] == nil || time.Now().After(end) {
					return
				}
			}
		})
	}
	asked.Wait()
	for _, n := range who {
		if got := answers[n]; errs[n] != nil || got.Digest != answers[0].Digest || got.Objects < objects {
			s.t.Fatalf("daemon %d at slot %d: %+v, %v; A: %+v", n, newest, got, errs[n], answers[0])
		}
	}
	from := answers[m].Checkpoint
	if from.SHA256 != s.installed(m) || from.Slot == 0 || from.Slot >= newest || answers[3-m].Checkpoint != (admin.CheckpointOfView{}) {
		s.t.Fatalf("the views begin at %+v and %+v, slot %d", from, answers[3-m].Checkpoint, newest)
	}
	return from
}

// restartedAfter restarts daemon m alone. Under the same authority its new launch installs the
// authority and gets no session, with or without a resync, and the others go on.
func (s *catchUpCluster) restartedAfter(m, writer int, opts serveOptions) {
	s.t.Helper()
	d := s.installed(m)
	s.stopOne(m)
	s.startOne(m, opts)
	s.await("the restarted replica's install", func() bool { return s.serves[m].node.Replication().Installed() })
	if got := s.installed(m); got != d {
		s.t.Fatalf("the checkpoint after the restart is %q, not %s", got, d)
	}
	if got, err := s.inspectOnce(m, s.checkpoints(0).ProvenCut); err == nil || !strings.Contains(err.Error(), "replication not READY") {
		s.t.Fatalf("a replica without a session tells of its view: %+v, %v", got, err)
	}
	s.must(writer, createCommand(s.root(writer), "after the restart"))
	if got := s.must(writer, fsapi.Command{Operation: fsapi.Lookup, Parent: s.root(writer), Name: "away 11", Unreferenced: true}); got.Attr.Object == (fsapi.ObjectID{}) {
		s.t.Fatal("a file from the time of the hold is gone")
	}
}
