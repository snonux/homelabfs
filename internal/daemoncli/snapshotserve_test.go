package daemoncli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/snapshot"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
)

const testHolder = "zfs-hold-tool"

// snapshotCluster is the three-daemon cluster with the barrier key on every
// daemon; daemon 0 is A.
type snapshotCluster struct {
	*serveCluster
	leads     int // the daemon that leads the order
	auth      record.NormalAuthority
	allow     admin.SnapshotAllowlist
	edit      func(*serveOptions)     // of every start, or nil
	deadlines admin.SnapshotDeadlines // of a request; zero: long ones
}

// newSnapshotCluster starts it and waits for READY.
func newSnapshotCluster(t *testing.T, capture func(*normalnode.Replication, uint64) barrier.Capturer) *snapshotCluster {
	t.Helper()
	s := &snapshotCluster{serveCluster: newServeCluster(t)}
	s.begin(capture)
	return s
}

func (s *snapshotCluster) begin(capture func(*normalnode.Replication, uint64) barrier.Capturer) {
	s.t.Helper()
	for m, c := range s.configs {
		c.AllOriginAdmin, c.AllOriginSnapshotHolder = true, testHolder
		writeAllOrigin(s.t, configName(c), c)
		s.configs[m] = c
	}
	s.start(s.options(capture))
	s.auth = s.install(0, 1)
	s.await("three daemons READY", s.allReady)
	s.await("A's barrier service", func() bool { v, _ := s.serves[0].snapshot.current(); return v != nil })
	s.buildAllowlist()
}

func (s *snapshotCluster) options(capture func(*normalnode.Replication, uint64) barrier.Capturer) serveOptions {
	opts := defaultServeOptions
	opts.tick, opts.capture = opts.tick/20, capture
	if s.edit != nil {
		s.edit(&opts)
	}
	return opts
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
	deadlines := s.deadlines
	if deadlines == (admin.SnapshotDeadlines{}) {
		deadlines = admin.SnapshotDeadlines{GateMS: 30000, CutMS: 30000, HoldMS: 120000}
	}
	d := sha256.Sum256(allow)
	raw, err := admin.EncodeSnapshotBarrierRequest(admin.SnapshotBarrierRequest{Schema: admin.SnapshotBarrierRequestSchema, Closure: s.allow.Closure, Set: set.String(),
		AllowlistSHA256: hex.EncodeToString(d[:]), PlanSHA256: s.allow.PlanSHA256, ExpectedAuthoritySHA256: hex.EncodeToString(h[:]), Kind: "clean",
		Deadlines: deadlines})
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
		last, _ = s.status(s.leads, set)
		if phase == "HELD" && last.Status != nil && last.Status.Outcome != nil { // it ended, and no such phase comes any more
			why := ""
			if r := last.Status.AbortReason; r != nil {
				why = *r
			}
			s.t.Fatalf("set %s ended as %s (%q): %+v, and A says\n%s", set, *last.Status.Outcome, why, *last.Status, s.logs[s.leads])
		}
		return last.Status != nil && last.Status.Phase == phase
	})
	return *last.Status
}

func (s *snapshotCluster) hold(set record.UUID, auth record.NormalAuthority) {
	s.t.Helper()
	s.requested(set, auth)
	s.awaitPhase(set, "HELD")
}

// inTime asks for set too. false: with transactions a set waits until each node has the start at its last slot. With the race detector a node that is behind
// needs more than the 30 s, which are the most that a request can name. The set ends whole then, and an operator asks for another one.
func (s *snapshotCluster) inTime(set record.UUID, auth record.NormalAuthority) bool {
	s.t.Helper()
	s.requested(set, auth)
	late := false
	s.await("an end or HELD of "+set.String(), func() bool {
		r, _ := s.status(s.leads, set)
		if r.Status == nil {
			return false
		}
		late = r.Status.AbortReason != nil && *r.Status.AbortReason == "cut-timeout"
		return late || r.Status.Phase == "HELD" || r.Status.Outcome != nil
	})
	if !late {
		s.awaitPhase(set, "HELD")
	}
	return !late
}

func (s *snapshotCluster) requested(set record.UUID, auth record.NormalAuthority) {
	s.t.Helper()
	s.await("the barrier is accepted", func() bool { // a new service answers step-running until it is open
		r, err := s.request(s.leads, set, auth)
		if err != nil && r.Refusal != barrier.RefuseStepRunning {
			s.t.Fatalf("request: %+v %v", r, err)
		}
		return err == nil
	})
}

