package daemoncli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/snapshot"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
)

const testHolder = "zfs-hold-tool"

// snapshotCluster is the three-daemon cluster with the barrier key on every
// daemon; daemon 0 is A.
type snapshotCluster struct {
	*serveCluster
	auth  record.NormalAuthority
	allow admin.SnapshotAllowlist
}

// newSnapshotCluster starts it and waits for READY.
func newSnapshotCluster(t *testing.T, capture func(*normalnode.Replication, uint64) barrier.Capturer) *snapshotCluster {
	t.Helper()
	s := &snapshotCluster{serveCluster: newServeCluster(t)}
	for m, c := range s.configs {
		c.AllOriginAdmin, c.AllOriginSnapshotHolder = true, testHolder
		writeAllOrigin(t, configName(c), c)
		s.configs[m] = c
	}
	opts := defaultServeOptions
	opts.tick, opts.capture = opts.tick/20, capture
	s.start(opts)
	s.auth = s.install(0, 1)
	s.await("three daemons READY", s.allReady)
	s.await("A's barrier service", func() bool { v, _ := s.serves[0].snapshot.current(); return v != nil })
	s.buildAllowlist()
	return s
}

func (s *snapshotCluster) buildAllowlist() {
	vol := s.auth.Volumes[0].Volume.String()
	guid := 100
	for i, n := range s.auth.Admitted {
		for _, role := range []string{"control", "data", "journal"} {
			e := admin.SnapshotAllowlistEntry{Node: n.String(), Host: fmt.Sprintf("hfs-test%d", i), Dataset: fmt.Sprintf("hfs%d/%s/hfs-run-7/x", i, role),
				DatasetGUID: fmt.Sprint(guid), Role: role, Children: []string{}, EncryptionRoot: "root", KeyID: "k"}
			if role != "control" {
				e.Volume = &vol
			}
			guid++
			s.allow.Entries = append(s.allow.Entries, e)
		}
	}
	slices.SortFunc(s.allow.Entries, func(a, b admin.SnapshotAllowlistEntry) int {
		return strings.Compare(a.Node+"\x00"+a.Dataset, b.Node+"\x00"+b.Dataset)
	})
	s.allow.Schema, s.allow.Run, s.allow.RunK, s.allow.PlanSHA256 = admin.SnapshotAllowlistSchema, uuidN(0x77).String(), "7", strings.Repeat("03", 32)
	s.allow.Cluster, s.allow.Closure, s.allow.HoldPrefix = s.auth.Cluster.String(), s.auth.Closure.String(), "hfs_canary_7_"
}

func (s *snapshotCluster) call(m int, r admin.SnapshotRequest) (admin.SnapshotReply, error) {
	return admin.CallSnapshot(s.t.Context(), filepath.Join(s.configs[m].ControlDir, serveAdminSocket), r)
}

// request asks daemon m for a barrier over set under authority auth.
func (s *snapshotCluster) request(m int, set record.UUID, auth record.NormalAuthority) (admin.SnapshotReply, error) {
	t := s.t
	t.Helper()
	allow, err := admin.EncodeSnapshotAllowlist(s.allow)
	if err != nil {
		t.Fatal(err)
	}
	h, err := record.NormalAuthorityHash(auth)
	if err != nil {
		t.Fatal(err)
	}
	d := sha256.Sum256(allow)
	raw, err := admin.EncodeSnapshotBarrierRequest(admin.SnapshotBarrierRequest{Schema: admin.SnapshotBarrierRequestSchema, Closure: s.allow.Closure, Set: set.String(),
		AllowlistSHA256: hex.EncodeToString(d[:]), PlanSHA256: s.allow.PlanSHA256, ExpectedAuthoritySHA256: hex.EncodeToString(h[:]), Kind: "clean",
		Deadlines: admin.SnapshotDeadlines{GateMS: 30000, CutMS: 30000, HoldMS: 120000}})
	if err != nil {
		t.Fatal(err)
	}
	return s.call(m, admin.SnapshotRequest{Operation: admin.OpSnapshotBarrierRequest, Request: raw, Allowlist: allow})
}

