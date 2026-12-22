package simtest

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/snapshot"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
	"git.buetow.org/homelabfs/internal/snapshot/restore"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The Linux temp-dir S01 and S02 (W10, task t15): the step lists of
// Simulation.md run with the barrier behind the real admin socket. The
// client is admin.CallSnapshot, the server admin.Listen with kernel peer
// credentials and the real audit file, the barrier a barrier.Service on the
// real clock, and every tree, the barrier log and (S02) every control root
// is a real directory. Each reopening closes the server, the service and
// the log and reads the log back from its file, with the pin table and the
// gate, which are RAM, lost.
//
// Still harness glue, as in the simulated runs: the origins and the
// sequencer are the simtest world, the gate only records its state (no
// closure gate exists), and the snapshot tool copies directories. This is no
// ZFS, daemon or lab evidence.

// s01Admin drives the barrier of an s01World over the admin socket.
type s01Admin struct {
	s       *s01World
	dir     string // short: a socket path is at most 108 bytes
	service *barrier.Service
	server  *admin.Server
	audit   *admin.AuditLog
}

// adminS01 puts the barrier of s behind an admin socket.
func adminS01(s *s01World) *s01Admin {
	s.t.Helper()
	dir, err := os.MkdirTemp("", "hfsnap-")
	if err != nil {
		s.t.Fatal(err)
	}
	a := &s01Admin{s: s, dir: dir}
	s.opener = a.open
	s.t.Cleanup(func() {
		a.stop()
		if err := os.RemoveAll(dir); err != nil {
			s.t.Error(err)
		}
	})
	return a
}

func (a *s01Admin) socket() string { return filepath.Join(a.dir, "admin.sock") }

func (a *s01Admin) open(cfg barrier.Config) s01Barrier {
	s := a.s
	s.t.Helper()
	if a.service != nil {
		a.stop()
		s.openLog()
		s.gate, s.pins = &s01Gate{}, &barrier.MemPins{}
		cfg.Gate, cfg.Pins = s.gate, s.pins
	}
	start := time.Now()
	cfg.Now = func() time.Duration { return time.Since(start) }
	var err error
	if a.service, err = barrier.NewService(s.ctx, s.log, cfg, nil); err != nil {
		s.t.Fatal(err)
	}
	if a.audit, err = admin.OpenAudit(s.ctx, filepath.Join(a.dir, "audit.jsonl")); err != nil {
		s.t.Fatal(err)
	}
	if a.server, err = admin.Listen(s.ctx, admin.Config{SocketPath: a.socket(), NodeID: "N0", VolumeID: "v", Generation: "g", Audit: a.audit.Record,
		Status: func(context.Context) (admin.Status, error) { return admin.Status{NodeID: "N0"}, nil }, Snapshot: a.service}); err != nil {
		s.t.Fatal(err)
	}
	return a
}

// stop is A's stop: nothing is written for a running barrier.
func (a *s01Admin) stop() {
	if a.server == nil {
		return
	}
	err := a.server.Close()
	a.service.Close()
	for _, e := range []error{err, a.audit.Close(), a.s.log.Close()} {
		if e != nil {
			a.s.t.Error(e)
		}
	}
	a.server = nil
}

func (a *s01Admin) call(r admin.SnapshotRequest) (admin.SnapshotReply, error) {
	if r.Operation != admin.OpSnapshotBarrierStatus {
		r.ExpectedNode, r.ExpectedVolume, r.ExpectedGeneration = "N0", "v", "g"
	}
	return admin.CallSnapshot(a.s.ctx, a.socket(), r)
}

func (a *s01Admin) state(r admin.SnapshotRequest) (admin.SnapshotBarrierStatus, error) {
	reply, err := a.call(r)
	if err != nil {
		return admin.SnapshotBarrierStatus{}, err
	}
	return *reply.Status, nil
}

