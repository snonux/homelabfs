package barrier

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/retention"
	"git.buetow.org/homelabfs/internal/snapshot"
	"git.buetow.org/homelabfs/internal/vfs"
)

const (
	nodeA = byte(0x0a)
	nodeB = byte(0x0b)
	nodeC = byte(0x0c)
)

func id(b byte) record.UUID {
	var u record.UUID
	for i := range u {
		u[i] = b
	}
	return u
}

func hash(b byte) record.Hash {
	var h record.Hash
	for i := range h {
		h[i] = b
	}
	return h
}

func launch(n byte) record.Launch { return record.Launch{Node: id(n), Incarnation: id(n + 0x40)} }

func stream(origin byte) record.OriginStream {
	return record.OriginStream{Cluster: id(0xc1), Volume: id(0xf1), Generation: id(0x22), Configuration: id(0x33), Epoch: 1, Origin: id(origin), Journal: id(origin + 0x80)}
}

func authority() record.NormalAuthority {
	return record.NormalAuthority{Cluster: id(0xc1), Registry: id(0xc3), RegistryRevision: 1, RecoveryGeneration: id(0xc4), Closure: id(0xc2),
		ManifestVersion: 1, Admitted: []record.UUID{id(nodeA), id(nodeB), id(nodeC)},
		Volumes:   []record.NormalVolume{{Volume: id(0xf1), Generation: id(0x22), Configuration: id(0x33), Epoch: 1, Replicas: []record.UUID{id(nodeA), id(nodeB), id(nodeC)}}},
		Sequencer: launch(nodeA), OwnerPartner: launch(nodeB), FenceLineage: []record.Hash{hash(0xfe)}}
}

func authorityHex(t testing.TB) string {
	h, err := record.NormalAuthorityHash(authority())
	if err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(h[:])
}

const runK = "7"

var plan = strings.Repeat("03", 32)

// allowlist covers the fixture exactly: per node one control, and one data
// and one journal entry for the one volume.
func allowlist() admin.SnapshotAllowlist {
	vol := id(0xf1).String()
	var es []admin.SnapshotAllowlistEntry
	for i, n := range []byte{nodeA, nodeB, nodeC} {
		host := fmt.Sprintf("hfs-test%d", i)
		node := id(n).String()
		es = append(es,
			admin.SnapshotAllowlistEntry{Node: node, Host: host, Dataset: fmt.Sprintf("hfsctl%d/control/hfs-run-7/node", i), DatasetGUID: fmt.Sprint(100 + 3*i), Role: "control", Children: []string{}, EncryptionRoot: "root", KeyID: "k"},
			admin.SnapshotAllowlistEntry{Node: node, Host: host, Dataset: fmt.Sprintf("hfsdata%d/data/hfs-run-7/v1", i), DatasetGUID: fmt.Sprint(101 + 3*i), Role: "data", Volume: &vol, Children: []string{}, EncryptionRoot: "root", KeyID: "k"},
			admin.SnapshotAllowlistEntry{Node: node, Host: host, Dataset: fmt.Sprintf("hfsjrnl%d/journal/hfs-run-7/v1", i), DatasetGUID: fmt.Sprint(102 + 3*i), Role: "journal", Volume: &vol, Children: []string{}, EncryptionRoot: "root", KeyID: "k"})
	}
	slices.SortFunc(es, func(a, b admin.SnapshotAllowlistEntry) int {
		return strings.Compare(a.Node+"\x00"+a.Dataset, b.Node+"\x00"+b.Dataset)
	})
	return admin.SnapshotAllowlist{Schema: admin.SnapshotAllowlistSchema, Run: id(0x77).String(), RunK: runK, PlanSHA256: plan,
		Cluster: id(0xc1).String(), Closure: id(0xc2).String(), HoldPrefix: "hfs_canary_7_", Entries: es}
}