func (s *snapshotCluster) status(m int, set record.UUID) (admin.SnapshotReply, error) {
	return s.call(m, admin.SnapshotRequest{Operation: admin.OpSnapshotBarrierStatus, Set: set.String()})
}

func (s *snapshotCluster) awaitPhase(set record.UUID, phase string) admin.SnapshotBarrierStatus {
	s.t.Helper()
	var last admin.SnapshotReply
	s.await(phase+" of "+set.String(), func() bool {
		last, _ = s.status(0, set)
		return last.Status != nil && last.Status.Phase == phase
	})
	return *last.Status
}

func (s *snapshotCluster) hold(set record.UUID, auth record.NormalAuthority) {
	s.t.Helper()
	s.await("the barrier is accepted", func() bool { // a new service answers step-running until it is open
		r, err := s.request(0, set, auth)
		if err != nil && r.Refusal != barrier.RefuseStepRunning {
			s.t.Fatalf("request: %+v %v", r, err)
		}
		return err == nil
	})
	s.awaitPhase(set, "HELD")
}

func (s *snapshotCluster) ack(set record.UUID, e admin.SnapshotAllowlistEntry) (admin.SnapshotReply, error) {
	s.t.Helper()
	tag := s.allow.HoldPrefix + set.String()
	d := sha256.Sum256([]byte(e.Dataset))
	raw, err := admin.EncodeSnapshotHoldAck(admin.SnapshotHoldAckDoc{Schema: admin.SnapshotHoldAckSchema, Set: set.String(), Node: e.Node, Dataset: e.Dataset, DatasetGUID: e.DatasetGUID,
		Snapshot: e.Dataset + "@" + tag, SnapshotGUID: "5", CreateTXG: "6", HoldTag: tag, Holder: testHolder, Children: []admin.SnapshotAckChild{}, EntrySHA256: hex.EncodeToString(d[:])})
	if err != nil {
		s.t.Fatal(err)
	}
	return s.call(0, admin.SnapshotRequest{Operation: admin.OpSnapshotHoldAck, Ack: raw})
}

func (s *snapshotCluster) wantPins(m, want int) {
	s.t.Helper()
	pins, err := s.serves[m].snapshot.Pins()
	if err != nil || len(pins) != want {
		s.t.Fatalf("daemon %d: %d pins, want %d (%v)", m, len(pins), want, err)
	}
}

// fixedCapture is a finished checkpoint of the installed authority.
type fixedCapture struct {
	r          *normalnode.Replication
	generation uint64
}

func (c fixedCapture) Capture(context.Context, record.UUID) (barrier.Capture, error) {
	in, ok := c.r.SnapshotInstalled()
	h, err := record.NormalAuthorityHash(in.Authority)
	if err != nil || !ok || in.Generation != c.generation {
		return barrier.Capture{}, fmt.Errorf("capture under another install: %w", err)
	}
	a, v := in.Authority, in.Authority.Volumes[0]
	stream := record.OriginStream{Cluster: a.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Origin: a.Sequencer.Node, Journal: uuidN(0x81)}
	cert := record.NormalRef{Stream: stream, Sequence: 6, Creator: a.Sequencer, Kind: record.NormalSelectionKind, SHA256: record.Hash{6}}
	return barrier.Capture{Authority: h, Checkpoint: record.Hash{0x0c},
		Cuts:   []record.NormalCut{{Volume: v.Volume, Selected: record.SelectedRef{Slot: record.OrderedSlot{Authority: h, Sequencer: a.Sequencer, Serial: 2}, Certificate: cert}}},
		Floors: []snapshot.Floor{{Stream: stream, Floor: 1}}}, nil
}

func withFixedCapture(r *normalnode.Replication, generation uint64) barrier.Capturer {
	return fixedCapture{r, generation}
}