func (a *s01Admin) Request(_ context.Context, request, allowlist []byte) (admin.SnapshotBarrierStatus, error) {
	return a.state(admin.SnapshotRequest{Operation: admin.OpSnapshotBarrierRequest, Request: request, Allowlist: allowlist})
}

func (a *s01Admin) HoldAck(_ context.Context, ack []byte) (admin.SnapshotBarrierStatus, error) {
	return a.state(admin.SnapshotRequest{Operation: admin.OpSnapshotHoldAck, Ack: ack})
}

// Advance is a client's wait: the service runs the steps by itself.
func (a *s01Admin) Advance(context.Context) (admin.SnapshotBarrierStatus, error) {
	return a.await(func(st admin.SnapshotBarrierStatus) bool { return st.Phase == "HELD" || st.Outcome != nil })
}

func (a *s01Admin) await(done func(admin.SnapshotBarrierStatus) bool) (admin.SnapshotBarrierStatus, error) {
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		st, err := a.state(admin.SnapshotRequest{Operation: admin.OpSnapshotBarrierStatus, Set: a.s.set.String()})
		if err != nil || done(st) {
			return st, err
		}
		if time.Now().After(end) {
			return st, fmt.Errorf("barrier stays at %+v", st)
		}
	}
}

// outcomes counts the audit file's events per outcome.
func (a *s01Admin) outcomes() map[string]int {
	a.s.t.Helper()
	raw, err := os.ReadFile(filepath.Join(a.dir, "audit.jsonl"))
	if err != nil {
		a.s.t.Fatal(err)
	}
	out := map[string]int{}
	for _, o := range []string{"requested", "applied", "rejected", "denied"} {
		out[o] = strings.Count(string(raw), `"outcome":"`+o+`"`)
	}
	return out
}

// S01 steps 1 to 6 over the seeds with the barrier behind the admin socket.
func TestS01TempDirOverAdminSocket(t *testing.T) {
	t.Parallel()
	for _, seed := range seeds {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			s := prepareS01(t, New(t, seed))
			a := adminS01(s)
			s.write("K1")
			s.write("K2")
			s.setup()
			s.barrier()
			if got := a.outcomes(); got["requested"] != 1+len(s.entries) || got["applied"] != got["requested"] || got["rejected"]+got["denied"] != 0 {
				t.Fatalf("audit %v for one request and %d hold-acks", got, len(s.entries))
			}
			s.replace()
			s.write("K3")
			s.write("K4")
			s.sync()
			s.staleReplica()
			s.negatives()
			s.rollback()
		})
	}
}

// s01Fault is one step 7 case: where the barrier stops, and how it ends.
type s01Fault struct {
	name      string
	deadlines admin.SnapshotDeadlines
	stuck     bool   // the gate never drains
	noCapture bool   // the capture never succeeds
	crash     string // the phase at which A stops; empty waits for the deadline
	records   string
	pinned    bool
}

func s01Faults() []s01Fault {
	d := func(gate, cut, hold uint32) admin.SnapshotDeadlines {
		return admin.SnapshotDeadlines{GateMS: gate, CutMS: cut, HoldMS: hold}
	}
	long := d(15000, 15000, 60000)
	return []s01Fault{
		{name: "B1 deadline", deadlines: d(200, 15000, 60000), stuck: true, records: "REQUESTED ABORTED(gate-timeout)"},
		{name: "B2 deadline", deadlines: d(15000, 200, 60000), noCapture: true, records: "REQUESTED ABORTED(cut-timeout)"},
		{name: "B4 deadline", deadlines: d(15000, 15000, 200), records: "REQUESTED CUT ABORTED(hold-timeout)", pinned: true},
		{name: "B1 crash", deadlines: long, stuck: true, crash: "REQUESTED", records: "REQUESTED ABORTED(restart)"},
		{name: "B2 crash", deadlines: long, noCapture: true, crash: "GATED", records: "REQUESTED ABORTED(restart)"},
		{name: "B4 crash", deadlines: long, crash: "HELD", records: "REQUESTED CUT ABORTED(restart)", pinned: true},
	}
}

