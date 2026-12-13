package local

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"sync"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/emergency/gate"
	"git.buetow.org/homelabfs/internal/emergency/registry"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The fixtures build one 2.0 cluster 01 with members 44 (designated
// survivor), 55 and 66 (barred old peers), one closure 99 of volume 11 and
// its emergency history (generation 23, configuration 34, epoch 8) starting
// at sequence 1. Launch n of the survivor has incarnation 70+n and launch
// UUID 80+n.

const (
	nodeA = 0x44
	nodeB = 0x55
	nodeC = 0x66
)

var bg = context.Background()

func id(b byte) em.UUID { return em.UUID(bytes.Repeat([]byte{b}, 16)) }

func hash(b byte) [32]byte { return [32]byte(bytes.Repeat([]byte{b}, 32)) }

func launchOf(n byte) em.NodeLaunch {
	return em.NodeLaunch{Node: id(nodeA), Incarnation: id(0x70 + n), Launch: id(0x80 + n)}
}

func history(seq uint64) em.Position {
	return em.Position{Volume: id(0x11), Generation: id(0x23), Configuration: id(0x34), Epoch: 8, Sequence: seq}
}

func scope() em.Scope {
	return em.Scope{Closures: []em.ClosureKey{{Closure: id(0x99), Version: 1, Volumes: []em.UUID{id(0x11)}}}}
}

func budget() em.Budget {
	return em.Budget{
		TotalBytes:   1000,
		PerVolume:    []em.VolumeBudget{{Volume: id(0x11), Ceiling: 500, StopAt: 400, Reserve: 50}},
		ReserveBytes: 10, QueueBytes: 10, GraphBytes: 10, ArchiveBytes: 10, StagingBytes: 10,
		Deadline: em.Time{Seconds: 1700000900},
	}
}

func objRef(kind em.Kind, b byte) em.ObjectRef {
	return em.ObjectRef{Kind: kind, Length: 100, SHA256: hash(b)}
}

func mustObject(t testing.TB, kind em.Kind, payload string) ([]byte, em.ObjectRef) {
	t.Helper()
	b, err := em.EncodeObject(kind, []byte(payload))
	if err != nil {
		t.Fatal(err)
	}
	r, err := em.RefOf(b)
	if err != nil {
		t.Fatal(err)
	}
	return b, r
}

// world is one survivor: the journal disk, the independent control disk,
// the selected manifest object and the current Control.
type world struct {
	t         testing.TB
	disk      *faultFS
	control   *faultFS
	selection []byte
	selRef    em.ObjectRef
	launch    byte
	revision  uint64
	ctlBytes  []byte
	ctlRef    em.ObjectRef
	witness   gate.Witness
	j         *Journal
	auth      map[byte]em.AuthorityRef
	authObj   map[byte][]byte
}

func newWorld(t testing.TB) *world {
	t.Helper()
	w := &world{t: t, disk: newFaultFS(t), control: newFaultFS(t), launch: 1, revision: 7,
		auth: map[byte]em.AuthorityRef{}, authObj: map[byte][]byte{}}
	w.selection, w.selRef = mustObject(t, em.KindSelection, "selection")
	w.publish()
	return w
}

// controlRecord is the EMERGENCY_ACTIVE record with the survivor's current
// launch and the selected manifest in its evidence.
func (w *world) controlRecord() em.Control {
	cur := launchOf(w.launch)
	prev := objRef(em.KindControl, byte(w.revision))
	plan, approval := objRef(em.KindPlan, 0xa1), objRef(em.KindApproval, 0xa2)
	return em.Control{Registry: id(0x0a), Cluster: id(1), Run: id(2), Revision: w.revision, Previous: &prev,
		Transition: id(0x31), Generation: id(0x23), Designated: id(nodeA), Current: &cur,
		Phase: em.PhaseEmergencyActive, Plan: &plan, Approval: &approval, Scope: scope(), Budget: budget(),
		Evidence:     []em.ObjectRef{w.selRef},
		Coordination: em.Coordination{Lineage: id(0x0c), Predecessors: []em.UUID{id(0x0b)}, ConfigurationSHA256: hash(0xcf)}}
}

func (w *world) publish() {
	w.t.Helper()
	b, err := em.EncodeControlObject(w.controlRecord(), em.Minor20)
	if err != nil {
		w.t.Fatal(err)
	}
	r, err := registry.ObjectRefOf(b)
	if err != nil {
		w.t.Fatal(err)
	}
	w.ctlBytes, w.ctlRef = b, r
}

func (w *world) ctl() em.Control {
	w.t.Helper()
	c, err := em.DecodeControlObject(w.ctlBytes, em.Minor20)
	if err != nil {
		w.t.Fatal(err)
	}
	return c
}

func (w *world) config() Config {
	return Config{Minor: em.Minor20, Launch: launchOf(w.launch), Disk: w.disk, Control: w.control,
		Streams: []em.Position{history(1)}}
}

// activate starts the first launch's journal and makes the manifest durable.
func (w *world) activate() *Journal {
	w.t.Helper()
	j, err := Activate(bg, w.config(), w.ctl())
	if err != nil {
		w.t.Fatal(err)
	}
	w.j = j
	if _, err := j.PutObject(bg, w.selection); err != nil {
		w.t.Fatal(err)
	}
	if _, err := j.PutObject(bg, w.authority(w.launch)); err != nil {
		w.t.Fatal(err)
	}
	if err := j.Sync(bg); err != nil {
		w.t.Fatal(err)
	}
	return j
}

func members() []em.UUID { return []em.UUID{id(nodeA), id(nodeB), id(nodeC)} }

// boot runs the EM13 boot gate for the survivor's current launch.
func (w *world) boot() gate.Decision {
	d := gate.Decide(gate.BootEvidence{Self: launchOf(w.launch), Cluster: id(1), Members: members(),
		Minor: em.Minor20, Control: w.ctlBytes, Witness: w.witness, Guard: registry.Guard{Revision: w.revision}})
	if d.Outcome != gate.Refuse {
		w.witness = d.Witness
	}
	return d
}

// relaunch models a positively stopped survivor and a fresh guarded launch:
// both disks crash, the registry publishes a higher Control revision naming
// the new launch, and the boot gate runs.
func (w *world) relaunch() gate.Decision {
	w.t.Helper()
	w.disk.crash()
	w.control.crash()
	w.launch++
	w.revision++
	w.publish()
	return w.boot()
}

func (w *world) restart() (*Journal, Replayed, error) {
	w.t.Helper()
	d := w.relaunch()
	j, r, err := Restart(bg, w.config(), d, w.ctlBytes)
	if err == nil {
		w.j = j
	}
	return j, r, err
}

// authority returns the kind-1 EmergencyAuthority object of launch n.
func (w *world) authority(n byte) []byte {
	w.t.Helper()
	if b, ok := w.authObj[n]; ok {
		return b
	}
	normal := em.AuthorityRef{Tag: em.AuthorityNormalV1, NormalV1: em.NormalAuthorityV1{
		Volume: id(0x11), Generation: id(0x22), Configuration: id(0x33), Epoch: 7,
		Owner: id(nodeA), Partner: id(nodeB), Members: members(),
		CoordinatorTerm: 9, OwnerIncarnation: id(0x6f), PartnerIncarnation: id(0x88)}}
	a := em.EmergencyAuthority{Cluster: id(1), Run: id(2), Generation: id(0x23), Transition: id(0x31),
		Designated: id(nodeA), Incarnation: launchOf(n).Incarnation, Launch: objRef(em.KindLaunchEvidence, 0xe0+n),
		Closure: scope().Closures[0], Histories: []em.Position{history(1)}, Members: members(),
		Predecessors: []em.PredecessorAuthority{{Volume: id(0x11), Authority: normal}},
		Control:      objRef(em.KindControl, 0xc4), Plan: objRef(em.KindPlan, 0xa1),
		Prospective: []em.ProspectiveRef{em.ProspectiveOf(0, []byte("descriptor"))}}
	b, err := em.EncodeEmergencyAuthorityObject(a)
	if err != nil {
		w.t.Fatal(err)
	}
	ref, err := em.NewEmergencyAuthorityRef(id(0x11), b)
	if err != nil {
		w.t.Fatal(err)
	}
	w.authObj[n], w.auth[n] = b, ref
	return b
}

func (w *world) authRef() em.AuthorityRef {
	w.authority(w.launch)
	return w.auth[w.launch]
}

func (w *world) header(kind uint16, op byte) em.FrameHeader {
	h := history(w.j.Next(history(0)))
	return em.FrameHeader{Minor: em.Minor20, Kind: kind, Volume: h.Volume, Generation: h.Generation,
		Configuration: h.Configuration, Epoch: h.Epoch, Sequence: h.Sequence, Operation: id(op),
		Incarnation: launchOf(w.launch).Incarnation, Observed: em.Time{Seconds: 1700000000}}
}

func (w *world) encode(f em.Frame) []byte {
	w.t.Helper()
	b, err := em.EncodeFrame(f)
	if err != nil {
		w.t.Fatalf("kind %d seq %d: %v", f.Header.Kind, f.Header.Sequence, err)
	}
	return b
}

func mutationBody(op byte) record.Mutation {
	vol := record.UUID(id(0x11))
	ts := record.Time{Seconds: -1, Nanoseconds: 123456789}
	obj := record.ObjectID{Home: vol, Allocation: record.UUID(id(op))}
	edit := record.ObjectEdit{Object: obj, ExpectedRevision: 1, After: record.Metadata{
		Revision: 2, Type: 1, Mode: 0o644, Nlink: 1, Atime: ts, Mtime: ts, Ctime: ts}}
	return record.Mutation{Intent: record.Intent{Kind: 9, Arguments: record.Truncate{Object: obj}, SelectedMetadata: []record.ObjectEdit{edit}},
		Redo: record.Redo{Objects: []record.ObjectEdit{edit}}}
}

// mutation is the next mode-E MUTATION frame of operation op.
func (w *world) mutation(op byte) []byte {
	return w.encode(em.Frame{Header: w.header(em.RecordMutation, op), Mode: em.ModeEmergency, Authority: w.authRef(),
		Body: &em.Inherited{Body: em.TValue{Value: mutationBody(op)}}})
}

// commit is the next E_COMMIT of operation op for its MUTATION.
func (w *world) commit(op byte, mutation em.RecordRef) []byte {
	seq := mutation.Frame.Position.Sequence
	return w.encode(em.Frame{Header: w.header(em.RecordECommit, op), Mode: em.ModeEmergency, Authority: w.authRef(),
		Body: em.ECommit{Mutation: mutation, Dependencies: []em.Position{history(seq)}, Selected: w.selRef}})
}

// write appends MUTATION and E_COMMIT of op to the current journal j
// without syncing.
func (w *world) write(j *Journal, op byte) (em.RecordRef, error) {
	if _, err := j.PutObject(bg, w.authority(w.launch)); err != nil {
		return em.RecordRef{}, err
	}
	m, err := j.Append(bg, w.mutation(op))
	if err != nil {
		return em.RecordRef{}, err
	}
	return j.Append(bg, w.commit(op, m))
}

func (w *world) proof(target em.RecordRef) Proof {
	return Proof{Target: target, Objects: []em.ObjectRef{w.selRef}, Authority: w.authRef(),
		Observed: em.Time{Seconds: 1700000001}}
}

// operation runs one complete local-only operation: write, sync, protect.
func (w *world) operation(j *Journal, op byte) (Completion, error) {
	c, err := w.write(j, op)
	if err != nil {
		return Completion{}, err
	}
	if err := j.Sync(bg); err != nil {
		return Completion{}, err
	}
	return j.Protect(bg, w.proof(c))
}

// faultFS is a crash simulator with one injected fault: operation number
// failAt (counted over writes, syncs, renames and directory syncs) returns
// failErr, and so does every counted operation after it (until crash or arm).
type faultFS struct {
	*vfs.Simulator
	mu      sync.Mutex
	ops     int
	failAt  int
	failErr error
	log     []string
}

func newFaultFS(t testing.TB) *faultFS {
	t.Helper()
	s, err := vfs.NewSimulator(vfs.Config{Seed: 1})
	if err != nil {
		t.Fatal(err)
	}
	return &faultFS{Simulator: s}
}

func (f *faultFS) crash() {
	f.mu.Lock()
	f.failAt, f.failErr = 0, nil
	f.mu.Unlock()
	f.Simulator.Crash()
}

// arm makes the n-th counted operation from now fail with err.
func (f *faultFS) arm(n int, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ops, f.failAt, f.failErr = 0, n, err
}

func (f *faultFS) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ops
}