// The key needs the admin socket and a holder an ack can carry.
func TestSnapshotHolderKey(t *testing.T) {
	refusedConfigs(t, map[string]func(*Config){
		"without all_origin": func(c *Config) { c.AllOrigin, c.AllOriginAuthority, c.AllOriginSnapshotHolder = false, "", testHolder },
		"without admin":      func(c *Config) { c.AllOriginSnapshotHolder = testHolder },
		"not printable":      func(c *Config) { c.AllOriginAdmin, c.AllOriginSnapshotHolder = true, "a\nb" },
		"too long":           func(c *Config) { c.AllOriginAdmin, c.AllOriginSnapshotHolder = true, strings.Repeat("a", 256) },
	})
}

// Without the key the admin socket denies the barrier operations and no log,
// gate or service exists; the goroutines are those of the admin socket alone.
// TestW1KeysAbsentChangeNothing proves the same for the configuration without
// any key.
func TestSnapshotKeyAbsent(t *testing.T) {
	s := newServeCluster(t)
	serve := startSolo(t, s, 0, defaultServeOptions, func(c *Config) { c.AllOriginAdmin = true })
	soloAuthority(t, s, 0)
	if ok, err := serve.node.InstallAuthority(); !ok || err != nil {
		t.Fatalf("install: %v %v", ok, err)
	}
	if _, ok := serve.node.Replication().SnapshotInstalled(); ok || serve.snapshot != nil || serve.node.Replication().SnapshotChanged() != nil {
		t.Fatal("barrier state without its key")
	}
	if _, err := os.Lstat(filepath.Join(s.configs[0].ControlDir, snapshotLogName)); !os.IsNotExist(err) {
		t.Fatalf("barrier log without its key: %v", err)
	}
	if r, err := admin.CallSnapshot(t.Context(), filepath.Join(s.configs[0].ControlDir, serveAdminSocket), admin.SnapshotRequest{Operation: admin.OpSnapshotBarrierStatus, Set: uuidN(0x51).String()}); err == nil || r.Refusal != "" {
		t.Fatalf("status without the key: %+v %v", r, err)
	}
}

// The daemon as configured has no checkpoint producer: A refuses a barrier
// before any effect, B answers that it is not the sequencer.
func TestSnapshotRefusedWithoutAProducer(t *testing.T) {
	s := newSnapshotCluster(t, nil)
	if r, err := s.request(0, uuidN(0x51), s.auth); err == nil || r.Refusal != barrier.RefuseConflict {
		t.Fatalf("A: %+v %v", r, err)
	}
	if r, err := s.request(1, uuidN(0x51), s.auth); err == nil || r.Refusal != barrier.RefuseNotSequencer {
		t.Fatalf("B: %+v %v", r, err)
	}
	if st, err := os.Stat(filepath.Join(s.configs[0].ControlDir, snapshotLogName)); err != nil || st.Size() != 0 {
		t.Fatalf("a refused request reached the log: %v %v", st, err)
	}
	s.wantPins(0, 0)
}

// A whole barrier over the admin socket of a running A.
func TestSnapshotBarrierOverTheSocket(t *testing.T) {
	s := newSnapshotCluster(t, withFixedCapture)
	set := uuidN(0x51)
	s.hold(set, s.auth)
	for _, e := range s.allow.Entries {
		if r, err := s.ack(set, e); err != nil {
			t.Fatalf("ack: %+v %v", r, err)
		}
	}
	if st := s.awaitPhase(set, "RELEASED"); *st.Outcome != "CAPTURED" || !st.Pinned {
		t.Fatalf("released: %+v", st)
	}
	s.wantPins(0, 1)
}