func encodeAllowlist(t testing.TB, a admin.SnapshotAllowlist) []byte {
	b, err := admin.EncodeSnapshotAllowlist(a)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func request(t testing.TB, set record.UUID, allow []byte) admin.SnapshotBarrierRequest {
	d := sha256.Sum256(allow)
	return admin.SnapshotBarrierRequest{Schema: admin.SnapshotBarrierRequestSchema, Closure: id(0xc2).String(), Set: set.String(),
		AllowlistSHA256: hex.EncodeToString(d[:]), PlanSHA256: plan, ExpectedAuthoritySHA256: authorityHex(t), Kind: "clean",
		Deadlines: admin.SnapshotDeadlines{GateMS: 15000, CutMS: 15000, HoldMS: 60000}}
}

func encodeRequest(t testing.TB, r admin.SnapshotBarrierRequest) []byte {
	b, err := admin.EncodeSnapshotBarrierRequest(r)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func ack(t testing.TB, set record.UUID, e admin.SnapshotAllowlistEntry) []byte {
	tag := "hfs_canary_7_" + set.String()
	children := []admin.SnapshotAckChild{}
	for i, c := range e.Children {
		children = append(children, admin.SnapshotAckChild{Dataset: c, DatasetGUID: fmt.Sprint(900 + i), SnapshotGUID: fmt.Sprint(950 + i)})
	}
	d := sha256.Sum256([]byte(e.Dataset))
	b, err := admin.EncodeSnapshotHoldAck(admin.SnapshotHoldAckDoc{Schema: admin.SnapshotHoldAckSchema, Set: set.String(), Node: e.Node,
		Dataset: e.Dataset, DatasetGUID: e.DatasetGUID, Snapshot: e.Dataset + "@" + tag, SnapshotGUID: "5", CreateTXG: "6",
		HoldTag: tag, Holder: holder, Children: children, EntrySHA256: hex.EncodeToString(d[:])})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

const holder = "zfs-hold-tool"

type fakeGate struct {
	closed        bool
	closes, opens int
	failClose     error
	failOpens     int // the next failOpens Open calls fail
}

func (g *fakeGate) Close(context.Context, record.UUID) error {
	if g.failClose != nil {
		return g.failClose
	}
	g.closed = true
	g.closes++
	return nil
}

func (g *fakeGate) Open(context.Context, record.UUID) error {
	if g.failOpens > 0 {
		g.failOpens--
		return errors.New("transient open failure")
	}
	g.closed = false
	g.opens++
	return nil
}

// fakeCapture counts captures across machine lifetimes.
type fakeCapture struct {
	calls int
	err   error
	delay time.Duration
	clock *time.Duration
}

func captureResult() Capture {
	h, _ := record.NormalAuthorityHash(authority())
	cert := record.NormalRef{Stream: stream(nodeA), Sequence: 6, Creator: launch(nodeA), Kind: record.NormalSelectionKind, SHA256: hash(0x66)}
	return Capture{Authority: h, Checkpoint: hash(0x0c),
		Cuts:   []record.NormalCut{{Volume: id(0xf1), Selected: record.SelectedRef{Slot: record.OrderedSlot{Authority: h, Sequencer: launch(nodeA), Serial: 2}, Certificate: cert}}},
		Floors: []snapshot.Floor{{Stream: stream(nodeA), Floor: 1}, {Stream: stream(nodeC), Floor: 3}}}
}

func (c *fakeCapture) Capture(context.Context, record.UUID) (Capture, error) {
	c.calls++
	if c.clock != nil {
		*c.clock += c.delay
	}
	if c.err != nil {
		return Capture{}, c.err
	}
	return captureResult(), nil
}

// world is one simulated node A: its vfs, its RAM collaborators and the
// counters that survive a crash (they model the outside observer).
type world struct {
	t       *testing.T
	ctx     context.Context
	sim     *vfs.Simulator
	gate    *fakeGate
	capture *fakeCapture
	pins    *testPins
	now     time.Duration
	crash   func(Point) bool
	m       *Machine
}

func newWorld(t *testing.T, seed uint64) *world {
	w := &world{t: t, ctx: context.Background(), sim: newSim(t, seed, vfs.Random), gate: &fakeGate{}, pins: &testPins{}}
	w.capture = &fakeCapture{clock: &w.now}
	w.open()
	return w
}

func (w *world) config() Config {
	return Config{Authority: authority(), Creator: launch(nodeA), Holder: holder, Gate: w.gate, Capture: w.capture, Pins: w.pins,
		Now: func() time.Duration { return w.now }, Crash: w.crash}
}

// log is the machine's records: a Log, which stands for A's stream with a B
// that holds and permits everything.
func (w *world) log() *Log { return w.m.log.(*Log) }

func (w *world) open() {
	w.t.Helper()
	l, err := OpenLog(w.ctx, w.sim, "barrier.log", stream(nodeA))
	if err != nil {
		w.t.Fatal(err)
	}
	m, err := Open(w.ctx, l, w.config())
	if err != nil {
		w.t.Fatal(err)
	}
	w.m = m
}

// restart crashes the vfs and loses every RAM collaborator: the gate is
// open again (a restart never resumes a gate) and the pin table is empty.
func (w *world) restart() {
	w.t.Helper()
	w.sim.Crash()
	w.gate.closed = false
	w.pins = &testPins{}
	w.crash = nil
	w.open()
}

func (w *world) start(set record.UUID) admin.SnapshotBarrierStatus {
	w.t.Helper()
	allow := encodeAllowlist(w.t, allowlist())
	s, err := w.m.Request(w.ctx, encodeRequest(w.t, request(w.t, set, allow)), allow)
	if err != nil {
		w.t.Fatal(err)
	}
	return s
}

func (w *world) ackAll(set record.UUID) (admin.SnapshotBarrierStatus, error) {
	var s admin.SnapshotBarrierStatus
	var err error
	for _, e := range allowlist().Entries {
		if s, err = w.m.HoldAck(w.ctx, ack(w.t, set, e)); err != nil {
			return s, err
		}
	}
	return s, nil
}

// records decodes the log's kind 24 records of set in order.
func (w *world) records(set record.UUID) []snapshot.Barrier {
	var out []snapshot.Barrier
	for _, e := range w.m.log.Entries() {
		if e.Kind != snapshot.BarrierKind {
			continue
		}
		b, err := snapshot.DecodeBarrier(e.Body)
		if err != nil {
			w.t.Fatal(err)
		}
		if b.Set == set {
			out = append(out, b)
		}
	}
	return out
}

func phases(bs []snapshot.Barrier) string {
	var out []string
	for _, b := range bs {
		s := b.Phase.String()
		if b.Reason != snapshot.ReasonNone {
			s += "(" + b.Reason.String() + ")"
		}
		out = append(out, s)
	}
	return strings.Join(out, ",")
}

func snapshotPins(ps []retention.Pin) int {
	n := 0
	for _, p := range ps {
		if p.Category == retention.CategorySnapshot {
			n++
		}
	}
	return n
}

func refusal(err error) string {
	var r *Refusal
	if errors.As(err, &r) {
		return r.Reason
	}
	return ""
}

// testPins is a MemPins whose next fail SetPins calls fail.
type testPins struct {
	MemPins
	fail int
}

func (p *testPins) SetPins(set record.UUID, pins []retention.Pin) error {
	if p.fail > 0 {
		p.fail--
		return errors.New("pin table unavailable")
	}
	return p.MemPins.SetPins(set, pins)
}