func (f *faultFS) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ops, f.log = 0, nil
}

func (f *faultFS) step(what string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ops++
	f.log = append(f.log, what)
	if f.failAt != 0 && f.ops >= f.failAt {
		return f.failErr
	}
	return nil
}

func (f *faultFS) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	file, err := f.Simulator.Open(ctx, name, flag, perm)
	if err != nil {
		return nil, err
	}
	return &faultFile{File: file, fs: f, name: name}, nil
}

func (f *faultFS) Rename(ctx context.Context, from, to string) error {
	if err := f.step("rename " + to); err != nil {
		return err
	}
	return f.Simulator.Rename(ctx, from, to)
}

func (f *faultFS) SyncDir(ctx context.Context, name string) error {
	if err := f.step("syncdir " + name); err != nil {
		return err
	}
	return f.Simulator.SyncDir(ctx, name)
}

type faultFile struct {
	vfs.File
	fs   *faultFS
	name string
}

func (f *faultFile) WriteAt(ctx context.Context, b []byte, off int64) (int, error) {
	if err := f.fs.step("write " + f.name); err != nil {
		return 0, err
	}
	return f.File.WriteAt(ctx, b, off)
}

func (f *faultFile) Sync(ctx context.Context) error {
	if err := f.fs.step("sync " + f.name); err != nil {
		return err
	}
	return f.File.Sync(ctx)
}

var errCrash = errors.New("simulated crash")

var errNoSpace = &fs.PathError{Op: "write", Path: "journal", Err: syscall.ENOSPC}

func newRandomSimulator(seed uint64) (*vfs.Simulator, error) {
	return vfs.NewSimulator(vfs.Config{Seed: seed, DataLoss: vfs.Random, NamespaceLoss: vfs.Random})
}
