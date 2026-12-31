package simtest

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/evidence"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/loss"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/retention"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/snapshot"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
	"git.buetow.org/homelabfs/internal/snapshot/restore"
	"git.buetow.org/homelabfs/internal/vfs"
)

// S01 (docs/spec/Simulation.md "Snapshot scenarios S01 and S02", SN10):
// restore one old replica versus an intentional whole-closure rollback, over
// the seed set. Code under test: the SN09 barrier machine, the SN10 restore
// validator, the RC17 loss machine entered through RESTORE_BASELINE, and the
// RC15-route catch-up of the restored replica.
//
// Harness glue (no runtime exists yet), decided 2026-12-13 under the
// owner's delegation; the owner may override:
//
//   - each machine's pool is a real directory with live data, journal and
//     control trees. The journal tree of A, B and C holds an origin-source
//     copy of every closure stream, appended from the world's durable frames
//     (R12 delivery stands in as a direct append); the data tree holds the
//     applied view; the control tree the installed authority hash;
//   - the world admits D and E outside R, so the allowlist has 11 entries:
//     the 9 of the spec's three replicas plus one control entry each for D
//     and E (the SN09 coverage rule of the installed authority);
//   - K1..K4 are written by origin D (outside R), not owner-origin: owner
//     writes have no origin runtime in this world (doc.go);
//   - the external snapshot tool copies trees and assigns GUIDs from the
//     seed; the seal key, the inventory and the coordination export (the
//     encoded authority) are glue; kind 26 REPLACE is appended to the
//     barrier log directly, because the backup-release operation does not
//     exist yet (SN09 "Not implemented here");
//   - catch-up of the restored C appends the current durable frames to its
//     restored copies (OriginSource.Append is idempotent on identical bytes
//     and refuses conflicting ones), not through R15/R16 transport;
//   - "stopped" is the validator's node state; the world's machines keep
//     running, because nothing they do touches the pools after the cut;
//   - step 7 (barrier faults) is SN09's: internal/snapshot/barrier
//     machine_test.go (gate, cut and hold timeouts, operator abort, late and
//     refused acks, set reuse) and crash_sim_test.go (a crash at every step
//     boundary, restart abort, pins kept).

const (
	s01Holder = "s01-snapshot-tool"
	s01Run    = "7"
)

var s01Time = time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

// s01Entry is one allowlist entry and its pool tree.
type s01Entry struct {
	allow   admin.SnapshotAllowlistEntry
	machine int
	dir     string
	guid    uint64 // snapshot GUID the tool assigned
	storage snapshot.StorageEntry
}

// s01Gate stops admission; when stuck it never finishes draining. The flags
// are atomic because the driver opens it after status has shown the end.
type s01Gate struct {
	closed, reopened atomic.Bool
	stuck            bool
}

func (g *s01Gate) Close(ctx context.Context, _ record.UUID) error {
	g.closed.Store(true)
	if g.stuck {
		<-ctx.Done()
		return ctx.Err()
	}
	return nil
}
func (g *s01Gate) Open(context.Context, record.UUID) error {
	g.reopened.Store(true)
	g.closed.Store(false)
	return nil
}

// s01Barrier drives the barrier of the set: the machine itself, or the
// admin socket (trace_snapshot_admin_test.go).
type s01Barrier interface {
	Request(ctx context.Context, request, allowlist []byte) (admin.SnapshotBarrierStatus, error)
	Advance(ctx context.Context) (admin.SnapshotBarrierStatus, error)
	HoldAck(ctx context.Context, ack []byte) (admin.SnapshotBarrierStatus, error)
}

type s01World struct {
	t          *testing.T
	w          *World
	ctx        context.Context
	root       string
	key        ed25519.PrivateKey
	set, run   record.UUID
	labels     []string
	allow      admin.SnapshotAllowlist
	allowBytes []byte
	entries    []*s01Entry
	gate       *s01Gate
	pins       *barrier.MemPins
	log        *barrier.Log
	m          s01Barrier
	opener     func(barrier.Config) s01Barrier // nil opens the machine itself
	captureErr error                           // a capture that never succeeds
	ckpt       record.ClosureCheckpoint
	ckptRaw    []byte
	cutRef     record.NormalRef
	relRef     record.NormalRef
	cut, rel   snapshot.Barrier
	acks       []snapshot.HoldAck
	manifest   snapshot.RecoverySet
	coord      []byte
}