// Every install ends a held barrier with ABORTED(transition), the identical
// authority included, and a new service takes over: it still knows the ended
// set, holds its pins and runs the next barrier.
func TestSnapshotInstallEndsTheBarrier(t *testing.T) {
	s := newSnapshotCluster(t, withFixedCapture)
	a := s.serves[0].node.Replication()
	next := s.auth
	next.ManifestVersion++
	for i, auth := range []record.NormalAuthority{s.auth, next} {
		set := uuidN(byte(0x51 + i))
		s.hold(set, s.auth)
		old, _ := s.serves[0].snapshot.current()
		if err := a.Install(auth); err != nil {
			t.Fatal(err)
		}
		if st := s.awaitPhase(set, "ABORTED"); *st.AbortReason != "transition" || !st.Pinned {
			t.Fatalf("install %d: %+v", i, st)
		}
		s.await("a new service", func() bool { v, _ := s.serves[0].snapshot.current(); return v != nil && v != old })
		if st := s.awaitPhase(set, "ABORTED"); *st.AbortReason != "transition" {
			t.Fatalf("install %d, new service: %+v", i, st)
		}
		s.wantPins(0, i+1)
		s.await("B's session again", func() bool { return a.OwnerOriginReady() == nil || i == 1 })
	}
}

// While the transition abort cannot be made durable the old service stays,
// nothing is admitted for the new install, and no other outcome is reported.
func TestSnapshotReplacementNeedsTheAbort(t *testing.T) {
	s := newSnapshotCluster(t, withFixedCapture)
	set := uuidN(0x51)
	s.hold(set, s.auth)
	snap := s.serves[0].snapshot
	old, generation := snap.current()
	if err := snap.log.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.serves[0].node.Replication().Install(s.auth); err != nil {
		t.Fatal(err)
	}
	s.await("a failed abort is reported", func() bool { return strings.Contains(s.logs[0].String(), "snapshot barrier") })
	if v, g := snap.current(); v != old || g != generation {
		t.Fatal("the service was replaced without a durable abort")
	}
	if r, err := s.status(0, set); err != nil || r.Status.Outcome != nil {
		t.Fatalf("status: %+v %v", r.Status, err)
	}
	s.cancels[0]() // its log is closed already, so the close reports an error
	if err := <-s.done[0]; err == nil {
		t.Fatal("a second close of the log succeeded")
	}
	s.done[0] = nil
}

// A daemon that stopped under a held barrier is not A in its next lifetime:
// it holds the pins of its log and refuses the operations. Once an authority
// names it A again, the interrupted set ends with ABORTED(restart).
func TestSnapshotRestartHoldsThePins(t *testing.T) {
	s := newSnapshotCluster(t, withFixedCapture)
	set := uuidN(0x51)
	s.hold(set, s.auth)
	s.stop()
	opts := defaultServeOptions
	opts.capture = withFixedCapture
	serve := startSolo(t, s.serveCluster, 0, opts, func(*Config) {})
	s.await("the pins of the log", func() bool { p, err := serve.snapshot.Pins(); return err == nil && len(p) == 1 })
	if r, err := s.status(0, set); err == nil || r.Refusal != barrier.RefuseNotSequencer {
		t.Fatalf("status: %+v %v", r, err)
	}
	id := serve.node.Identity()
	auth := s.auth
	auth.Sequencer = record.Launch{Node: id.Node, Incarnation: id.Incarnation}
	if err := serve.node.Replication().Install(auth); err != nil {
		t.Fatal(err)
	}
	if st := s.awaitPhase(set, "ABORTED"); *st.AbortReason != "restart" || !st.Pinned {
		t.Fatalf("after the restart: %+v", st)
	}
	s.wantPins(0, 1)
}

// A damaged log refuses the start: nothing may run without its pins.
func TestSnapshotDamagedLogRefusesTheStart(t *testing.T) {
	s := newServeCluster(t)
	c := s.configs[0]
	c.AllOriginAdmin, c.AllOriginSnapshotHolder = true, testHolder
	writeAllOrigin(t, configName(c), c)
	raw := append([]byte{0, 0, 0, 40, 1, 2, 3, 4}, make([]byte, 80)...)
	if err := os.WriteFile(filepath.Join(c.ControlDir, snapshotLogName), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := startReplicationServe(t.Context(), c, nil, defaultServeOptions); err == nil || !strings.Contains(err.Error(), "damaged entry") {
		t.Fatalf("start over a damaged log: %v", err)
	}
}