// S01 step 7 at the admin socket: a deadline and a crash of A end the
// barrier with one ABORTED, reopen admission and keep the pins exactly when
// CUT was written; a later hold-ack, a repeated and a changed request start
// nothing; and no release of the pins is served.
func TestS01TempDirBarrierFaults(t *testing.T) {
	t.Parallel()
	for _, f := range s01Faults() {
		t.Run(f.name, func(t *testing.T) {
			s := prepareS01(t, New(t, seeds[0]))
			a := adminS01(s)
			s.gate.stuck = f.stuck
			if f.noCapture {
				s.captureErr = fmt.Errorf("s01: view is not durable")
			}
			s.write("K1")
			s.write("K2")
			s.setup()
			s.takeSnapshot(0, s.entries[0])
			request := s.request(f.deadlines)
			if _, err := s.m.Request(s.ctx, request, s.allowBytes); err != nil {
				t.Fatal(err)
			}
			if f.crash != "" {
				if st, err := a.await(func(st admin.SnapshotBarrierStatus) bool { return st.Phase == f.crash }); err != nil {
					t.Fatalf("%+v %v", st, err)
				}
				s.open()
			}
			st, err := a.await(func(st admin.SnapshotBarrierStatus) bool { return st.Outcome != nil })
			if err != nil || *st.Outcome != "INCOMPLETE" || st.Pinned != f.pinned {
				t.Fatalf("ended as %+v %v", st, err)
			}
			a.checkEnded(f, request)
		})
	}
}

// checkEnded checks the records, the gate and the pins of an aborted set,
// and that nothing sent afterwards changes them.
func (a *s01Admin) checkEnded(f s01Fault, request []byte) {
	s := a.s
	s.t.Helper()
	check := func(when string) {
		s.t.Helper()
		if got := s.phases(); got != f.records {
			s.t.Fatalf("%s: records %q, want %q", when, got, f.records)
		}
		// Status shows the end before the driver has opened the gate.
		for end := time.Now().Add(10 * time.Second); s.gate.closed.Load(); time.Sleep(2 * time.Millisecond) {
			if time.Now().After(end) {
				s.t.Fatalf("%s: admission stays closed", when)
			}
		}
		if got := len(s.pins.Pins()); (got > 0) != f.pinned {
			s.t.Fatalf("%s: %d pins, want pinned %v", when, got, f.pinned)
		}
	}
	check("after the end")
	other := f.deadlines
	other.HoldMS++
	for _, c := range []struct {
		name, refusal string
		r             admin.SnapshotRequest
	}{
		{"late hold-ack", barrier.RefuseAborted, admin.SnapshotRequest{Operation: admin.OpSnapshotHoldAck, Ack: s.holdAck(s.entries[0])}},
		{"changed request", barrier.RefuseSetReused, admin.SnapshotRequest{Operation: admin.OpSnapshotBarrierRequest, Request: s.request(other), Allowlist: s.allowBytes}},
		{"repeated request", "", admin.SnapshotRequest{Operation: admin.OpSnapshotBarrierRequest, Request: request, Allowlist: s.allowBytes}},
		{"abort", "", admin.SnapshotRequest{Operation: admin.OpSnapshotBarrierRelease, Set: s.set.String(), Abort: true}},
	} {
		reply, err := a.call(c.r)
		if (err != nil) != (c.refusal != "") || reply.Refusal != c.refusal || c.refusal == "" && reply.Status.Phase != "ABORTED" {
			s.t.Fatalf("%s: %+v %v", c.name, reply, err)
		}
		check(c.name)
	}
	if _, err := admin.Call(s.ctx, a.socket(), admin.Request{Version: 1, Operation: admin.OpBackupRelease}); err == nil {
		s.t.Fatal("backup-release was served")
	}
	check("backup-release")
}