// retried repeats do for as long as the daemon answers that the caller should:
// with step-running, or with one of also. The daemon says so by the clock, more
// often the slower the machine is, so only the time of the whole test run
// limits it.
func retried[T any](t *testing.T, do func() (T, error), also ...string) (T, error) {
	t.Helper()
	for {
		out, err := do()
		if err == nil || !slices.ContainsFunc(append(also, barrier.RefuseStepRunning), func(reason string) bool { return strings.Contains(err.Error(), reason) }) {
			return out, err
		}
		if t.Context().Err() != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (s *snapshotCluster) ack(set record.UUID, e admin.SnapshotAllowlistEntry) (admin.SnapshotReply, error) {
	s.t.Helper()
	return retried(s.t, func() (admin.SnapshotReply, error) {
		return s.call(s.leads, admin.SnapshotRequest{Operation: admin.OpSnapshotHoldAck, Ack: s.ackBytes(set, e)})
	})
}

// release runs a backup-release at daemon m until it is through.
func (s *snapshotCluster) release(m int, in admin.BackupReleaseInput) (admin.BackupReleaseResult, error) {
	s.t.Helper()
	return retried(s.t, func() (admin.BackupReleaseResult, error) {
		return s.serves[m].snapshot.BackupRelease(s.t.Context(), in)
	}, barrier.RefusePartner, barrier.RefuseReleasePending)
}

func (s *snapshotCluster) ackBytes(set record.UUID, e admin.SnapshotAllowlistEntry) []byte {
	s.t.Helper()
	tag := s.allow.HoldPrefix + set.String()
	d := sha256.Sum256([]byte(e.Dataset))
	raw, err := admin.EncodeSnapshotHoldAck(admin.SnapshotHoldAckDoc{Schema: admin.SnapshotHoldAckSchema, Set: set.String(), Node: e.Node, Dataset: e.Dataset, DatasetGUID: e.DatasetGUID,
		Snapshot: e.Dataset + "@" + tag, SnapshotGUID: "5", CreateTXG: "6", HoldTag: tag, Holder: testHolder, Children: []admin.SnapshotAckChild{}, EntrySHA256: hex.EncodeToString(d[:])})
	if err != nil {
		s.t.Fatal(err)
	}
	return raw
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
// gate or service exists. TestW1KeysAbsentChangeNothing also counts files and
// goroutines, for the configuration without any key.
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
	if _, err := os.Lstat(filepath.Join(s.configs[0].ControlDir, snapshotBookName)); !os.IsNotExist(err) {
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
	if e, err := s.serves[0].snapshot.book.Entries(t.Context()); err != nil || len(e) != 0 {
		t.Fatalf("a refused request reached the log: %v %v", e, err)
	}
	s.wantPins(0, 0)
	if defaultServeOptions.capture != nil || defaultServeOptions.assemble != nil {
		t.Fatal("the daemon's own options wire a capture")
	}
	for m, serve := range s.serves {
		if _, on := serve.node.CheckpointObservation(); on || serve.node.CheckpointCapturer(1) != nil {
			t.Fatalf("daemon %d runs a producer", m)
		}
		if _, err := os.Lstat(filepath.Join(s.configs[m].ControlDir, "normal-journal", closurestore.Root)); !os.IsNotExist(err) {
			t.Fatalf("daemon %d has a checkpoint store: %v", m, err)
		}
	}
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
	a, b := s.serves[0].node.Replication(), s.serves[1].node.Replication()
	next := s.auth
	next.ManifestVersion++
	for i, auth := range []record.NormalAuthority{s.auth, next} {
		set := uuidN(byte(0x51 + i))
		s.hold(set, s.auth)
		old, _ := s.serves[0].snapshot.current()
		if err := errors.Join(b.Install(auth), a.Install(auth)); err != nil {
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
		s.await("B's session again", func() bool { return a.OwnerOriginReady() == nil })
	}
}

// bookPhases are the phases of set that daemon m knows.
func (s *snapshotCluster) bookPhases(m int, set record.UUID) (phases []string) {
	s.t.Helper()
	entries, err := s.serves[m].snapshot.book.Entries(s.t.Context())
	if err != nil {
		s.t.Fatal(err)
	}
	for _, e := range entries {
		if b, err := snapshot.DecodeBarrier(e.Body); e.Kind == snapshot.BarrierKind && err == nil && b.Set == set {
			phases = append(phases, b.Phase.String())
		}
	}
	return phases
}

// bb5, over three daemons: A never learns that B promised its authority to a
// new pair. Every hold-ack arrives, A's own authority still says it is A, and
// yet the set does not end: B refuses the decision, or cannot be asked. No
// terminal record exists anywhere.
func TestSnapshotUnawareSequencerNeverReleases(t *testing.T) {
	s := newSnapshotCluster(t, withFixedCapture)
	set := uuidN(0x51)
	s.hold(set, s.auth)
	s.serves[1].node.Replication().Authorizer().Uninstall() // B left the authority; A was not told
	n := len(s.allow.Entries)
	for i, e := range s.allow.Entries {
		if r, err := s.ack(set, e); err != nil || r.Status.Phase != "HELD" {
			t.Fatalf("ack %d of %d: %+v %v", i, n, r, err)
		}
	}
	for range 5 {
		if r, err := s.status(0, set); err != nil || r.Status.Outcome != nil || r.Status.Phase != "HELD" {
			t.Fatalf("status: %+v %v", r.Status, err)
		}
	}
	for m := range 2 {
		if p := s.bookPhases(m, set); slices.Contains(p, "RELEASED") {
			t.Fatalf("daemon %d: %v", m, p)
		}
	}
}

// restarted starts the three daemons again and installs an authority that
// names the new launches, A and B being daemons a and b.
func (s *snapshotCluster) restarted(a, b int, capture func(*normalnode.Replication, uint64) barrier.Capturer) {
	s.t.Helper()
	s.pairs++
	s.relaunched(a, b, capture)
	s.await("the next service", func() bool { v, _ := s.serves[a].snapshot.current(); return v != nil })
}

// relaunched is restarted without a new epoch, and waits for no service.
func (s *snapshotCluster) relaunched(a, b int, capture func(*normalnode.Replication, uint64) barrier.Capturer) {
	s.t.Helper()
	s.stop()
	for _, c := range s.configs { // the lab's controller would replace it by a transition
		if err := os.Remove(c.AllOriginAuthority); err != nil {
			s.t.Fatal(err)
		}
	}
	s.start(s.options(capture))
	s.auth = s.install(a, b)
}

// N1 of the second ab5 review: an operator who installs a new pair with the old
// epoch gets no service and no admission, and the shared node's log says why.
// A higher epoch is the way out.
func TestSnapshotReusedEpochIsReported(t *testing.T) {
	for _, next := range [][2]int{{0, 1}, {0, 2}, {2, 1}} {
		t.Run(fmt.Sprint(next), func(t *testing.T) {
			s := newSnapshotCluster(t, withFixedCapture)
			s.relaunched(next[0], next[1], withFixedCapture)
			s.await("the report", func() bool {
				return slices.ContainsFunc(s.logs[:], func(l *syncBuffer) bool {
					return strings.Contains(l.String(), "needs an authority with a higher epoch")
				})
			})
			a := s.serves[next[0]]
			if v, _ := a.snapshot.current(); v != nil || len(a.node.Replication().SnapshotHolds()) == 0 {
				t.Fatalf("a second pair serves in one epoch: holds %v", a.node.Replication().SnapshotHolds())
			}
			s.restarted(next[0], next[1], withFixedCapture)
		})
	}
}

// A stop under a held barrier: the next sequencer, the same node or B, ends
// the set with ABORTED(restart) from the records in A's stream and on B, and
// both hold its pins. A node without an authority holds those it knows.
func TestSnapshotNextSequencerEndsTheSet(t *testing.T) {
	for _, next := range [][2]int{{0, 1}, {1, 2}, {2, 0}} {
		t.Run(fmt.Sprint(next), func(t *testing.T) {
			s := newSnapshotCluster(t, withFixedCapture)
			set := uuidN(0x51)
			s.hold(set, s.auth)
			s.restarted(next[0], next[1], withFixedCapture)
			r, err := s.status(next[0], set)
			if err != nil || r.Status.Phase != "ABORTED" || *r.Status.AbortReason != "restart" || !r.Status.Pinned {
				t.Fatalf("after the restart: %+v %v", r.Status, err)
			}
			s.wantPins(next[0], 1)
			s.wantPins(next[1], 1)
			if r, err := s.status(next[1], set); err == nil || r.Refusal != barrier.RefuseNotSequencer {
				t.Fatalf("B answers for A: %+v %v", r, err)
			}
		})
	}
}

type closeFunc func() error

func (f closeFunc) Close() error { return f() }

// A daemon stops while a barrier runs (uc5), also when another service takes
// longer to close than the barrier's driver sleeps: the driver asks the node
// whether its authority still holds, and the node's Close waits for the driver.
func TestSnapshotDaemonStopsDuringABarrier(t *testing.T) {
	s := newSnapshotCluster(t, withFixedCapture)
	s.hold(uuidN(0x51), s.auth)
	// Attached last, so closed before the barrier service.
	if err := s.serves[0].node.Attach(closeFunc(func() error { time.Sleep(300 * time.Millisecond); return nil })); err != nil {
		t.Fatal(err)
	}
	s.cancels[0]()
	var err error
	select {
	case err = <-s.done[0]:
	case <-time.After(30 * time.Second):
		err = errors.New("the daemon does not stop")
	}
	s.done[0] = nil // the cleanup would wait for it without a bound
	if err != nil {
		t.Fatal(err)
	}
}

// The records are in A's stream: without its book A still knows them, and
// the start scans them again.
func TestSnapshotRecordsSurviveInTheStream(t *testing.T) {
	s := newSnapshotCluster(t, withFixedCapture)
	set := uuidN(0x51)
	s.hold(set, s.auth)
	s.stop()
	for _, m := range []int{0, 1} { // B's copy too
		if err := os.Remove(filepath.Join(s.configs[m].ControlDir, snapshotBookName)); err != nil {
			t.Fatal(err)
		}
	}
	serve := startSolo(t, s.serveCluster, 0, defaultServeOptions, func(*Config) {})
	if p, err := serve.snapshot.Pins(); err != nil || len(p) != 1 {
		t.Fatalf("%d pins from the stream: %v", len(p), err)
	}
	if r, err := s.status(0, set); err == nil || r.Refusal != barrier.RefuseNotSequencer {
		t.Fatalf("status: %+v %v", r, err)
	}
}

// A named without B runs no service, admits nothing and reports no pins; it
// opens once B is READY.
func TestSnapshotServiceNeedsB(t *testing.T) {
	s := newSnapshotCluster(t, withFixedCapture)
	a := s.serves[0]
	next := s.auth
	next.OwnerPartner.Incarnation = uuidN(0x66) // a launch that never answers
	a.faults.forget()
	before := len(s.logs[0].String()) // A reported while B was not READY at the start
	if err := a.node.Replication().Install(next); err != nil {
		t.Fatal(err)
	}
	s.await("a report", func() bool { return strings.Contains(s.logs[0].String()[before:], `"error":"snapshot barrier`) })
	if v, _ := a.snapshot.current(); v != nil {
		t.Fatal("a service without B")
	}
	if _, err := a.snapshot.Pins(); err == nil {
		t.Fatal("A reported pins it cannot know")
	}
	if r, err := s.request(0, uuidN(0x51), next); err == nil || r.Refusal != barrier.RefuseStepRunning {
		t.Fatalf("request: %+v %v", r, err)
	}
	if err := a.node.Replication().Install(s.auth); err != nil {
		t.Fatal(err)
	}
	s.await("the service", func() bool { v, _ := a.snapshot.current(); return v != nil })
}

// N1 of the third bb5 review. When B's store fails, A sees only that B did not
// store, so B's own log names the cause, and not each time A asks again.
func TestSnapshotBReportsItsStoresError(t *testing.T) {
	s := newSnapshotCluster(t, withFixedCapture)
	a := s.serves[0].node.Replication()
	in, _ := a.SnapshotInstalled()
	link := a.SnapshotLink(in)
	for range 3 {
		answer, err := link.Ask(t.Context(), record.SnapshotAsk{Op: record.SnapshotStore, Item: record.SnapshotItemRecord, Body: []byte("no record")})
		if err != nil || answer.State != record.SnapshotBusy {
			t.Fatalf("%+v %v", answer, err)
		}
	}
	if n := strings.Count(s.logs[1].String(), "snapshot records, as the owner partner"); n != 1 {
		t.Fatalf("%d reports of one cause:\n%s", n, s.logs[1])
	}
}

// N3 of the fourth bb5 review: a cause that comes back after it had ended is
// reported again, although the daemon logged nothing else in between. Only a
// good answer to the same operation ends it: while B cannot store, A's
// retries still fetch.
func TestSnapshotBReportsAReturningError(t *testing.T) {
	s := newSnapshotCluster(t, withFixedCapture)
	s.hold(uuidN(0x51), s.auth) // B holds records
	a := s.serves[0].node.Replication()
	in, _ := a.SnapshotInstalled()
	link := a.SnapshotLink(in)
	ask := func(want uint8, ask record.SnapshotAsk) record.SnapshotAnswer {
		t.Helper()
		answer, err := link.Ask(t.Context(), ask)
		if err != nil || answer.State != want {
			t.Fatalf("%+v %v", answer, err)
		}
		return answer
	}
	bad := record.SnapshotAsk{Op: record.SnapshotStore, Item: record.SnapshotItemRecord, Body: []byte("no record")}
	reports := func(want int) {
		t.Helper()
		if n := strings.Count(s.logs[1].String(), `"error":"snapshot records, as the owner partner`); n != want {
			t.Fatalf("%d reports, not %d:\n%s", n, want, s.logs[1])
		}
	}
	ask(record.SnapshotBusy, bad)
	held := ask(record.SnapshotOK, record.SnapshotAsk{Op: record.SnapshotFetch})
	ask(record.SnapshotBusy, bad)
	reports(1)
	ask(record.SnapshotOK, record.SnapshotAsk{Op: record.SnapshotStore, Item: held.Item, Body: held.Body})
	ask(record.SnapshotBusy, bad)
	reports(2)
}

// jc5, the same on A: a failed install is reported once while the fault lasts,
// and again when the identical fault returns after a service had opened. The
// test runs A's loop itself, so that no other message comes in between.
func TestSnapshotAReportsAReturningError(t *testing.T) {
	s := newSnapshotCluster(t, withFixedCapture)
	a, b := s.serves[0].snapshot, s.serves[1].snapshot
	a.cancel()
	<-a.done
	const cause = "snapshot barrier: snapshot book: B returned no item 0"
	before := strings.Count(s.logs[0].String(), cause)
	s.serves[0].faults.forget()
	attempt := func() error {
		if old, _ := a.current(); old != nil { // as if the authority was installed again
			a.set(nil, 0, nil)
			old.Close()
		}
		err := a.reconcile(t.Context())
		if err != nil {
			a.report(reportOpen, err)
		}
		return err
	}
	for round := 1; round <= 2; round++ {
		b.repl.AnswerSnapshots(nil) // every answer is BUSY
		for range 3 {
			if err := attempt(); err == nil {
				t.Fatal("a service without B")
			}
		}
		if n := strings.Count(s.logs[0].String(), cause) - before; n != round {
			t.Fatalf("round %d: %d reports:\n%s", round, n, s.logs[0])
		}
		b.repl.AnswerSnapshots(b.answer)
		if err := attempt(); err != nil {
			t.Fatal(err)
		}
	}
}

// N2 of the 9b5 review. The install closes admission until the service of
// that install is built, and then it opens: a daemon with the key would
// otherwise answer BUSY to every write for ever. The barrier's hold follows.
func TestSnapshotServiceOpensAdmission(t *testing.T) {
	var building atomic.Pointer[[]string]
	s := newSnapshotCluster(t, func(r *normalnode.Replication, generation uint64) barrier.Capturer {
		h := r.SnapshotHolds()
		building.Store(&h)
		return withFixedCapture(r, generation)
	})
	a := s.serves[0].node.Replication()
	open := func() bool { return len(a.SnapshotHolds()) == 0 }
	s.await("admission", open)
	if h := building.Load(); h == nil || !slices.Equal(*h, []string{"install"}) {
		t.Fatalf("holds while the service was built: %v", h)
	}
	set := uuidN(0x51)
	s.hold(set, s.auth)
	if h := a.SnapshotHolds(); !slices.Equal(h, []string{"snapshot-barrier"}) {
		t.Fatalf("holds under HELD: %v", h)
	}
	if err := errors.Join(s.serves[1].node.Replication().Install(s.auth), a.Install(s.auth)); err != nil {
		t.Fatal(err)
	}
	s.awaitPhase(set, "ABORTED")
	s.await("admission after the next install", open)
}

// The daemon wires the checks of the node into its service: when A loses its
// roles, the pause of a running barrier ends. A cannot ask B any more, so it
// reports no end; the next install ends the set.
func TestSnapshotServiceUsesTheNodesChecks(t *testing.T) {
	s := newSnapshotCluster(t, withFixedCapture)
	set := uuidN(0x51)
	s.hold(set, s.auth)
	a := s.serves[0].node.Replication()
	a.Authorizer().Uninstall()
	s.await("the end of the pause", func() bool { return !slices.Contains(a.SnapshotHolds(), "snapshot-barrier") })
	if r, err := s.status(0, set); err != nil || r.Status.Outcome != nil {
		t.Fatalf("an end without B: %+v %v", r.Status, err)
	}
	if p := slices.Concat(s.bookPhases(0, set), s.bookPhases(1, set)); slices.Contains(p, "ABORTED") {
		t.Fatalf("a terminal record without B: %v", p)
	}
	if err := errors.Join(s.serves[1].node.Replication().Install(s.auth), a.Install(s.auth)); err != nil {
		t.Fatal(err)
	}
	if st := s.awaitPhase(set, "ABORTED"); *st.AbortReason != "transition" {
		t.Fatalf("after the next install: %+v", st)
	}
}

// The daemon's stop closes the service: a held set stays as it is.
func TestSnapshotStopClosesTheService(t *testing.T) {
	s := newSnapshotCluster(t, withFixedCapture)
	set := uuidN(0x51)
	s.hold(set, s.auth)
	service, _ := s.serves[0].snapshot.current()
	s.stop()
	if _, err := service.BarrierRelease(t.Context(), set.String(), true); err == nil || !strings.Contains(err.Error(), barrier.RefuseStepRunning) {
		t.Fatalf("the service outlived its daemon: %v", err)
	}
}

func TestSnapshotServiceNeedsBForABarrier(t *testing.T) {
	s := newSnapshotCluster(t, withFixedCapture)
	s.stopOne(1)
	s.await("A misses B", func() bool { return s.serves[0].node.Replication().OwnerOriginReady() != nil })
	if r, err := s.request(0, uuidN(0x51), s.auth); err == nil || r.Refusal != barrier.RefuseConflict {
		t.Fatalf("request without B: %+v %v", r, err)
	}
}

// movingTransition is an attempt that has not reached SERVING.
type movingTransition struct{}

func (movingTransition) Status() transition.Status { return transition.Status{State: "RECOVERING"} }

// N1: the service's Current also reads the attached transitions.
func TestSnapshotServiceSeesATransition(t *testing.T) {
	s := newServeCluster(t)
	serve := startSolo(t, s, 0, defaultServeOptions, func(c *Config) {
		c.AllOriginAdmin, c.AllOriginReadiness, c.AllOriginSnapshotHolder = true, true, testHolder
	})
	soloAuthority(t, s, 0)
	if ok, err := serve.node.InstallAuthority(); !ok || err != nil {
		t.Fatalf("install: %v %v", ok, err)
	}
	in, _ := serve.node.Replication().SnapshotInstalled()
	c := serve.snapshot.config(in, &barrier.MemPins{})
	if err := c.Current(); err != nil {
		t.Fatal(err)
	}
	if err := serve.node.AttachTransition(in.Authority.Closure, movingTransition{}); err != nil {
		t.Fatal(err)
	}
	if err := c.Current(); err == nil {
		t.Fatal("a transition does not end a barrier")
	}
}

// A damaged book and a log of the earlier version refuse the start: nothing
// may run without its pins.
func TestSnapshotDamagedRecordsRefuseTheStart(t *testing.T) {
	for name, want := range map[string]string{snapshotBookName: "damaged entry", snapshotOldLogName: "does not read them"} {
		t.Run(name, func(t *testing.T) {
			s := newServeCluster(t)
			c := s.configs[0]
			c.AllOriginAdmin, c.AllOriginSnapshotHolder = true, testHolder
			writeAllOrigin(t, configName(c), c)
			raw := append([]byte{0, 0, 0, 40, 1, 2, 3, 4}, make([]byte, 80)...)
			if err := os.WriteFile(filepath.Join(c.ControlDir, name), raw, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := startReplicationServe(t.Context(), c, nil, defaultServeOptions); err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("start: %v", err)
			}
		})
	}
}

// ab5: the signer is a public key and needs the holder key.
func TestSnapshotSignerKey(t *testing.T) {
	good := strings.Repeat("0a", 32)
	refusedConfigs(t, map[string]func(*Config){
		"without the holder": func(c *Config) { c.AllOriginAdmin, c.AllOriginSnapshotSigner = true, good },
		"too short": func(c *Config) {
			c.AllOriginAdmin, c.AllOriginSnapshotHolder, c.AllOriginSnapshotSigner = true, testHolder, good[2:]
		},
		"upper case": func(c *Config) {
			c.AllOriginAdmin, c.AllOriginSnapshotHolder, c.AllOriginSnapshotSigner = true, testHolder, strings.ToUpper(good)
		},
	})
	s := newServeCluster(t)
	for _, key := range []string{"", good} {
		serve := startSolo(t, s, 0, defaultServeOptions, func(c *Config) {
			c.AllOriginAdmin, c.AllOriginSnapshotHolder, c.AllOriginSnapshotSigner = true, testHolder, key
		})
		if c := serve.snapshot.config(normalnode.SnapshotInstall{}, nil); hex.EncodeToString(c.Signer) != key || c.Referenced != nil {
			t.Fatalf("signer %x, want %s", c.Signer, key)
		}
		closeSolo(t, serve)
	}
}

// discard is a confirmed DISCARD of set as the admin server hands it on.
func (s *snapshotCluster) discard(set record.UUID, outcome string) admin.BackupReleaseInput {
	s.t.Helper()
	h, err := record.NormalAuthorityHash(s.auth)
	if err != nil {
		s.t.Fatal(err)
	}
	req := admin.BackupReleaseRequest{Schema: admin.BackupReleaseRequestSchema, Closure: s.auth.Closure.String(), Set: set.String(), Mode: admin.BackupDiscard,
		ExpectedAuthoritySHA256: hex.EncodeToString(h[:]), Outcome: &outcome}
	raw, err := admin.EncodeBackupReleaseRequest(req)
	if err != nil {
		s.t.Fatal(err)
	}
	d := sha256.Sum256(raw)
	token, err := admin.EncodeBackupReleaseApproval(admin.BackupReleaseApproval{Schema: admin.BackupReleaseApprovalSchema, Action: admin.OpBackupRelease, Mode: req.Mode,
		Closure: req.Closure, Set: req.Set, RequestSHA256: hex.EncodeToString(d[:]), Nonce: strings.Repeat("01", 32)})
	if err != nil {
		s.t.Fatal(err)
	}
	return admin.BackupReleaseInput{Request: raw, Approval: token}
}

// ab5 over three daemons: the socket denies backup-release to the daemon UID,
// with and without a policy, and the pins hold. Handed to the service the
// release drops the pins on A and B, and the next sequencer still knows it.
func TestSnapshotBackupRelease(t *testing.T) {
	s := newSnapshotCluster(t, withFixedCapture)
	set, kept := uuidN(0x51), uuidN(0x52)
	s.aborted(set)
	s.aborted(kept)
	in := s.discard(set, "INCOMPLETE")
	call := admin.BackupReleaseCall{Request: in.Request, Confirm: admin.BackupReleaseConfirmText(admin.BackupDiscard, set.String(), in.Request)}
	if r, err := admin.CallBackupRelease(t.Context(), filepath.Join(s.configs[0].ControlDir, serveAdminSocket), call); err == nil || err.Error() != "control denied or unsupported" {
		t.Fatalf("the daemon UID released a set: %+v %v", r, err)
	}
	s.wantPins(0, 2)
	if _, err := s.serves[1].snapshot.BackupRelease(t.Context(), in); err == nil || !strings.Contains(err.Error(), barrier.RefuseNotSequencer) {
		t.Fatalf("B released a set: %v", err)
	}
	out, err := s.release(0, in)
	if err != nil || out.Status.Pinned {
		t.Fatalf("%+v %v", out, err)
	}
	s.wantPins(0, 1)
	s.wantPins(1, 1)
	if r, err := s.status(0, set); err != nil || r.Status.Pinned {
		t.Fatalf("status: %+v %v", r.Status, err)
	}
	s.restarted(1, 2, withFixedCapture)
	s.wantPins(1, 1)
	again, err := s.release(1, in)
	if err != nil || again.RecordSHA256 != out.RecordSHA256 {
		t.Fatalf("repeated at the next sequencer: %+v %v", again, err)
	}
	if r, err := s.status(1, kept); err != nil || !r.Status.Pinned {
		t.Fatalf("the other set: %+v %v", r.Status, err)
	}
}

// aborted ends set INCOMPLETE on A = 0.
func (s *snapshotCluster) aborted(set record.UUID) {
	s.t.Helper()
	s.hold(set, s.auth)
	if r, err := retried(s.t, func() (admin.SnapshotReply, error) {
		return s.call(0, admin.SnapshotRequest{Operation: admin.OpSnapshotBarrierRelease, Set: set.String(), Abort: true})
	}); err != nil {
		s.t.Fatalf("abort: %+v %v", r, err)
	}
}

// answers puts lost between A and the book of daemon m, its B: an ask is lost
// before the book sees it, or the book's answer is.
func (s *snapshotCluster) answers(m int, lost func(record.SnapshotAsk) (ask, answer bool)) {
	b := s.serves[m]
	b.node.Replication().AnswerSnapshots(func(ctx context.Context, ask record.SnapshotAsk, authority func() (record.NormalAuthority, error)) (record.SnapshotAnswer, error) {
		noAsk, noAnswer := lost(ask)
		busy := record.SnapshotAnswer{Nonce: ask.Nonce, State: record.SnapshotBusy}
		if noAsk {
			return busy, nil
		}
		a, err := b.snapshot.book.Answer(ctx, ask, authority)
		if noAnswer {
			return busy, err
		}
		return a, err
	})
}

// B1 of the first ab5 review, over three daemons. B = 1 decides a release that
// A never hears of. With B = 2 the operator asks again; B decides and goes away
// before it holds the record. A reports no release, and its pins stay. The next
// pair, which knows both decisions, completes the later one, for good.
func TestSnapshotReleaseSurvivesLostAnswers(t *testing.T) {
	s := newSnapshotCluster(t, withFixedCapture)
	set := uuidN(0x51)
	s.aborted(set)
	pending := func(in admin.BackupReleaseInput) {
		t.Helper()
		out, err := retried(t, func() (admin.BackupReleaseResult, error) {
			return s.serves[0].snapshot.BackupRelease(t.Context(), in)
		}, barrier.RefusePartner)
		if err == nil || !strings.Contains(err.Error(), barrier.RefuseReleasePending) {
			t.Fatalf("%+v %v", out, err)
		}
		if r, err := s.status(0, set); err != nil || !r.Status.Pinned || !r.Status.ReleasePending {
			t.Fatalf("status: %+v %v", r.Status, err)
		}
		s.wantPins(0, 1)
	}
	s.answers(1, func(a record.SnapshotAsk) (bool, bool) { return false, a.Op == record.SnapshotDecideRelease })
	pending(s.discard(set, "INCOMPLETE"))
	s.restarted(0, 2, withFixedCapture)
	var decided atomic.Bool
	s.answers(2, func(a record.SnapshotAsk) (bool, bool) {
		gone := decided.Load()
		if a.Op == record.SnapshotDecideRelease {
			decided.Store(true)
		}
		return gone, false
	})
	in := s.discard(set, "INCOMPLETE")
	for !decided.Load() { // a slow ask counts as pending before B saw it
		pending(in)
	}
	s.restarted(2, 1, withFixedCapture)
	if r, err := s.status(2, set); err != nil || r.Status.Pinned || r.Status.ReleasePending {
		t.Fatalf("the next pair: %+v %v", r.Status, err)
	}
	s.wantPins(2, 0)
	want := sha256.Sum256(in.Approval)
	out, err := s.release(2, in)
	if err != nil || out.ApprovalSHA256 == nil || *out.ApprovalSHA256 != hex.EncodeToString(want[:]) {
		t.Fatalf("the later decision did not count: %+v %v", out, err)
	}
	s.restarted(0, 1, withFixedCapture) // the first pair again
	again, err := s.release(0, in)
	if err != nil || again.RecordSHA256 != out.RecordSHA256 {
		t.Fatalf("the first pair: %+v %v", again, err)
	}
	s.wantPins(0, 0)
}

// uncertainLink reports an error for every record that it wrote.
type uncertainLink struct{ normalnode.SnapshotLink }

func (l uncertainLink) Place(ctx context.Context, set record.UUID, payload any) ([]byte, error) {
	frame, err := l.SnapshotLink.Place(ctx, set, payload)
	return frame, errors.Join(err, errUncertainSync)
}

var errUncertainSync = errors.New("sync failed after the frame was durable")

// B2 of the first ab5 review: a kind 26 whose write failed although it is
// durable is found by the next service of the same process, not written again,
// so a later start still opens a service and still knows the release.
func TestSnapshotUncertainReleaseIsWrittenOnce(t *testing.T) {
	s := newSnapshotCluster(t, withFixedCapture)
	set := uuidN(0x51)
	s.aborted(set)
	a := s.serves[0].snapshot
	in, _ := a.repl.SnapshotInstalled()
	records, err := a.book.Join(t.Context(), uncertainLink{a.repl.SnapshotLink(in)}, in.Authority)
	if err != nil {
		t.Fatal(err)
	}
	service, err := barrier.NewService(t.Context(), records, a.config(in, &barrier.MemPins{}), func(op string, err error) { t.Log(op, err) })
	if err != nil {
		t.Fatal(err)
	}
	for wrote := false; !wrote; { // a slow B delays the write
		out, err := service.BackupRelease(t.Context(), s.discard(set, "INCOMPLETE"))
		if err == nil {
			t.Fatalf("an uncertain write was reported as a release: %+v", out)
		}
		wrote = strings.Contains(err.Error(), errUncertainSync.Error())
	}
	service.Close()
	old, _ := a.current()
	next := s.auth
	next.ManifestVersion++
	if err := errors.Join(s.serves[1].node.Replication().Install(next), a.repl.Install(next)); err != nil {
		t.Fatal(err)
	}
	s.await("the next service of this process", func() bool { v, _ := a.current(); return v != nil && v != old })
	released := func() {
		t.Helper()
		if r, err := s.status(0, set); err != nil || r.Status.Pinned {
			t.Fatalf("status: %+v %v", r.Status, err)
		}
		s.wantPins(0, 0)
		entries, err := s.serves[0].snapshot.book.Entries(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, e := range entries {
			if e.Kind == snapshot.ReleaseKind {
				n++
			}
		}
		if n != 1 {
			t.Fatalf("%d records of one release", n)
		}
	}
	released()
	s.restarted(0, 1, withFixedCapture)
	released()
}

// The policy file reaches the hook; the daemon UID stays denied.
func TestSnapshotBackupReleasePolicy(t *testing.T) {
	me := uint32(os.Geteuid())
	raw, err := admin.EncodePolicy(admin.Policy{Schema: admin.PolicySchema, DaemonUID: me, Realm: uuidN(0x21).String(), Read: []uint32{me, me + 1}, Control: []uint32{me}, Recovery: []uint32{me + 1}})
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(name, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	config := admin.Config{BackupRelease: &admin.BackupReleaseHook{}}
	if err := applyAdminPolicy(Config{AllOriginAdminPolicy: name}, &config, nil, nil); err != nil {
		t.Fatal(err)
	}
	p := config.BackupRelease.Policy
	if !p.Allows(admin.Peer{UID: me + 1}, admin.Recovery) || p.Allows(admin.Peer{UID: me}, admin.Recovery) {
		t.Fatalf("policy %+v", p)
	}
}