func TestTraceS01RestoreRoutes(t *testing.T) {
	t.Parallel()
	for _, seed := range seeds {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			s := newS01(t, seed)
			s.barrier()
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

func newS01(t *testing.T, seed uint64) *s01World {
	t.Helper()
	s := prepareS01(t, New(t, seed))
	s.write("K1")
	s.write("K2")
	s.setup()
	return s
}

// prepareS01 is the S01 state around a world, before K1 and K2.
func prepareS01(t *testing.T, w *World) *s01World {
	seed := w.Seed
	keySeed := sha256.Sum256(fmt.Appendf(nil, "s01 seal key %d", seed))
	return &s01World{t: t, w: w, ctx: t.Context(), root: t.TempDir(), key: ed25519.NewKeyFromSeed(keySeed[:]),
		set: sim.UUID(seed, "s01/set"), run: sim.UUID(seed, "s01/run"), gate: &s01Gate{}, pins: &barrier.MemPins{}}
}

// setup writes the live trees and the allowlist and opens the barrier.
func (s *s01World) setup() {
	s.t.Helper()
	s.sync()
	s.buildAllowlist()
	s.openLog()
	s.open()
}

func (s *s01World) openLog() {
	s.t.Helper()
	fsys, err := vfs.NewOS(s.ctx, s.mkdir("N0", "barrier"))
	if err != nil {
		s.t.Fatal(err)
	}
	if s.log, err = barrier.OpenLog(s.ctx, fsys, "snapshot.log", s.w.Stream(NodeA)); err != nil {
		s.t.Fatal(err)
	}
}

func (s *s01World) open() {
	s.t.Helper()
	cfg := barrier.Config{Authority: s.w.Authority, Creator: s.w.Launch(NodeA), Holder: s01Holder, Gate: s.gate,
		Capture: s01Capture{s}, Pins: s.pins, Now: func() time.Duration { return 0 }}
	if s.opener != nil {
		s.m = s.opener(cfg)
		return
	}
	m, err := barrier.Open(s.ctx, s.log, cfg)
	if err != nil {
		s.t.Fatal(err)
	}
	s.m = m
}

func (s *s01World) mkdir(parts ...string) string {
	s.t.Helper()
	p := filepath.Join(append([]string{s.root}, parts...)...)
	if err := os.MkdirAll(p, 0o700); err != nil {
		s.t.Fatal(err)
	}
	return p
}

func (s *s01World) pool(i int) string { return filepath.Join(s.root, fmt.Sprintf("N%d", i)) }

func (s *s01World) live(i int) string { return filepath.Join(s.pool(i), "live") }

// write is one K: a published and durable write by origin D.
func (s *s01World) write(label string) {
	s.t.Helper()
	c := s.w.Submit(NodeD, label, Intent{Kind: "write", Name: "f", Offset: 1, Data: []byte(label)})
	s.w.Run()
	if s.w.History.Reply(c) == nil {
		s.t.Fatalf("%s not replied", label)
	}
	s.labels = append(s.labels, label)
}

// streams are the closure's origin streams (B has none).
var s01Streams = []Node{NodeA, NodeC, NodeD, NodeE}

// frames is n's verified durable prefix: A's synced ledger, an origin's
// source.
func (s *s01World) frames(n Node) [][]byte {
	s.t.Helper()
	if n == NodeA {
		return s.w.A.Ledger.Frames()[:s.w.A.Ledger.Durable()]
	}
	cursor, err := s.w.O[n].Source.Cursor(s.ctx, nil)
	if err != nil {
		s.t.Fatal(err)
	}
	var out [][]byte
	for {
		raw, _, err := cursor.Next(s.ctx)
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			s.t.Fatal(err)
		}
		out = append(out, raw)
	}
}

// sync brings every live pool tree up to the world's durable state.
func (s *s01World) sync() {
	s.t.Helper()
	for i := range int(nodeCount) {
		dir := s.mkdir(fmt.Sprintf("N%d", i), "live", "control")
		if err := os.WriteFile(filepath.Join(dir, "authority"), []byte(hex.EncodeToString(s.w.hash[:])), 0o600); err != nil {
			s.t.Fatal(err)
		}
		if i >= int(NodeD) {
			continue
		}
		data := s.mkdir(fmt.Sprintf("N%d", i), "live", "data")
		if err := os.WriteFile(filepath.Join(data, "view"), []byte(strings.Join(s.labels, "\n")), 0o600); err != nil {
			s.t.Fatal(err)
		}
		s.appendStreams(s.mkdir(fmt.Sprintf("N%d", i), "live", "journal"))
	}
}

// appendStreams appends every stream's current durable frames to the
// origin-source copies under dir (identical duplicates are idempotent).
func (s *s01World) appendStreams(dir string) {
	s.t.Helper()
	backend, err := vfs.NewOS(s.ctx, dir)
	if err != nil {
		s.t.Fatal(err)
	}
	for _, n := range s01Streams {
		mkdirStream(s.t, s.ctx, backend, s.w.Stream(n))
		src, err := segment.OpenOriginSource(s.ctx, backend, s.w.Stream(n), segment.Limits{})
		if err != nil {
			s.t.Fatal(err)
		}
		for _, raw := range s.frames(n) {
			if _, err := src.Append(s.ctx, raw); err != nil {
				s.t.Fatalf("append %s: %v", n, err)
			}
		}
	}
}

func (s *s01World) buildAllowlist() {
	s.t.Helper()
	vol := s.w.volume.String()
	for i := range int(nodeCount) {
		node, host := s.w.machines[i].id.String(), fmt.Sprintf("hfs-test%d", i)
		add := func(role, dataset string, volume *string, k int) {
			e := admin.SnapshotAllowlistEntry{Node: node, Host: host, Dataset: dataset, DatasetGUID: strconv.Itoa(1000 + 10*i + k), Role: role,
				Volume: volume, Children: []string{}, EncryptionRoot: fmt.Sprintf("hfs%d", i), KeyID: "s01-test-key"}
			s.entries = append(s.entries, &s01Entry{allow: e, machine: i, dir: role})
		}
		add("control", fmt.Sprintf("hfsctl%d/control/hfs-run-%s/node", i, s01Run), nil, 0)
		if i < int(NodeD) {
			add("data", fmt.Sprintf("hfsdata%d/data/hfs-run-%s/v1", i, s01Run), &vol, 1)
			add("journal", fmt.Sprintf("hfsjrnl%d/journal/hfs-run-%s/v1", i, s01Run), &vol, 2)
		}
	}
	slices.SortFunc(s.entries, func(a, b *s01Entry) int {
		return strings.Compare(a.allow.Node+"\x00"+a.allow.Dataset, b.allow.Node+"\x00"+b.allow.Dataset)
	})
	plan := sha256.Sum256([]byte("s01 approved plan"))
	s.allow = admin.SnapshotAllowlist{Schema: admin.SnapshotAllowlistSchema, Run: s.run.String(), RunK: s01Run, PlanSHA256: hex.EncodeToString(plan[:]),
		Cluster: s.w.Authority.Cluster.String(), Closure: s.w.Authority.Closure.String(), HoldPrefix: "hfs_canary_" + s01Run + "_"}
	for _, e := range s.entries {
		s.allow.Entries = append(s.allow.Entries, e.allow)
	}
	var err error
	if s.allowBytes, err = admin.EncodeSnapshotAllowlist(s.allow); err != nil {
		s.t.Fatal(err)
	}
}

// s01Capture is the barrier's Capturer: the committed durable view of the
// world, captured and verified by checkpoint/closure.Capture.
type s01Capture struct{ s *s01World }

func (c s01Capture) Capture(_ context.Context, id record.UUID) (barrier.Capture, error) {
	s := c.s
	if s.captureErr != nil {
		return barrier.Capture{}, s.captureErr
	}
	sel := s.w.A.Store.Frontiers().Selected
	if sel == nil || id != s.w.Authority.Closure {
		return barrier.Capture{}, errors.New("s01: nothing selected")
	}
	v := closure.View{Authority: s.w.Authority, Cut: *sel}
	for _, n := range s01Streams {
		v.Streams = append(v.Streams, closure.Stream{Stream: s.w.Stream(n), Anchor: 1, Frames: s.frames(n)})
	}
	base := []byte(strings.Join(s.labels, "\n"))
	table := sha256.Sum256(base)
	ref := record.ArtifactRef{Name: "baseline", Length: uint64(len(base)), SHA256: sha256.Sum256(base), ChunkSize: record.ClosureChunkSize, ChunkRoot: sha256.Sum256(table[:])}
	h := sha256.Sum256([]byte("s01 checkpoint"))
	m, err := closure.Capture(v, closure.Meta{Checkpoint: sim.UUID(s.w.Seed, "s01/checkpoint"), Baseline: ref, Catalog: h, Payload: h, Ledgers: h})
	if err != nil {
		return barrier.Capture{}, err
	}
	if s.ckptRaw, err = record.EncodeClosureCheckpoint(m); err != nil {
		return barrier.Capture{}, err
	}
	s.ckpt = m
	return barrier.FromCheckpoint(m)
}

func (s *s01World) inputs() closure.Inputs {
	return closure.Inputs{Authority: s.w.Authority, Required: []record.OriginStream{s.w.Stream(NodeD), s.w.Stream(NodeE)}}
}

// barrier is step 1: B0-B5 through the real machine, the snapshot tool
// copying each listed tree while the barrier holds.
func (s *s01World) barrier() {
	s.t.Helper()
	req := s.request(admin.SnapshotDeadlines{GateMS: 15000, CutMS: 15000, HoldMS: 60000})
	if _, err := s.m.Request(s.ctx, req, s.allowBytes); err != nil {
		s.t.Fatal(err)
	}
	st, err := s.m.Advance(s.ctx)
	if err != nil || st.Step != "B4" || !s.gate.closed.Load() {
		s.t.Fatalf("not held: %+v %v", st, err)
	}
	for i, e := range s.entries {
		st = s.snapshotTool(i, e)
	}
	if st.Phase != "RELEASED" || s.gate.closed.Load() || !s.gate.reopened.Load() {
		s.t.Fatalf("not released and reopened: %+v", st)
	}
	s.readLog()
	s.wantSnapshotPins()
}

// request is the canonical barrier request of the set.
func (s *s01World) request(deadlines admin.SnapshotDeadlines) []byte {
	s.t.Helper()
	d := sha256.Sum256(s.allowBytes)
	req, err := admin.EncodeSnapshotBarrierRequest(admin.SnapshotBarrierRequest{Schema: admin.SnapshotBarrierRequestSchema,
		Closure: s.w.Authority.Closure.String(), Set: s.set.String(), AllowlistSHA256: hex.EncodeToString(d[:]), PlanSHA256: s.allow.PlanSHA256,
		ExpectedAuthoritySHA256: hex.EncodeToString(s.w.hash[:]), Kind: "clean", Deadlines: deadlines})
	if err != nil {
		s.t.Fatal(err)
	}
	return req
}

// wantSnapshotPins: exactly one SNAPSHOT pin per CUT floor.
func (s *s01World) wantSnapshotPins() {
	s.t.Helper()
	for _, p := range s.pins.Pins() {
		if p.Category != retention.CategorySnapshot || !slices.Contains(s.cut.Floors, snapshot.Floor{Stream: p.Stream, Floor: p.From}) {
			s.t.Fatalf("pin %+v is not a SNAPSHOT pin at a CUT floor", p)
		}
	}
	if len(s.pins.Pins()) != len(s.cut.Floors) {
		s.t.Fatalf("%d pins for %d floors", len(s.pins.Pins()), len(s.cut.Floors))
	}
}

// snapshotTool is the external tool for one entry: copy the live tree,
// assign a snapshot GUID from the seed, publish the storage entry and send
// the hold-ack.
func (s *s01World) snapshotTool(i int, e *s01Entry) admin.SnapshotBarrierStatus {
	s.t.Helper()
	s.takeSnapshot(i, e)
	st, err := s.m.HoldAck(s.ctx, s.holdAck(e))
	if err != nil {
		s.t.Fatalf("hold-ack %s: %v", e.allow.Dataset, err)
	}
	return st
}

// takeSnapshot copies e's live tree and publishes its storage entry.
func (s *s01World) takeSnapshot(i int, e *s01Entry) {
	s.t.Helper()
	src := filepath.Join(s.live(e.machine), e.dir)
	size := s01Copy(s.t, src, s.snapDir(e))
	e.guid = 7_000_000 + s.w.Seed*100 + uint64(i)
	tag := s.allow.HoldPrefix + s.set.String()
	e.storage = snapshot.StorageEntry{Node: e.allow.Node, Host: e.allow.Host, Role: e.allow.Role, Volume: e.allow.Volume, Dataset: e.allow.Dataset,
		DatasetGUID: e.allow.DatasetGUID, Snapshot: e.allow.Dataset + "@" + tag, SnapshotGUID: strconv.FormatUint(e.guid, 10), CreateTXG: strconv.Itoa(100 + i),
		HoldTag: tag, Children: []snapshot.StorageChild{}, EncryptionRoot: e.allow.EncryptionRoot, KeyID: e.allow.KeyID,
		ReferencedBytes: strconv.FormatInt(size, 10), WrittenBytes: strconv.FormatInt(size, 10)}
}

// holdAck is the tool's attestation of e's published storage entry.
func (s *s01World) holdAck(e *s01Entry) []byte {
	s.t.Helper()
	digest, err := snapshot.StorageEntryDigest(e.storage)
	if err != nil {
		s.t.Fatal(err)
	}
	doc, err := admin.EncodeSnapshotHoldAck(admin.SnapshotHoldAckDoc{Schema: admin.SnapshotHoldAckSchema, Set: s.set.String(), Node: e.allow.Node,
		Dataset: e.allow.Dataset, DatasetGUID: e.allow.DatasetGUID, Snapshot: e.storage.Snapshot, SnapshotGUID: e.storage.SnapshotGUID,
		CreateTXG: e.storage.CreateTXG, HoldTag: e.storage.HoldTag, Holder: s01Holder, Children: []admin.SnapshotAckChild{}, EntrySHA256: hex.EncodeToString(digest[:])})
	if err != nil {
		s.t.Fatal(err)
	}
	return doc
}

func (s *s01World) snapDir(e *s01Entry) string {
	return filepath.Join(s.root, "snapshots", s.set.String(), fmt.Sprintf("N%d", e.machine), e.dir)
}

// readLog decodes the set's records: exactly one kind 24 REQUESTED, CUT and
// RELEASED and one kind 25 per allowlist entry.
func (s *s01World) readLog() {
	s.t.Helper()
	phases := map[snapshot.Phase]int{}
	s.acks = nil
	for _, e := range s.log.Entries() {
		switch e.Kind {
		case snapshot.BarrierKind:
			b, err := snapshot.DecodeBarrier(e.Body)
			if err != nil {
				s.t.Fatal(err)
			}
			phases[b.Phase]++
			switch b.Phase {
			case snapshot.PhaseCut:
				s.cut, s.cutRef = b, e.Ref
			case snapshot.PhaseReleased:
				s.rel, s.relRef = b, e.Ref
			}
		case snapshot.HoldAckKind:
			a, err := snapshot.DecodeHoldAck(e.Body)
			if err != nil {
				s.t.Fatal(err)
			}
			s.acks = append(s.acks, a)
		}
	}
	if phases[snapshot.PhaseRequested] != 1 || phases[snapshot.PhaseCut] != 1 || phases[snapshot.PhaseReleased] != 1 || phases[snapshot.PhaseAborted] != 0 ||
		len(s.acks) != len(s.entries) {
		s.t.Fatalf("records %v, %d acks", phases, len(s.acks))
	}
}

// replace is step 2: manifest, seal and inventory for S1, then kind 26
// REPLACE; after a restart of the machine the BACKUP pins sit at the same
// floors and no SNAPSHOT pin is left.
func (s *s01World) replace() {
	s.t.Helper()
	s.coord = append([]byte("s01 coordination export "), s.w.hash[:]...)
	cuts, err := snapshot.ManifestCuts(s.cut.Cuts)
	if err != nil {
		s.t.Fatal(err)
	}
	ref, err := snapshot.ManifestBarrier(s.relRef)
	if err != nil {
		s.t.Fatal(err)
	}
	cd := sha256.Sum256(s.coord)
	s.manifest = snapshot.RecoverySet{Schema: snapshot.RecoverySetSchema, Set: s.set.String(), Barrier: ref, CheckpointSHA256: hex.EncodeToString(s.cut.Checkpoint[:]),
		Cuts: cuts, AllowlistSHA256: hex.EncodeToString(s.cut.Allowlist[:]), PlanSHA256: s.allow.PlanSHA256,
		Coordination: snapshot.Coordination{Revision: "1", Format: "simtest-authority/1", SHA256: hex.EncodeToString(cd[:]), Length: strconv.Itoa(len(s.coord))},
		Sections:     map[string]json.RawMessage{}}
	for _, name := range snapshot.ManifestSections {
		s.manifest.Sections[name] = json.RawMessage(`{}`)
	}
	for _, e := range s.entries {
		s.manifest.Storage = append(s.manifest.Storage, e.storage)
	}
	man, _, inventory := s.sealed(s.manifest)
	head, err := snapshot.VerifyInventory(inventory)
	if err != nil {
		s.t.Fatal(err)
	}
	digest := record.Hash(sha256.Sum256(man))
	body, err := snapshot.EncodeRelease(snapshot.BackupRelease{Closure: s.w.Authority.Closure, Set: s.set, Mode: snapshot.ModeReplace, Barrier: s.relRef,
		SetDigest: &digest, Inventory: &snapshot.InventoryRef{Sequence: head.Sequence, Digest: head.Digest}, Released: s.cut.Floors, Installed: s.cut.Floors})
	if err != nil {
		s.t.Fatal(err)
	}
	if _, err := s.log.Append(s.ctx, s.w.Launch(NodeA), snapshot.ReleaseKind, body); err != nil {
		s.t.Fatal(err)
	}
	s.open()
	pins := s.pins.Pins()
	if len(pins) != len(s.cut.Floors) {
		s.t.Fatalf("%d pins after REPLACE", len(pins))
	}
	for _, p := range pins {
		if p.Category != retention.CategoryBackup || !slices.Contains(s.cut.Floors, snapshot.Floor{Stream: p.Stream, Floor: p.From}) {
			s.t.Fatalf("pin %+v after REPLACE", p)
		}
	}
}

// sealed encodes m, seals it with the test key and builds the inventory in
// which every storage component and the coordination export reach
// RECEIVED_VERIFIED.
func (s *s01World) sealed(m snapshot.RecoverySet) (man, seal []byte, inventory [][]byte) {
	s.t.Helper()
	man, err := snapshot.EncodeRecoverySet(m)
	if err != nil {
		s.t.Fatal(err)
	}
	d := sha256.Sum256(man)
	pub := s.key.Public().(ed25519.PublicKey)
	if seal, err = snapshot.EncodeSeal(snapshot.Seal{Schema: snapshot.SealSchema, SetSHA256: hex.EncodeToString(d[:]), Signer: snapshot.SignerFingerprint(pub),
		Algorithm: "ed25519", Signature: hex.EncodeToString(ed25519.Sign(s.key, d[:]))}); err != nil {
		s.t.Fatal(err)
	}
	components := []string{m.Coordination.SHA256}
	for _, e := range m.Storage {
		ed, err := snapshot.StorageEntryDigest(e)
		if err != nil {
			s.t.Fatal(err)
		}
		components = append(components, hex.EncodeToString(ed[:]))
	}
	var prev *string
	for i, c := range components {
		r, err := snapshot.EncodeInventoryRecord(snapshot.InventoryRecord{Schema: snapshot.InventorySchema, Sequence: strconv.Itoa(i + 1), PreviousSHA256: prev,
			Set: m.Set, Component: c, State: "RECEIVED_VERIFIED", Destination: "s01-offhost", StreamSHA256: c, Length: "1", Time: s01Time.Format(time.RFC3339)})
		if err != nil {
			s.t.Fatal(err)
		}
		h := sha256.Sum256(r)
		p := hex.EncodeToString(h[:])
		prev, inventory = &p, append(inventory, r)
	}
	return man, seal, inventory
}

// restoreInput restores the S1 components of the listed machines into new
// private directories under label (publication disabled) and returns the
// validator input. running says which machines' daemons run.
func (s *s01World) restoreInput(label string, machines []int, running func(int) bool) restore.Input {
	s.t.Helper()
	man, seal, inventory := s.sealed(s.manifest)
	in := restore.Input{Run: s.run, Cluster: s.w.Authority.Cluster, Closure: s.w.Authority.Closure, Allowlist: s.allowBytes, Manifest: man, Seal: seal,
		Signer: s.key.Public().(ed25519.PublicKey), Inventory: inventory, CutRef: s.cutRef, ReleasedRef: s.relRef, Cut: s.cut, Released: s.rel,
		Acks: s.acks, Checkpoint: s.ckptRaw, CheckpointInputs: s.inputs(), Coordination: s.coord, Journals: map[record.UUID]segment.Backend{}}
	for _, e := range s.entries {
		if !slices.Contains(machines, e.machine) {
			continue
		}
		dst := filepath.Join(s.pool(e.machine), "restore-"+label, e.dir)
		s01Copy(s.t, s.snapDir(e), dst)
		g, _ := strconv.ParseUint(e.allow.DatasetGUID, 10, 64)
		id := s.w.machines[e.machine].id
		in.Components = append(in.Components, restore.Component{Node: id, Dataset: e.allow.Dataset, Target: dst, DatasetGUID: g, SnapshotGUID: e.guid})
		if e.dir == "journal" {
			b, err := vfs.NewOS(s.ctx, dst)
			if err != nil {
				s.t.Fatal(err)
			}
			in.Journals[id] = b
		}
	}
	for i := range int(nodeCount) {
		in.Nodes = append(in.Nodes, restore.Node{ID: s.w.machines[i].id, Running: running(i), Live: []string{s.live(i)}})
	}
	return in
}

// staleReplica is step 4: C is stopped and restored alone from S1; the
// validator classifies the rejoin route; C catches up under the current
// authority to K1..K4 exactly once, while authority, generation, pins and
// C's live tree stay unchanged and nothing is published.
func (s *s01World) staleReplica() {
	s.t.Helper()
	authBefore, pinsBefore, liveBefore := s.w.hash, s.pins.Pins(), s01Tree(s.t, s.live(int(NodeC)))
	in := s.restoreInput("rejoin", []int{int(NodeC)}, func(i int) bool { return i != int(NodeC) })
	res, err := restore.Validate(s.ctx, in)
	if err != nil || res.Route != restore.RouteRejoin || len(res.Nodes) != 1 || res.Nodes[0] != s.w.machines[NodeC].id {
		s.t.Fatalf("stale replica: %+v %v", res, err)
	}
	backend := in.Journals[s.w.machines[NodeC].id]
	before := s.countGrants(backend)
	if before != 2 {
		s.t.Fatalf("restored C holds %d grants, want K1 and K2", before)
	}
	for _, n := range s01Streams {
		src, err := segment.OpenOriginSource(s.ctx, backend, s.w.Stream(n), segment.Limits{})
		if err != nil {
			s.t.Fatal(err)
		}
		for _, raw := range s.frames(n) {
			if _, err := src.Append(s.ctx, raw); err != nil {
				s.t.Fatalf("catch-up %s: %v", n, err)
			}
		}
	}
	for _, n := range s01Streams {
		local, err := segment.ReadOriginLocal(s.ctx, backend, s.w.Stream(n), segment.OriginLimits{})
		if err != nil || !slices.EqualFunc(local.Frames, s.frames(n), func(a, b []byte) bool { return string(a) == string(b) }) {
			s.t.Fatalf("C's copy of %s is not the current history: %v", n, err)
		}
	}
	if got := s.countGrants(backend); got != 4 {
		s.t.Fatalf("caught-up C holds %d grants, want K1..K4 once each", got)
	}
	if s.w.hash != authBefore || !slices.Equal(s.pins.Pins(), pinsBefore) || s01Tree(s.t, s.live(int(NodeC))) != liveBefore {
		s.t.Fatal("authority, pins or C's live tree changed during the rejoin route")
	}
	for _, c := range in.Components {
		if c.Publication {
			s.t.Fatal("a restored component was published")
		}
	}
}

// countGrants counts the distinct grant frames in A's stream copy.
func (s *s01World) countGrants(backend segment.Backend) int {
	s.t.Helper()
	local, err := segment.ReadOriginLocal(s.ctx, backend, s.w.Stream(NodeA), segment.OriginLimits{})
	if err != nil {
		s.t.Fatal(err)
	}
	seen := map[record.NormalRef]bool{}
	for _, raw := range local.Frames {
		if ref, err := record.NormalReference(raw); err == nil && ref.Kind == record.NormalGrantKind {
			seen[ref] = true
		}
	}
	return len(seen)
}

// grants returns A's durable grant refs in order.
func (s *s01World) grants() []record.NormalRef {
	var out []record.NormalRef
	for _, raw := range s.frames(NodeA) {
		if ref, err := record.NormalReference(raw); err == nil && ref.Kind == record.NormalGrantKind {
			out = append(out, ref)
		}
	}
	return out
}

func (s *s01World) allMachines() []int { return []int{0, 1, 2, 3, 4} }

// negatives is step 6: each refusal names its reason, and no record, pin or
// live tree changes.
func (s *s01World) negatives() {
	s.t.Helper()
	stopped := func(int) bool { return false }
	base := s.restoreInput("negatives", s.allMachines(), stopped)
	if _, err := restore.Validate(s.ctx, base); err != nil {
		s.t.Fatalf("baseline of the negatives refused: %v", err)
	}
	entries, pins, live := len(s.log.Entries()), s.pins.Pins(), s01Tree(s.t, s.live(0))
	cases := s.negativeCases()
	for _, c := range cases {
		in := base
		in.Components = slices.Clone(base.Components)
		c.mutate(&in)
		_, err := restore.Validate(s.ctx, in)
		if r, ok := restore.AsRefusal(err); !ok || r.Reason != c.reason {
			s.t.Fatalf("%s: want %s, got %v", c.name, c.reason, err)
		}
		if len(s.log.Entries()) != entries || !slices.Equal(s.pins.Pins(), pins) || s01Tree(s.t, s.live(0)) != live {
			s.t.Fatalf("%s changed a record, pin or live tree", c.name)
		}
	}
}

type s01Negative struct {
	name   string
	reason restore.Reason
	mutate func(*restore.Input)
}

// negativeCases are the step 6 refusals, each a change to a valid input.
func (s *s01World) negativeCases() []s01Negative {
	resealed := func(in *restore.Input, mutate func(*snapshot.RecoverySet)) {
		m := s.manifest
		m.Storage = slices.Clone(m.Storage)
		mutate(&m)
		in.Manifest, in.Seal, in.Inventory = s.sealed(m)
	}
	return append([]s01Negative{
		{"missing component", restore.ReasonMissing, func(in *restore.Input) {
			resealed(in, func(m *snapshot.RecoverySet) { m.Storage = m.Storage[1:] })
		}},
		{"mismatched dataset GUID", restore.ReasonGUID, func(in *restore.Input) { in.Components[1].DatasetGUID++ }},
		{"mismatched snapshot GUID", restore.ReasonGUID, func(in *restore.Input) { in.Components[2].SnapshotGUID++ }},
		{"foreign run", restore.ReasonForeign, func(in *restore.Input) { in.Run = sim.UUID(s.w.Seed, "s01/other-run") }},
		{"checkpoint differs from CUT", restore.ReasonBinding, func(in *restore.Input) {
			resealed(in, func(m *snapshot.RecoverySet) { m.CheckpointSHA256 = strings.Repeat("0d", 32) })
		}},
		{"broken seal", restore.ReasonSeal, func(in *restore.Input) { in.Seal = s01FlipSignature(in.Seal) }},
		{"target is a live directory", restore.ReasonLiveTarget, func(in *restore.Input) { in.Components[0].Target = s.live(0) }},
		{"live sibling beneath its daemon", restore.ReasonLiveSibling, func(in *restore.Input) {
			*in = s.restoreInput("live-sibling", []int{int(NodeC)}, func(int) bool { return true })
		}},
		{"restored journal lacks a stream", restore.ReasonStream, func(in *restore.Input) {
			*in = s.restoreInput("no-stream", []int{int(NodeC)}, func(i int) bool { return i != int(NodeC) })
			dir := filepath.Join(s.pool(int(NodeC)), "restore-no-stream", "journal", segment.OriginDirectory(s.w.Stream(NodeA)))
			if err := os.RemoveAll(dir); err != nil {
				s.t.Fatal(err)
			}
		}},
	}, s.historyCases()...)
}

// historyCases are the refusals of the closure checkpoint, its frames, the
// capture authority, the streams and the coordination export.
func (s *s01World) historyCases() []s01Negative {
	return []s01Negative{
		{"restored journal stops short of the cut", restore.ReasonStream, func(in *restore.Input) {
			*in = s.restoreInput("short", []int{int(NodeC)}, func(i int) bool { return i != int(NodeC) })
			s.rewriteStream(filepath.Join(s.pool(int(NodeC)), "restore-short", "journal"), NodeA, s.frames(NodeA)[:s.sourceThrough(NodeA)-1])
		}},
		{"coordination export differs", restore.ReasonCoordination, func(in *restore.Input) {
			in.Coordination = slices.Clone(s.coord)
			in.Coordination[0] ^= 1 // same length, other bytes
		}},
		{"checkpoint object is not the CUT digest", restore.ReasonCheckpoint, func(in *restore.Input) {
			raw := slices.Clone(s.ckptRaw)
			raw[len(raw)-1] ^= 1
			in.Checkpoint = raw
		}},
		// The CUT and RELEASED records agree on another authority hash; the
		// capture inputs still verify the checkpoint object.
		{"capture authority is not the CUT record's", restore.ReasonCheckpoint, func(in *restore.Input) {
			other := sha256.Sum256([]byte("s01 other authority"))
			in.Cut.Authority, in.Released.Authority = other, other
		}},
		// C's journal holds a forked history of the same streams: every
		// stream verifies through its cut, but the frames are not the ones
		// the checkpoint's slot mapping names.
		{"restored frames differ from the slot mapping", restore.ReasonCheckpoint, func(in *restore.Input) {
			*in = s.restoreInput("fork", []int{int(NodeC)}, func(i int) bool { return i != int(NodeC) })
			fork := &s01World{t: s.t, w: New(s.t, s.w.Seed), ctx: s.ctx}
			fork.write("X1")
			fork.write("X2")
			dir := filepath.Join(s.pool(int(NodeC)), "restore-fork", "journal")
			for _, n := range s01Streams {
				s.rewriteStream(dir, n, fork.frames(n))
			}
		}},
	}
}

// sourceThrough is the checkpoint's source cut of n's stream.
func (s *s01World) sourceThrough(n Node) uint64 {
	for _, sc := range s.ckpt.Sources {
		if sc.Stream == s.w.Stream(n) {
			return sc.Through
		}
	}
	s.t.Fatalf("no source cut for %s", n)
	return 0
}

// rewriteStream replaces n's stream copy under the journal dir with frames.
func (s *s01World) rewriteStream(dir string, n Node, frames [][]byte) {
	s.t.Helper()
	if err := os.RemoveAll(filepath.Join(dir, segment.OriginDirectory(s.w.Stream(n)))); err != nil {
		s.t.Fatal(err)
	}
	backend, err := vfs.NewOS(s.ctx, dir)
	if err != nil {
		s.t.Fatal(err)
	}
	mkdirStream(s.t, s.ctx, backend, s.w.Stream(n))
	src, err := segment.OpenOriginSource(s.ctx, backend, s.w.Stream(n), segment.Limits{})
	if err != nil {
		s.t.Fatal(err)
	}
	for _, raw := range frames {
		if _, err := src.Append(s.ctx, raw); err != nil {
			s.t.Fatalf("rewrite %s: %v", n, err)
		}
	}
}

// s01Copy copies the tree src to the new directory dst and returns its
// byte count.
func s01Copy(t *testing.T, src, dst string) int64 {
	t.Helper()
	var n int64
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		n += int64(len(b))
		return os.WriteFile(target, b, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// s01Tree is the file-hash manifest digest of a tree (loss.Manifest).
func s01Tree(t *testing.T, root string) record.Hash {
	t.Helper()
	_, h, err := loss.Manifest(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// s01Rollback is the step 5 state: the validated whole-closure restore,
// the RC17 effects over the pools, and the evidence report.
type s01Rollback struct {
	s         *s01World
	res       restore.Result
	in        restore.Input
	report    []byte
	registry  *loss.MemRegistry
	emergency *loss.MemEmergency
	promises  map[record.UUID]*s01Promises
	installed []loss.Install
	retired   int
	fences    s01Fences
	cmd       *loss.Command
}

// rollback is step 5: stop and exclude, restore the whole closure from S1,
// offer RESTORE_BASELINE, plan, approve with restore-baseline and run
// L1-L7.
func (s *s01World) rollback() {
	s.t.Helper()
	in := s.restoreInput("rollback", s.allMachines(), func(int) bool { return false })
	res, err := restore.Validate(s.ctx, in)
	if err != nil || res.Route != restore.RouteRollback || len(res.Nodes) != int(nodeCount) {
		s.t.Fatalf("rollback restore: %+v %v", res, err)
	}
	r := &s01Rollback{s: s, res: res, in: in, registry: loss.NewMemRegistry(s.w.uuid("s01/registry"), "s01", 9), emergency: &loss.MemEmergency{},
		promises: map[record.UUID]*s01Promises{}}
	r.registry.SetRevision(s.w.Authority.Closure, 4)
	r.cmd = &loss.Command{NodeID: s.w.machines[NodeB].id.String(), DaemonUID: 1000, Now: func() time.Time { return s01Time },
		Audit: func(context.Context, []byte) error { return nil }, Nonce: func() [32]byte { return sha256.Sum256([]byte("s01 nonce")) },
		Report: func(context.Context) ([]byte, error) { return r.report, nil }, Store: &loss.MemStore{}, Effects: r.effects()}
	r.negativesBeforeL1()
	r.report = r.evidence(true, evidence.GuardRecordedStop)
	plan := r.plan()
	approval := r.approve(plan)
	preserved := map[int]record.Hash{}
	for i := range int(nodeCount) {
		preserved[i] = s01Tree(s.t, s.live(i))
	}
	run := r.cmd.Handle(s.ctx, s01Operator, admin.LossRequest{Version: 1, Operation: admin.OpAcceptLoss, Closure: s.w.Authority.Closure.String(),
		Transition: r.transition().String(), Plan: plan, Approval: approval})
	if run.Error != "" || run.Result == nil || !run.Result.Serving {
		s.t.Fatalf("rollback L1-L7: %s %+v", run.Error, run.Result)
	}
	r.oracle(plan, *run.Result.Reservation, preserved)
}

var s01Operator = admin.Peer{UID: 1000, GID: 1000}

func (r *s01Rollback) transition() record.UUID { return r.s.w.uuid("s01/transition") }

// excludedSlots is the exact count of grant slots after the set's cut in
// A's stream (K3 and K4): the closure is stopped and every stream surveyed.
func (r *s01Rollback) excludedSlots() uint64 {
	var n uint64
	through := r.through(NodeA)
	for _, g := range r.s.grants() {
		if g.Sequence > through {
			n++
		}
	}
	return n
}

func (r *s01Rollback) through(n Node) uint64 {
	for _, sc := range r.res.Sources {
		if sc.Stream == r.s.w.Stream(n) {
			return sc.Through
		}
	}
	return 0
}

// evidence is the report of the stopped closure: every launch has route,
// and the validated set is a RESTORE_BASELINE candidate.
func (r *s01Rollback) evidence(validated bool, route evidence.Route) []byte {
	s := r.s
	in := evidence.Input{Cluster: s.w.Authority.Cluster, Closure: s.w.Authority.Closure, Observer: r.newLaunch(NodeB), ObservedAt: s01Time,
		Reasons: []evidence.WaitReason{evidence.UncertainResult}, Authorities: []record.NormalAuthority{s.w.Authority},
		Baselines: []evidence.Baseline{{Artifact: hex.EncodeToString(r.res.SetDigest[:]), Checkpoint: r.res.Checkpoint, ExcludedSlots: r.excludedSlots(), Validated: validated}}}
	yes := true
	for i := range int(nodeCount) {
		l, h := s.w.Launch(Node(i)), r.attestation(Node(i))
		in.Origins = append(in.Origins, evidence.Origin{Launch: l, InReplicas: i < int(NodeD), Report: evidence.Complete})
		x := evidence.Exclusion{Launch: l, Route: evidence.GuardRecordedStop, Attestation: &h, CacheDomainsCovered: &yes}
		if i == int(NodeE) {
			x.Route = route
		}
		in.Exclusions = append(in.Exclusions, x)
	}
	b, _, err := evidence.Encode(in)
	if err != nil {
		s.t.Fatal(err)
	}
	return b
}

func (r *s01Rollback) attestation(n Node) record.Hash {
	return sha256.Sum256([]byte("s01 guard-recorded-stop/" + r.s.w.machines[n].id.String()))
}

func (r *s01Rollback) newLaunch(n Node) record.Launch {
	return record.Launch{Node: r.s.w.machines[n].id, Incarnation: sim.UUID(r.s.w.Seed, "s01/new/"+n.String())}
}

func (r *s01Rollback) suffixes() []record.LossSuffix {
	var out []record.LossSuffix
	for _, sc := range r.res.Sources {
		for _, n := range s01Streams {
			if sc.Stream == r.s.w.Stream(n) && uint64(len(r.s.frames(n))) > sc.Through {
				out = append(out, record.LossSuffix{Stream: sc.Stream, After: sc.Through})
			}
		}
	}
	return out
}

func (r *s01Rollback) input() loss.RollbackInput {
	s := r.s
	rev, _ := r.registry.Revisions(s.ctx, s.w.Authority.Closure)
	em, _ := r.emergency.Observe(s.ctx, s.w.Authority.Closure)
	frames := s.frames(NodeA)
	last, err := record.NormalReference(frames[len(frames)-1])
	if err != nil {
		s.t.Fatal(err)
	}
	var preserve []loss.Preserve
	for i := range int(nodeCount) {
		preserve = append(preserve, loss.Preserve{Holder: s.w.Launch(Node(i)), Stream: s.w.Stream(NodeA), Through: last.Sequence, Last: &last})
	}
	return loss.RollbackInput{Artifact: hex.EncodeToString(r.res.SetDigest[:]), Suffixes: r.suffixes(), Terms: sha256.Sum256([]byte("s01 terms")), PreviewInput: loss.PreviewInput{Evidence: r.report,
		Transition: r.transition(), RegistryRevision: rev.Registry, PolicyRevision: rev.Policy, EmergencyRevision: em.Revision, Cuts: r.res.Cuts,
		Baselines: []record.Hash{r.res.Checkpoint}, Preserve: preserve, A: r.newLaunch(NodeA), B: r.newLaunch(NodeB)}}
}

func (r *s01Rollback) plan() []byte {
	r.s.t.Helper()
	p, err := loss.PreviewRollback(r.input())
	if err != nil {
		r.s.t.Fatal(err)
	}
	b, _, err := loss.EncodePlan(p)
	if err != nil {
		r.s.t.Fatal(err)
	}
	return b
}

func (r *s01Rollback) confirm(action string, plan []byte) string {
	d := admin.LossDigest(plan)
	return admin.LossActionConfirmText(action, r.s.w.Authority.Closure.String(), hex.EncodeToString(d[:]))
}

func (r *s01Rollback) approveRequest(action, confirm string, plan []byte) admin.LossRequest {
	return admin.LossRequest{Version: 1, Operation: admin.OpLossApprove, Closure: r.s.w.Authority.Closure.String(), Transition: r.transition().String(),
		Plan: plan, Confirm: confirm, Action: action}
}

// approve refuses accept-loss on the rollback plan and the accept-loss text
// for restore-baseline, then approves with restore-baseline; the token
// acknowledges the choice's excluded slots (K3, K4).
func (r *s01Rollback) approve(plan []byte) []byte {
	s := r.s
	s.t.Helper()
	for name, req := range map[string]admin.LossRequest{
		"accept-loss action": r.approveRequest("", r.confirm(admin.OpAcceptLoss, plan), plan),
		"accept-loss text":   r.approveRequest(admin.ActionRestoreBaseline, r.confirm(admin.OpAcceptLoss, plan), plan),
	} {
		if rep := r.cmd.Handle(s.ctx, s01Operator, req); rep.Error == "" || rep.Approval != nil {
			s.t.Fatalf("%s approved a rollback plan", name)
		}
	}
	rep := r.cmd.Handle(s.ctx, s01Operator, r.approveRequest(admin.ActionRestoreBaseline, r.confirm(admin.ActionRestoreBaseline, plan), plan))
	if rep.Error != "" {
		s.t.Fatalf("restore-baseline approval: %s", rep.Error)
	}
	a, err := admin.DecodeLossApproval(rep.Approval)
	if err != nil || a.Action != admin.ActionRestoreBaseline || a.Acknowledged.ExcludedSlots != "2" {
		s.t.Fatalf("approval %+v %v", a, err)
	}
	return rep.Approval
}

// negativesBeforeL1: accept-loss preview of the non-BLOCKED report, and no
// RESTORE_BASELINE (so no rollback plan) while one launch lacks a positive
// route or before the validator accepted the set. Nothing is allocated.
func (r *s01Rollback) negativesBeforeL1() {
	s := r.s
	s.t.Helper()
	r.report = r.evidence(true, evidence.GuardRecordedStop)
	if _, err := loss.Preview(r.input().PreviewInput); err == nil {
		s.t.Fatal("accept-loss preview of a closure that is not BLOCKED")
	}
	for name, rep := range map[string][]byte{"not validated": r.evidence(false, evidence.GuardRecordedStop), "E unexcluded": r.evidence(true, evidence.RouteNone)} {
		r.report = rep
		if _, err := loss.PreviewRollback(r.input()); err == nil {
			s.t.Fatalf("%s: rollback plan without a RESTORE_BASELINE offer", name)
		}
	}
	if r.registry.Generations != 0 || r.registry.Serials != 0 {
		s.t.Fatal("a refused rollback allocated a generation or serial")
	}
}

// oracle: kind 19 on new A and B, a new generation whose view holds K1 and
// K2 only, K3 and K4 in the excluded suffix (never replayed: old A's copy
// returning is quarantined) and their old identities refused, and the
// pre-rollback trees byte-identical in their preserved copies.
func (r *s01Rollback) oracle(plan []byte, res loss.Reservation, preserved map[int]record.Hash) {
	s := r.s
	s.t.Helper()
	if res.Generation == s.w.Authority.RecoveryGeneration {
		s.t.Fatal("rollback kept the old generation")
	}
	succ := s01Lineage{r}.Successor(res)
	var rec record.NormalLossRecovery
	for _, n := range []Node{NodeA, NodeB} {
		open, frame, err := s01Recorder{r}.Read(s.ctx, r.newLaunch(n))
		if err != nil {
			s.t.Fatal(err)
		}
		if rec, err = record.VerifyNormalLoss(open, frame, succ, []record.NormalAuthority{s.w.Authority}); err != nil {
			s.t.Fatalf("kind 19 on new %s: %v", n, err)
		}
		view, err := os.ReadFile(filepath.Join(s.pool(int(n)), "private-"+res.Generation.String(), "view"))
		if err != nil || string(view) != "K1\nK2" {
			s.t.Fatalf("new generation view on %s: %q %v", n, view, err)
		}
	}
	through := r.through(NodeA)
	for i, g := range s.grants() {
		if record.LossExcludes(rec, g) != (g.Sequence > through) {
			s.t.Fatalf("grant %d (K%d): excluded %v, after the cut %v", g.Sequence, i+1, record.LossExcludes(rec, g), g.Sequence > through)
		}
	}
	p, err := loss.DecodePlan(plan)
	if err != nil {
		s.t.Fatal(err)
	}
	if err := loss.CheckReturning(rec, p, s.w.Launch(NodeA), s.grants()); !errors.Is(err, loss.ErrQuarantined) {
		s.t.Fatalf("old A replaying K3/K4: %v", err)
	}
	set := r.installed[0].Namespaces
	if err := set.Admit(loss.RequestID{Tag: loss.TagUntyped}); !errors.Is(err, loss.ErrBarred) {
		s.t.Fatalf("old untyped identity after the rollback: %v", err)
	}
	if err := set.Admit(loss.RequestID{Tag: loss.TagTyped, Cluster: s.w.Authority.Cluster, Namespace: res.Namespace}); err != nil {
		s.t.Fatalf("new namespace refused: %v", err)
	}
	for i := range int(nodeCount) {
		got := s01Tree(s.t, filepath.Join(s.pool(i), loss.PreservedDir, r.transition().String(), "live"))
		if got != preserved[i] {
			s.t.Fatalf("N%d pre-rollback tree changed in its preserved copy", i)
		}
	}
}

func (r *s01Rollback) effects() loss.Effects {
	s := r.s
	stores := map[record.UUID]fence.PromiseStore{}
	for i := range int(nodeCount) {
		p := &s01Promises{}
		r.promises[s.w.machines[i].id] = p
		stores[s.w.machines[i].id] = p
	}
	return loss.Effects{Registry: r.registry, Emergency: r.emergency, Fences: &r.fences, Promises: stores,
		Preserver: loss.DirPreserver{Root: func(l record.Launch) string { return s.pool(r.machineOf(l.Node)) }, Rel: func(loss.Preserve) string { return "live" }},
		Excluder:  s01Excluder{r}, Materialize: s01Materializer{r}, Recorder: s01Recorder{r}, Retirer: s01Retirer{r}, Installer: s01Installer{r}, Lineage: s01Lineage{r},
		Evidence: func(context.Context) ([32]byte, error) { return admin.RecoveryEvidenceDigest(r.report), nil }}
}

func (r *s01Rollback) machineOf(id record.UUID) int {
	for i := range int(nodeCount) {
		if r.s.w.machines[i].id == id {
			return i
		}
	}
	r.s.t.Fatalf("unknown node %s", id)
	return -1
}

type s01Excluder struct{ r *s01Rollback }

func (e s01Excluder) Exclude(_ context.Context, l record.Launch) evidence.Exclusion {
	h, yes := e.r.attestation(Node(e.r.machineOf(l.Node))), true
	return evidence.Exclusion{Launch: l, Route: evidence.GuardRecordedStop, Attestation: &h, CacheDomainsCovered: &yes}
}

type s01Promises struct{ seen [][]byte }

func (p *s01Promises) Closed(record.NormalAuthority) error { return nil }

func (p *s01Promises) Promise(_ context.Context, _ record.NormalAuthority, tp record.TransitionPromise, _ promise.GrantReader) (promise.Result, error) {
	b, err := record.EncodeTransitionPromise(tp)
	if err != nil {
		return promise.Result{}, err
	}
	for _, x := range p.seen {
		if string(x) == string(b) {
			return promise.Result{Outcome: promise.Duplicate}, nil
		}
	}
	p.seen = append(p.seen, b)
	return promise.Result{Outcome: promise.Accepted}, nil
}

type s01Fences struct{ records []fence.Completion }

func (f *s01Fences) AppendCompletion(_ context.Context, c fence.Completion) error {
	f.records = append(f.records, c)
	return nil
}

// s01Materializer installs the restored S1 baseline (the restored data
// tree's view) into fresh private roots on new A and B.
type s01Materializer struct{ r *s01Rollback }

func (m s01Materializer) Materialize(_ context.Context, p loss.Plan, res loss.Reservation) ([2]record.Hash, error) {
	var out [2]record.Hash
	for i, l := range []record.Launch{p.A, p.B} {
		n := m.r.machineOf(l.Node)
		view, err := os.ReadFile(filepath.Join(m.r.s.pool(n), "restore-rollback", "data", "view"))
		if err != nil {
			return out, err
		}
		dir := filepath.Join(m.r.s.pool(n), "private-"+res.Generation.String())
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return out, err
		}
		if err := os.WriteFile(filepath.Join(dir, "view"), view, 0o600); err != nil {
			return out, err
		}
		out[i] = sha256.Sum256(view)
	}
	return out, nil
}

type s01Recorder struct{ r *s01Rollback }

func (c s01Recorder) dir(l record.Launch) string {
	return filepath.Join(c.r.s.pool(c.r.machineOf(l.Node)), "new-stream")
}

func (c s01Recorder) Write(_ context.Context, l record.Launch, open, frame []byte) error {
	if err := os.MkdirAll(c.dir(l), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(c.dir(l), "1"), open, 0o600); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(c.dir(l), "2"), frame, 0o600)
}

func (c s01Recorder) Read(_ context.Context, l record.Launch) ([]byte, []byte, error) {
	open, err := os.ReadFile(filepath.Join(c.dir(l), "1"))
	if err != nil {
		return nil, nil, err
	}
	frame, err := os.ReadFile(filepath.Join(c.dir(l), "2"))
	return open, frame, err
}

// s01Retirer ends the old generation; no successor is installed before.
type s01Retirer struct{ r *s01Rollback }

func (e s01Retirer) Retire(context.Context, []byte) error {
	if len(e.r.installed) != 0 {
		return errors.New("a successor is installed before the old generation is retired")
	}
	e.r.retired++
	return nil
}

type s01Installer struct{ r *s01Rollback }

func (i s01Installer) Install(_ context.Context, in loss.Install) error {
	i.r.installed = append(i.r.installed, in)
	return nil
}

// s01Lineage: the successor keeps the closure, placement and configuration
// under the new generation, epoch 2, with new A and B launches.
type s01Lineage struct{ r *s01Rollback }

func (l s01Lineage) Predecessors() []record.NormalAuthority {
	return []record.NormalAuthority{l.r.s.w.Authority}
}

func (l s01Lineage) Successor(res loss.Reservation) record.NormalAuthority {
	a := l.r.s.w.Authority
	a.RegistryRevision, a.RecoveryGeneration, a.ManifestVersion = res.Revision, res.Generation, 2
	v := a.Volumes[0]
	a.Volumes = []record.NormalVolume{{Volume: v.Volume, Generation: res.Generation, Configuration: v.Configuration, Epoch: 2, Replicas: v.Replicas}}
	a.Sequencer, a.OwnerPartner = l.r.newLaunch(NodeA), l.r.newLaunch(NodeB)
	return a
}

func (l s01Lineage) Stream(res loss.Reservation) record.OriginStream {
	st := l.r.s.w.Stream(NodeA)
	st.Generation, st.Epoch, st.Journal = res.Generation, 2, sim.UUID(l.r.s.w.Seed, "s01/new-journal")
	return st
}

func (l s01Lineage) Promise(pred record.NormalAuthority, transition record.UUID, res loss.Reservation) record.TransitionPromise {
	h, _ := record.NormalAuthorityHash(pred)
	s := l.r.s
	closeRef := record.NormalRef{Stream: s.w.Stream(NodeA), Sequence: 1, Creator: s.w.Launch(NodeA), Kind: record.NormalCloseKind, SHA256: sha256.Sum256([]byte("s01 close"))}
	return record.TransitionPromise{Transition: transition, PredecessorAuthority: h, RegistryRevision: res.Revision, Epoch: 2, Term: res.Revision,
		Exclusions: []record.NormalRef{closeRef}}
}

// s01FlipSignature changes one hex digit of the seal's signature.
func s01FlipSignature(seal []byte) []byte {
	out := slices.Clone(seal)
	i := strings.Index(string(out), `"signature":"`) + len(`"signature":"`)
	if out[i] == '0' {
		out[i] = '1'
	} else {
		out[i] = '0'
	}
	return out
}