// phases lists the kind 24 records of the log in order.
func (s *s01World) phases() string {
	s.t.Helper()
	var out []string
	for _, e := range s.log.Entries() {
		if e.Kind != snapshot.BarrierKind {
			s.t.Fatalf("kind %d of an aborted set", e.Kind)
		}
		b, err := snapshot.DecodeBarrier(e.Body)
		if err != nil {
			s.t.Fatal(err)
		}
		p := b.Phase.String()
		if b.Reason != snapshot.ReasonNone {
			p += "(" + b.Reason.String() + ")"
		}
		out = append(out, p)
	}
	return strings.Join(out, " ")
}

// lastFrame is the ref of n's last durable frame.
func (s *s01World) lastFrame(n Node) record.NormalRef {
	s.t.Helper()
	frames := s.frames(n)
	ref, err := record.NormalReference(frames[len(frames)-1])
	if err != nil {
		s.t.Fatal(err)
	}
	return ref
}

// restoredView is the data tree's view in n's validated restore.
func (r *s01Rollback) restoredView(n Node) ([]byte, error) {
	return os.ReadFile(filepath.Join(r.s.pool(int(n)), "restore-s02", "data", "view"))
}

// s02TempDir runs S02 steps 1 to 3 on real directories: every control root
// is a directory, S1 is captured through the admin socket over the same
// world, sealed, replaced (kind 26), restored and validated as the rollback
// route, and its digests, cuts, suffix and restored view feed the rollback,
// approved as restore-baseline.
func s02TempDir(t *testing.T, w *World) *s02 {
	s := newS02(t, w)
	roots := t.TempDir()
	s.disks = func(label string) promise.Root {
		dir := filepath.Join(roots, label)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		root, err := vfs.NewOS(t.Context(), dir)
		if err != nil {
			t.Fatal(err)
		}
		return root
	}
	s.restartAll(promise.StartupReady, promise.StartupReady)
	s.writeK1K2()
	set := prepareS01(t, w)
	adminS01(set)
	set.labels = []string{"K1", "K2"}
	set.setup()
	set.barrier()
	set.replace()
	s.saveAndHold()
	in := set.restoreInput("s02", set.allMachines(), func(int) bool { return false })
	res, err := restore.Validate(s.ctx(), in)
	if err != nil || res.Route != restore.RouteRollback {
		t.Fatalf("S1 as a rollback: %+v %v", res, err)
	}
	s.set = &s01Rollback{s: set, res: res, in: in}
	if s.excluded() == 0 {
		t.Fatal("nothing was granted after S1's cut")
	}
	s.restored()
	return s
}

// S02 steps 1 to 4 and 6 over the seeds on real directories, below the
// floor.
func TestS02TempDirOverAdminSocket(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, w *World) { s02TempDir(t, w).belowTheFloor() })
}

// S02 step 4 over the seeds on real directories, at and above the floor.
func TestS02TempDirReissueRefused(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, w *World) { s02TempDir(t, w).atAndAboveTheFloor() })
}

// S02 step 5 on real directories: N0 without its retirement entry, removed
// from its real control root, is refuted, and only N0.
func TestS02TempDirMutantRefuted(t *testing.T) {
	t.Parallel()
	w := New(t, seeds[0])
	s := s02TempDir(t, w)
	s.reissue()
	a := s.fw.Authority
	name := "promise-v1/" + a.Cluster.String() + "/" + a.RecoveryGeneration.String() + "/" + s.fw.volume.String() + "/retired.hfsr"
	if err := s.root(NodeA).Unlink(s.ctx(), name); err != nil {
		t.Fatalf("drop N0's retirement entry: %v", err)
	}
	if st := s.fw.openStore(NodeA, s.root(NodeA), s.fw.reader); st != promise.StartupReady {
		t.Fatalf("mutant startup: %v", st)
	}
	if v, want := strings.Join(s.violations(), "\n"), "A: installs the reissued authority"; v != want {
		t.Fatalf("mutant without retirement: %q, want exactly %q", v, want)
	}
}
