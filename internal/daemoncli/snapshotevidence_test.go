package daemoncli

// Task 9b5: one snapshot barrier end to end over three daemons, with the real
// checkpoint producer, and the restore of what it left
// (docs/spec/Checkpoints-W3-producer.md, "Evidence for a snapshot barrier").
//
// What production lacks comes from the tests, through serveOptions.assemble:
//
//   - rolling journals, and A's copies of the other streams. deliver appends the
//     origins' durable frames one by one; gb5 brings the delivery;
//   - the planner of a REQUEST (G-09) and a trust delegate that accepts;
//   - a baseline that holds one file, so that payload bytes are in the set;
//   - a grant reader that knows no grant.
//
// Daemons run in the test's process. One is "killed" by its stop: it writes no
// barrier record, but unlike a crash it closes its files.

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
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
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/snapshot"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
	"git.buetow.org/homelabfs/internal/snapshot/restore"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// evidenceLimits seal an instance every three frames, so that a set of a few
// writes already has archives.
var evidenceLimits = segment.OriginLimits{Instance: segment.Limits{Segments: 3}, Instances: 64}

// evidenceJournals are rolling journals. With bounded, a stream has so many
// instances, and with reserve it keeps retention's reserve.
type evidenceJournals struct {
	normalnode.SegmentJournals
	bounded int
	reserve bool
}

func (j evidenceJournals) Open(ctx context.Context, stream record.OriginStream) (origin.Source, uint64, error) {
	limits := evidenceLimits
	if j.bounded > 0 {
		limits.Instances = j.bounded
	}
	src, err := openRolling(ctx, j.SegmentJournals, stream, limits)
	if err != nil {
		return nil, 0, err
	}
	if j.reserve {
		if err := src.ReserveRelease(ctx, []record.UUID{}); err != nil {
			return nil, 0, err
		}
	}
	n, err := countFrames(ctx, src)
	return src, n + 1, err
}

func openRolling(ctx context.Context, j normalnode.SegmentJournals, stream record.OriginStream, limits segment.OriginLimits) (*segment.OriginSource, error) {
	if _, _, err := j.Open(ctx, stream); err != nil && !errors.Is(err, segment.ErrLimit) {
		return nil, err // it made the directories
	}
	return segment.OpenRollingOriginSource(ctx, j.Backend, stream, limits)
}

func countFrames(ctx context.Context, src *segment.OriginSource) (n uint64, err error) {
	cursor, err := src.Cursor(ctx, nil)
	for err == nil {
		if _, _, err = cursor.Next(ctx); err == nil {
			n++
		}
	}
	if errors.Is(err, io.EOF) {
		err = nil
	}
	return n, err
}

// everyPhase is the trust delegate that no daemon has.
type everyPhase struct{}

func (everyPhase) Check(ctx context.Context, _ logicalview.Check) error { return ctx.Err() }

var (
	evidenceRoot = fsapi.ObjectID{Home: uuidN(7), Allocation: uuidN(0x91)}
	evidenceFile = fsapi.ObjectID{Home: uuidN(7), Allocation: uuidN(0x92)}
)

// fileBaseline is a committed volume that holds one file, "data".
type fileBaseline struct{ data []byte }

func (b fileBaseline) Baseline(context.Context) (storage.Snapshot, storage.Limits, error) {
	return storage.Snapshot{}, storage.Limits{}, errors.New("the baseline needs its authority")
}

func (b fileBaseline) BaselineFor(_ context.Context, a record.NormalAuthority) (storage.Snapshot, storage.Limits, error) {
	v, size := a.Volumes[0], int64(len(b.data))
	return storage.Snapshot{Data: [][]byte{b.data}, Image: storage.Image{Version: 1, Volume: v.Volume, Root: evidenceRoot,
		Position: fsapi.Position{Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch},
		Objects: []storage.Object{
			{Descriptor: storage.Descriptor{Object: evidenceRoot, Kind: fsapi.Directory, Creation: uuidN(0x93)}, LedgerRevision: 1, Parent: &storage.Parent{Object: evidenceRoot, Revision: 1},
				Attr: fsapi.Attr{Object: evidenceRoot, Kind: fsapi.Directory, Mode: 0o755, Nlink: 2, Revision: 1}},
			{Descriptor: storage.Descriptor{Object: evidenceFile, Kind: fsapi.Regular, Creation: uuidN(0x94)}, LedgerRevision: 1, References: []storage.Reference{{Parent: evidenceRoot, Name: "data", Revision: 1}},
				Attr: fsapi.Attr{Object: evidenceFile, Kind: fsapi.Regular, Mode: 0o644, Size: size, Nlink: 1, Revision: 1}},
		},
		Entries:  []storage.Entry{{Parent: evidenceRoot, Name: "data", Revision: 1, Target: &evidenceFile}},
		Payloads: []storage.Payload{{Object: evidenceFile, Size: size, SHA256: storage.PayloadDigest(b.data)}}}}, serveStoreLimits, nil
}

// The points at which a capture can be stopped.
const (
	pointStreams   = "the copies are read"     // before anything is archived
	pointPromise   = "the baseline is written" // everything is read, nothing published
	pointPointer   = "the pointer moves"       // the manifest is durable
	pointPublished = "the pointer has moved"   // published, no CUT yet
)

// stop holds one capture at a point until it is let go or its context ends. The
// store gives a rename no context that ends: a stop or an install waits for it.
type stop struct {
	point         string
	reached, free chan struct{}
	once          sync.Once
	dead          atomic.Bool // let go with errKilled: nothing follows the point
}

var errKilled = errors.New("the daemon was killed here")

// evidenceCluster is the three-daemon cluster with a producer on every node.
type evidenceCluster struct {
	*snapshotCluster
	data    []byte // of the baseline's file
	bounded int    // instances of daemon 0's own stream, 0: many
	reserve bool   // daemon 0's own stream keeps retention's reserve
	// patience is how long submit waits for a reply.
	patience time.Duration

	mu      sync.Mutex // guards the fields below
	plans   map[record.UUID]normalnode.Planning
	replies map[record.UUID]record.RequestReply
	copies  map[record.OriginStream]*segment.OriginSource // on A
	halt    *stop
}

func newEvidenceCluster(t *testing.T, bounded int, edits ...func(*serveOptions)) *evidenceCluster {
	t.Helper()
	return newRoomCluster(t, bounded, false, edits...)
}

func newRoomCluster(t *testing.T, bounded int, reserve bool, edits ...func(*serveOptions)) *evidenceCluster {
	t.Helper()
	e := preparedRoomCluster(t, bounded, reserve, edits...)
	e.begin(nil)
	e.awaitAdmission(0)
	return e
}

// preparedRoomCluster is newRoomCluster before its daemons start.
func preparedRoomCluster(t *testing.T, bounded int, reserve bool, edits ...func(*serveOptions)) *evidenceCluster {
	t.Helper()
	e := &evidenceCluster{snapshotCluster: &snapshotCluster{serveCluster: newServeCluster(t)}, data: make([]byte, 5000), bounded: bounded, reserve: reserve,
		plans: map[record.UUID]normalnode.Planning{}, replies: map[record.UUID]record.RequestReply{}, copies: map[record.OriginStream]*segment.OriginSource{}}
	e.published, e.patience = true, 20*time.Second
	if _, err := rand.Read(e.data); err != nil {
		t.Fatal(err)
	}
	e.edit = func(o *serveOptions) {
		o.assemble = e.assemble
		for _, edit := range edits {
			edit(o)
		}
	}
	return e
}

// awaitAdmission waits until A grants. Three daemons can be READY before each has said to A that
// its disk holds no earlier data, and until then A refuses every write as Unavailable. They say it with
// all_origin_snapshot_checkpoints or all_origin_snapshot_holder, and A takes it only from a node that
// looked as A itself does. Where the first key is not the same on all, or neither is set, there is nothing to wait for.
func (e *evidenceCluster) awaitAdmission(a int) {
	e.t.Helper()
	says := !slices.ContainsFunc(e.configs[:], func(c Config) bool {
		return c.AllOriginSnapshotCheckpoints != e.configs[a].AllOriginSnapshotCheckpoints ||
			!c.AllOriginSnapshotCheckpoints && c.AllOriginSnapshotHolder == ""
	})
	e.await("admission", func() bool {
		r := e.serves[a].node.Replication()
		return e.allReady() && len(r.SnapshotHolds()) == 0 && (!says || r.FirstWriteWait() == nil)
	})
}

func (e *evidenceCluster) assemble(c Config, journal *vfs.OS, r *normalnode.ReplicationConfig) {
	j := evidenceJournals{SegmentJournals: normalnode.SegmentJournals{Backend: journal}}
	if c.NodeID == e.configs[0].NodeID {
		j.bounded, j.reserve = e.bounded, e.reserve
	}
	r.Roles.Journals, r.Roles.Committed, r.Roles.Trust = j, fileBaseline{e.data}, everyPhase{}
	r.Carrier = &normalnode.CarrierOptions{Planner: e.plan, Observe: e.observe}
	r.Promises = &normalnode.PromiseOptions{Generation: uuidN(11), Grants: noGrants{}}
	r.Checkpoints = &normalnode.CheckpointOptions{Backend: haltingDisk{journal, e}, Interval: time.Hour, // only a barrier captures
		Space:   func(context.Context) (vfs.Space, error) { return vfs.Space{Total: 1 << 40, Free: 1 << 40}, nil }, // not the machine's own disk
		Streams: e.streams,
		Promise: func(ctx context.Context, _ record.NormalAuthority) (*record.NormalRef, error) {
			return nil, e.at(ctx, pointPromise)
		}}
}

func (e *evidenceCluster) plan(_ context.Context, c record.NormalControl) (normalnode.Planning, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	p, ok := e.plans[c.Payload.(record.Request).Operation]
	if !ok {
		return p, errors.New("a REQUEST that no test sent")
	}
	return p, nil
}

// observe keeps what A answered to a refused request.
func (e *evidenceCluster) observe(c record.NormalControl) {
	if r, ok := c.Payload.(record.RequestReply); ok {
		e.mu.Lock()
		defer e.mu.Unlock()
		e.replies[r.Operation] = r
	}
}

func (e *evidenceCluster) streams(ctx context.Context, a record.NormalAuthority) (out []normalnode.CheckpointStream, err error) {
	if err := e.at(ctx, pointStreams); err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for stream, src := range e.copies {
		if stream.Epoch == a.Volumes[0].Epoch && stream.Origin != a.Sequencer.Node {
			out = append(out, normalnode.CheckpointStream{Stream: stream, Source: src})
		}
	}
	return out, nil
}

// at is where a capture waits if a test stopped it there.
func (e *evidenceCluster) at(ctx context.Context, point string) error {
	e.mu.Lock()
	s := e.halt
	e.mu.Unlock()
	if s == nil || s.point != point {
		return nil
	}
	s.once.Do(func() { close(s.reached) })
	select {
	case <-s.free:
		if s.dead.Load() {
			return errKilled
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (e *evidenceCluster) stopAt(point string) *stop {
	s := &stop{point: point, reached: make(chan struct{}), free: make(chan struct{})}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.halt = s
	return s
}

func (e *evidenceCluster) wait(s *stop) {
	e.t.Helper()
	e.await(s.point, func() bool {
		select {
		case <-s.reached:
			return true
		default:
			return false
		}
	})
}

// goOn lets the stopped capture and all later ones go.
func (e *evidenceCluster) goOn(s *stop) {
	e.mu.Lock()
	e.halt = nil
	e.mu.Unlock()
	close(s.free)
}

// haltingDisk is the producer's disk with two points at its pointer.
type haltingDisk struct {
	*vfs.OS
	e *evidenceCluster
}

func (d haltingDisk) Rename(ctx context.Context, from, to string) error {
	_, err := os.Stat(filepath.Join(d.e.configs[0].ControlDir, "normal-journal", to))
	if filepath.Base(to) != "CURRENT" || err != nil { // or the empty one of a new store
		return d.OS.Rename(ctx, from, to)
	}
	if err := d.e.at(ctx, pointPointer); err != nil {
		return err
	}
	if err := d.OS.Rename(ctx, from, to); err != nil {
		return err
	}
	return d.e.at(ctx, pointPublished)
}

func (e *evidenceCluster) streamOf(m int) record.OriginStream {
	v := e.auth.Volumes[0]
	return record.OriginStream{Cluster: e.auth.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch,
		Origin: e.serves[m].node.Identity().Node, Journal: e.serves[m].roles.Journal}
}

func (e *evidenceCluster) frames(backend segment.Backend, stream record.OriginStream) [][]byte {
	e.t.Helper()
	local, err := segment.ReadOriginLocal(e.t.Context(), backend, stream, evidenceLimits)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil || local.Torn != nil {
		e.t.Fatalf("stream of %s: torn %v, %v", stream.Origin, local.Torn, err)
	}
	return local.Frames
}

// deliver brings a's copies of the other streams up to their origins, all but
// the last short frames of each: gb5's part.
func (e *evidenceCluster) deliver(a, short int) {
	t := e.t
	t.Helper()
	for m := range e.serves {
		if m == a {
			continue
		}
		stream := e.streamOf(m)
		frames := e.frames(e.serves[m].journal, stream)
		e.mu.Lock()
		dst := e.copies[stream]
		if dst == nil {
			var err error
			if dst, err = openRolling(t.Context(), normalnode.SegmentJournals{Backend: e.serves[a].journal}, stream, evidenceLimits); err != nil {
				t.Fatal(err)
			}
			e.copies[stream] = dst
		}
		e.mu.Unlock()
		have, err := countFrames(t.Context(), dst)
		if err != nil {
			t.Fatal(err)
		}
		for i := int(have); i < len(frames)-short; i++ {
			if _, err := dst.Append(t.Context(), frames[i]); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// submit sends one mutation through the real origin of daemon m and waits for
// its reply.
func (e *evidenceCluster) submit(a, m int, name string, command fsapi.Command, intent func(id fsapi.ObjectID) record.Intent) error {
	t := e.t
	t.Helper()
	o, err := e.serves[m].node.Replication().Origin()
	if err != nil {
		return err
	}
	operation, err := freshID()
	if err != nil {
		return err
	}
	allocation, err := freshID()
	if err != nil {
		return err
	}
	id := fsapi.ObjectID{Home: uuidN(7), Allocation: allocation}
	command.Mount = uuidN(7)
	planned := normalnode.Planning{Command: command}
	if !command.Object.Valid() { // only a new object takes an allocation
		planned.Allocation = id
	}
	e.mu.Lock()
	e.plans[operation] = planned
	e.mu.Unlock()
	if _, err := o.Submit(t.Context(), record.Request{Operation: operation, Origin: e.streamOf(m),
		Document: record.RequestDocument{Class: 2, Internal: &record.InternalRequest{Version: 1, NamespaceVolume: uuidN(7), View: e.serves[a].roles.PermissionView, Intent: intent(id),
			ID: record.RequestID{Session: fsapi.SessionID{Principal: fsapi.Principal{Realm: uuidN(0x95), Subject: "test"}, Anchor: uuidN(7), Nonce: operation}, Number: 1}}}}); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(t.Context(), e.patience)
	defer cancel()
	st, err := o.Wait(ctx, operation)
	if err != nil || st.State != origin.Replied || st.NoEffect {
		e.mu.Lock()
		reply := e.replies[operation]
		e.mu.Unlock()
		return fmt.Errorf("%s was not applied: %+v %w; A replied %+v; the carriers: A %v, origin %v", name, st, err, reply, e.serves[a].node.Carrier().LastError(), e.serves[m].node.Carrier().LastError())
	}
	return nil
}

// link makes a symbolic link through daemon m; its text is the test's data.
func (e *evidenceCluster) link(a, m int, name, text string) error {
	e.t.Helper()
	return e.submit(a, m, name, fsapi.Command{Operation: fsapi.SymlinkOp, Parent: evidenceRoot, Name: name, Data: []byte(text)}, func(id fsapi.ObjectID) record.Intent {
		return record.Intent{Kind: 3, Arguments: record.Symlink{Parent: evidenceRoot, Name: name, Object: id, Text: []byte(text)}}
	})
}

func (e *evidenceCluster) truncate(a, m int, size int64) error {
	e.t.Helper()
	return e.submit(a, m, "truncate", fsapi.Command{Operation: fsapi.Truncate, Object: evidenceFile, Size: size}, func(fsapi.ObjectID) record.Intent {
		return record.Intent{Kind: 9, Arguments: record.Truncate{Object: evidenceFile, Size: uint64(size)}}
	})
}

// write is the data most tests need: a mutation from B and one from C, with
// their frames on A.
func (e *evidenceCluster) write() {
	e.t.Helper()
	e.mutate()
	e.deliver(0, 0)
}

func (e *evidenceCluster) mutate() {
	e.t.Helper()
	if err := errors.Join(e.link(0, 1, "from-b", "written by B"), e.truncate(0, 2, 3000)); err != nil {
		e.t.Fatalf("%v\n%s\n%s\n%s", err, e.logs[0], e.logs[1], e.logs[2])
	}
}

// evidenceSet is what the snapshot tool has of one set.
type evidenceSet struct {
	e       *evidenceCluster
	id      record.UUID
	auth    record.NormalAuthority // the pair that captured it
	dir     string
	entries map[string]*snapshot.StorageEntry // by dataset, those with a snapshot
	streams []record.OriginStream
	// predecessor of the set's checkpoint
	predecessor *record.ClosureCheckpoint
	book        func(m int) []barrier.Entry // of daemon m; nil: of the daemon in this process
	signer      ed25519.PrivateKey          // of the manifest; nil: a new one
}

func (e *evidenceCluster) set(id byte) *evidenceSet {
	s := &evidenceSet{e: e, id: uuidN(id), auth: e.auth, dir: e.t.TempDir(), entries: map[string]*snapshot.StorageEntry{}}
	for m := range e.serves {
		s.streams = append(s.streams, e.streamOf(m))
	}
	return s
}

// daemonOf is the daemon of an allowlist entry's node.
func (e *evidenceCluster) daemonOf(node string) int {
	return slices.IndexFunc(e.configs[:], func(c Config) bool { return c.NodeID == node })
}

func entryDir(x admin.SnapshotAllowlistEntry) string { return x.Node + "-" + x.Role }

// roleDir is the directory that a daemon keeps a role's data in.
func roleDir(c Config, role string) string {
	return map[string]string{"control": c.ControlDir, "journal": filepath.Join(c.ControlDir, "normal-journal"), "data": c.VolumeDir}[role]
}

// take snapshots one dataset, as the hold tool does under HELD, and returns its
// hold-ack.
func (s *evidenceSet) take(x admin.SnapshotAllowlistEntry) []byte {
	t := s.e.t
	t.Helper()
	c := s.e.configs[s.e.daemonOf(x.Node)]
	size := copyTree(t, roleDir(c, x.Role), filepath.Join(s.dir, entryDir(x)), x.Role == "control")
	tag := s.e.allow.HoldPrefix + s.id.String()
	guid, _ := strconv.Atoi(x.DatasetGUID)
	entry := &snapshot.StorageEntry{Node: x.Node, Host: x.Host, Role: x.Role, Volume: x.Volume, Dataset: x.Dataset, DatasetGUID: x.DatasetGUID, Snapshot: x.Dataset + "@" + tag,
		SnapshotGUID: strconv.Itoa(guid + 1000), CreateTXG: "6", HoldTag: tag, Children: []snapshot.StorageChild{}, EncryptionRoot: x.EncryptionRoot, KeyID: x.KeyID,
		ReferencedBytes: strconv.FormatInt(size, 10), WrittenBytes: strconv.FormatInt(size, 10)}
	s.entries[x.Dataset] = entry
	d, err := snapshot.StorageEntryDigest(*entry)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := admin.EncodeSnapshotHoldAck(admin.SnapshotHoldAckDoc{Schema: admin.SnapshotHoldAckSchema, Set: s.id.String(), Node: x.Node, Dataset: x.Dataset, DatasetGUID: x.DatasetGUID,
		Snapshot: entry.Snapshot, SnapshotGUID: entry.SnapshotGUID, CreateTXG: entry.CreateTXG, HoldTag: tag, Holder: testHolder, Children: []admin.SnapshotAckChild{}, EntrySHA256: hex.EncodeToString(d[:])})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func (s *evidenceSet) ack(x admin.SnapshotAllowlistEntry) error {
	s.e.t.Helper()
	raw := s.take(x)
	_, err := retried(s.e.t, func() (admin.SnapshotReply, error) {
		return s.e.call(s.e.leads, admin.SnapshotRequest{Operation: admin.OpSnapshotHoldAck, Ack: raw})
	})
	return err
}

// captured runs the whole barrier of s with A = daemon 0.
func (s *evidenceSet) captured() {
	t := s.e.t
	t.Helper()
	if proofRace && s.e.configs[s.e.leads].AllOriginTransactions {
		for n := byte(1); !s.e.inTime(s.id, s.e.auth); n++ {
			if n > 8 {
				t.Fatalf("no set is in time\n%s", s.e.logs[s.e.leads])
			}
			t.Logf("set %s was late", s.id)
			s.id[14] = n
		}
	} else {
		s.e.hold(s.id, s.e.auth)
	}
	for _, x := range s.e.allow.Entries {
		if err := s.ack(x); err != nil {
			t.Fatal(err)
		}
	}
	if st := s.e.awaitPhase(s.id, "RELEASED"); *st.Outcome != "CAPTURED" || !st.Pinned {
		t.Fatalf("%+v", st)
	}
}

// copyTree copies the regular files of src, if it exists, and returns their
// size. For a control directory it leaves out the journal, a dataset of its own.
func copyTree(t *testing.T, src, dst string, control bool) (size int64) {
	t.Helper()
	if err := os.MkdirAll(dst, 0o700); err != nil {
		t.Fatal(err)
	}
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if p == src && errors.Is(err, fs.ErrNotExist) {
			return filepath.SkipAll // no volume directory: the serve path has none
		}
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		if d.IsDir() {
			if control && rel == "normal-journal" {
				return filepath.SkipDir
			}
			return os.MkdirAll(filepath.Join(dst, rel), 0o700)
		}
		if !d.Type().IsRegular() {
			return nil // a socket
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		size += int64(len(raw))
		return os.WriteFile(filepath.Join(dst, rel), raw, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
	return size
}

// readTree is every regular file below dir.
func readTree(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		out[p], err = os.ReadFile(p)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// journals are the bytes of every daemon's journal and checkpoints. kept fails
// if a later state lacks a file, or changed one that is not the pointer.
func (e *evidenceCluster) journals() map[string][]byte {
	e.t.Helper()
	out := map[string][]byte{}
	for _, c := range e.configs {
		for name, raw := range readTree(e.t, filepath.Join(c.ControlDir, "normal-journal")) {
			if !strings.HasPrefix(filepath.Base(name), "tmp-") { // a spool file of a write in flight
				out[name] = raw
			}
		}
	}
	return out
}

func (e *evidenceCluster) kept(before map[string][]byte) {
	e.t.Helper()
	after := e.journals()
	for name, raw := range before {
		if got, ok := after[name]; !ok || !bytes.Equal(got, raw) && filepath.Base(name) != "CURRENT" {
			e.t.Fatalf("%s: there %v, or changed", name, ok)
		}
	}
}

// evidenceRecords are the kind 24 and 25 records of a set.
type evidenceRecords struct {
	cut, released       snapshot.Barrier
	cutRef, releasedRef record.NormalRef
	acks                []snapshot.HoldAck
}

func (s *evidenceSet) bookOf(m int) []barrier.Entry {
	s.e.t.Helper()
	if s.book != nil {
		return s.book(m)
	}
	entries, err := s.e.serves[m].snapshot.book.Entries(s.e.t.Context())
	if err != nil {
		s.e.t.Fatal(err)
	}
	return entries
}

// records reads them from the book of daemon m.
func (s *evidenceSet) records(m int) (r evidenceRecords) {
	t := s.e.t
	t.Helper()
	for _, x := range s.bookOf(m) {
		switch x.Kind {
		case snapshot.BarrierKind:
			b, err := snapshot.DecodeBarrier(x.Body)
			if err != nil {
				t.Fatal(err)
			}
			if b.Set == s.id && b.Phase == snapshot.PhaseCut {
				r.cut, r.cutRef = b, x.Ref
			}
			if b.Set == s.id && b.Phase == snapshot.PhaseReleased {
				r.released, r.releasedRef = b, x.Ref
			}
		case snapshot.HoldAckKind:
			a, err := snapshot.DecodeHoldAck(x.Body)
			if err != nil {
				t.Fatal(err)
			}
			if a.Set == s.id {
				r.acks = append(r.acks, a)
			}
		}
	}
	return r
}

// restored receives the set's snapshots into new directories and validates the
// whole closure, as after the loss of all nodes. The manifest claims what the
// records of daemon m say; its signer is a key of this test.
func (s *evidenceSet) restored(m int) (string, restore.Result, error) {
	s.e.t.Helper()
	target, in, err := s.received(m)
	if err != nil {
		return target, restore.Result{}, err
	}
	out, err := restore.Validate(s.e.t.Context(), in)
	return target, out, err
}

// received is what restored validates.
func (s *evidenceSet) received(m int) (string, restore.Input, error) {
	t := s.e.t
	t.Helper()
	r, target := s.records(m), t.TempDir()
	if r.releasedRef == (record.NormalRef{}) { // the best an incomplete set can claim, properly sealed
		r.released, r.releasedRef = r.cut, r.cutRef
	}
	allow, err := admin.EncodeSnapshotAllowlist(s.e.allow)
	if err != nil {
		t.Fatal(err)
	}
	run, _ := fsapi.ParseUUID(s.e.allow.Run)
	in := restore.Input{Run: run, Cluster: s.auth.Cluster, Closure: s.auth.Closure, Allowlist: allow, CutRef: r.cutRef, ReleasedRef: r.releasedRef, Cut: r.cut, Released: r.released, Acks: r.acks,
		CheckpointInputs: closure.Inputs{Authority: s.auth, Required: s.streams, Predecessor: s.predecessor}, Coordination: []byte("disposable coordination export"),
		Journals: map[record.UUID]segment.Backend{}, Limits: evidenceLimits}
	var stored []snapshot.StorageEntry
	for _, x := range s.e.allow.Entries {
		got := s.entries[x.Dataset]
		if got == nil {
			continue
		}
		stored = append(stored, *got)
		node, _ := fsapi.ParseUUID(x.Node)
		dst := filepath.Join(target, entryDir(x))
		copyTree(t, filepath.Join(s.dir, entryDir(x)), dst, false)
		dataset, _ := strconv.ParseUint(got.DatasetGUID, 10, 64)
		guid, _ := strconv.ParseUint(got.SnapshotGUID, 10, 64)
		in.Components = append(in.Components, restore.Component{Node: node, Dataset: x.Dataset, Target: dst, DatasetGUID: dataset, SnapshotGUID: guid})
		if x.Role == "journal" {
			in.Journals[node] = openRoot(t, dst)
		}
	}
	for _, c := range s.e.configs {
		node, _ := fsapi.ParseUUID(c.NodeID)
		in.Nodes = append(in.Nodes, restore.Node{ID: node, Live: []string{c.ControlDir, c.VolumeDir}})
	}
	s.seal(&in, stored)
	if on, _ := s.auth.Runs(); r.cut.Checkpoint != nil && !on { // with transactions it is a start, which no journal has
		c, err := s.checkpoint(target, *r.cut.Checkpoint)
		if err != nil {
			return target, in, err
		}
		in.Checkpoint = c.Object
	}
	return target, in, nil
}

func openRoot(t *testing.T, dir string) *vfs.OS {
	t.Helper()
	d, err := vfs.NewOS(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

// seal writes the manifest, its seal and the inventory of a set that arrived.
func (s *evidenceSet) seal(in *restore.Input, stored []snapshot.StorageEntry) {
	t := s.e.t
	t.Helper()
	hash := func(b []byte) string { d := sha256.Sum256(b); return hex.EncodeToString(d[:]) }
	key, err := s.signer, error(nil)
	if key == nil {
		if _, key, err = ed25519.GenerateKey(rand.Reader); err != nil {
			t.Fatal(err)
		}
	}
	pub := key.Public().(ed25519.PublicKey)
	m := snapshot.RecoverySet{Schema: snapshot.RecoverySetSchema, Set: s.id.String(), AllowlistSHA256: hash(in.Allowlist), PlanSHA256: s.e.allow.PlanSHA256, Storage: stored, Sections: map[string]json.RawMessage{},
		Coordination: snapshot.Coordination{Revision: "1", Format: "test/1", SHA256: hash(in.Coordination), Length: strconv.Itoa(len(in.Coordination))}}
	for _, name := range snapshot.ManifestSections {
		m.Sections[name] = json.RawMessage(`{}`)
	}
	if in.Cut.Checkpoint == nil || in.ReleasedRef == (record.NormalRef{}) {
		return // no manifest can name what the set does not have
	}
	m.CheckpointSHA256 = hex.EncodeToString(in.Cut.Checkpoint[:])
	if m.Cuts, err = snapshot.ManifestCuts(in.Cut.Cuts); err != nil {
		t.Fatal(err)
	}
	if m.Barrier, err = snapshot.ManifestBarrier(in.ReleasedRef); err != nil {
		t.Fatal(err)
	}
	if in.Manifest, err = snapshot.EncodeRecoverySet(m); err != nil {
		t.Fatal(err)
	}
	d := sha256.Sum256(in.Manifest)
	if in.Seal, err = snapshot.EncodeSeal(snapshot.Seal{Schema: snapshot.SealSchema, SetSHA256: hex.EncodeToString(d[:]), Signer: snapshot.SignerFingerprint(pub), Algorithm: "ed25519",
		Signature: hex.EncodeToString(ed25519.Sign(key, d[:]))}); err != nil {
		t.Fatal(err)
	}
	in.Signer = pub
	components := []string{m.Coordination.SHA256}
	for _, x := range stored {
		d, err := snapshot.StorageEntryDigest(x)
		if err != nil {
			t.Fatal(err)
		}
		components = append(components, hex.EncodeToString(d[:]))
	}
	var prev *string
	for i, c := range components {
		raw, err := snapshot.EncodeInventoryRecord(snapshot.InventoryRecord{Schema: snapshot.InventorySchema, Sequence: strconv.Itoa(i + 1), PreviousSHA256: prev, Set: m.Set, Component: c,
			State: "RECEIVED_VERIFIED", Destination: "test-offhost", StreamSHA256: c, Length: "1", Time: "2026-12-23T00:00:00Z"})
		if err != nil {
			t.Fatal(err)
		}
		h := hash(raw)
		prev, in.Inventory = &h, append(in.Inventory, raw)
	}
}

// journalOfA is the journal of the set's sequencer below target.
func (s *evidenceSet) journalOfA(target string) string {
	return filepath.Join(target, s.auth.Sequencer.Node.String()+"-journal")
}

// checkpoint opens the received closure store, whose pointer must name d.
func (s *evidenceSet) checkpoint(target string, d record.Hash) (closurestore.Checkpoint, error) {
	t := s.e.t
	t.Helper()
	store, err := closurestore.Open(t.Context(), openRoot(t, s.journalOfA(target)), s.auth.Cluster, s.auth.Closure)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	}()
	c, ok, err := store.Current()
	if err != nil || !ok || c.Digest != d {
		return c, fmt.Errorf("the received pointer is at %x (%v, %v), the CUT at %x", c.Digest, ok, err, d)
	}
	return c, nil
}

// compare holds a restored set against the live nodes, byte for byte: the
// journals and checkpoints that A had, every stream up to its cut, and the
// volume that the checkpoint opens as, which must hold exactly names.
func (s *evidenceSet) compare(target string, names map[string]string, size int) record.ClosureCheckpoint {
	t, e := s.e.t, s.e
	t.Helper()
	a := e.daemonOf(s.auth.Sequencer.Node.String())
	live, dir := filepath.Join(e.configs[a].ControlDir, "normal-journal"), s.journalOfA(target)
	got := readTree(t, filepath.Join(dir, closurestore.Root))
	if len(got) < 4 { // pointer, manifest, baseline and at least one archive
		t.Fatalf("%d checkpoint files were restored", len(got))
	}
	for name, raw := range got {
		rel, _ := filepath.Rel(dir, name)
		want, err := os.ReadFile(filepath.Join(live, rel))
		if err != nil || !bytes.Equal(raw, want) {
			t.Fatalf("%s differs from A's: %v", rel, err)
		}
	}
	cut := *s.records(a).cut.Checkpoint
	c, err := s.checkpoint(target, cut)
	if err != nil {
		t.Fatal(err)
	}
	m := c.Manifest
	if len(m.Sources) != 3 {
		t.Fatalf("%d sources", len(m.Sources))
	}
	for i, stream := range s.streams {
		at := slices.IndexFunc(m.Sources, func(c record.SourceCut) bool { return c.Stream == stream })
		if at < 0 {
			t.Fatalf("the checkpoint lacks the stream of daemon %d", i)
		}
		through := int(m.Sources[at].Through)
		restored, origin := e.frames(openRoot(t, dir), stream), e.frames(openRoot(t, filepath.Join(e.configs[i].ControlDir, "normal-journal")), stream)
		if len(restored) < through || len(origin) < through || through == 0 && i != 0 && len(origin) != 0 {
			t.Fatalf("stream %d: %d frames restored, %d at the origin, cut %d", i, len(restored), len(origin), through)
		}
		for n := range through {
			if !bytes.Equal(restored[n], origin[n]) {
				t.Fatalf("frame %d of stream %d differs", n+1, i)
			}
		}
	}
	s.compareVolume(dir, m, names, size)
	return m
}

func (s *evidenceSet) compareVolume(dir string, m record.ClosureCheckpoint, names map[string]string, size int) {
	t := s.e.t
	t.Helper()
	store, err := closurestore.Open(t.Context(), openRoot(t, dir), s.auth.Cluster, s.auth.Closure)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := store.Get(t.Context(), m.Baseline)
	for _, stream := range s.streams {
		archived := uint64(0)
		for _, a := range m.Archive {
			if a.Stream == stream {
				archived = max(archived, a.Last)
			}
		}
		if err == nil && archived > 0 {
			err = store.VerifyArchive(t.Context(), stream, 1, archived)
		}
	}
	if err = errors.Join(err, store.Close()); err != nil {
		t.Fatal(err)
	}
	s.compareBaseline(m, raw, names, size)
}

// compareBaseline rebuilds a fresh view from the exact published bytes.
func (s *evidenceSet) compareBaseline(m record.ClosureCheckpoint, raw []byte, names map[string]string, size int) {
	t := s.e.t
	t.Helper()
	b, err := baseline.Decode(m, raw)
	if err != nil {
		t.Fatal(err)
	}
	first, _, err := fileBaseline{s.e.data}.BaselineFor(t.Context(), s.auth)
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := serveRoles(nil) // for a budget like the daemon's
	if err != nil {
		t.Fatal(err)
	}
	view, err := b.Restore(t.Context(), logicalview.Config{Authority: s.auth, Baseline: []storage.Snapshot{first}, Budget: fresh.Budget, Verifier: everyPhase{}, Limits: serveViewLimits}, nil)
	if err != nil {
		t.Fatal(err)
	}
	state, err := view.CheckpointState(t.Context(), m.Cut)
	if err != nil {
		t.Fatal(err)
	}
	again, err := baseline.New(s.auth, state)
	if err != nil {
		t.Fatal(err)
	}
	encoded, _, err := again.Encode()
	if err != nil || !bytes.Equal(encoded, raw) {
		t.Fatalf("the opened view is not the artifact: %v", err)
	}
	s.compareContents(state.Versions[0].Images[0], names, size)
}

func (s *evidenceSet) compareContents(image storage.Snapshot, names map[string]string, size int) {
	t := s.e.t
	t.Helper()
	texts := map[string]string{}
	for _, x := range image.Image.Entries {
		for _, o := range image.Image.Objects {
			if x.Target != nil && *x.Target == o.Descriptor.Object && o.Descriptor.Kind == fsapi.Symlink {
				texts[x.Name] = string(o.Text)
			}
		}
	}
	for name, text := range names {
		if texts[name] != text {
			t.Fatalf("%s holds %q, not %q", name, texts[name], text)
		}
	}
	if len(texts) != len(names) || len(image.Image.Entries) != len(names)+1 {
		t.Fatalf("names %v, want %v and the file", texts, names)
	}
	if len(image.Data) != 1 || !bytes.Equal(image.Data[0], s.e.data[:size]) {
		t.Fatalf("the file's bytes differ, or not %d of them", size)
	}
}

// 9b5, the whole way: writes from B and C, a barrier with the real producer, the
// snapshots of all nine datasets, and a restore of the whole closure that is
// compared byte for byte. What was written after the cut is not in it, and a
// second set continues the first one's checkpoint.
func TestSnapshotEvidenceEndToEnd(t *testing.T) {
	e := newEvidenceCluster(t, 0)
	names := map[string]string{"from-b": "written by B"}
	e.write()
	first := e.set(0x51)
	before := e.journals()
	first.captured()
	e.kept(before)
	target, out, err := first.restored(0)
	if err != nil || out.Route != restore.RouteRollback || len(out.Nodes) != 3 {
		t.Fatalf("%+v %v", out, err)
	}
	m := first.compare(target, names, 3000)

	e.awaitAdmission(0)
	if err := errors.Join(e.link(0, 2, "from-c", "after the first cut"), e.truncate(0, 1, 100)); err != nil {
		t.Fatal(err)
	}
	target, _, err = first.restored(0)
	if err != nil {
		t.Fatal(err)
	}
	first.compareVolume(first.journalOfA(target), m, names, 3000) // unchanged by later writes

	e.deliver(0, 0)
	second := e.set(0x52)
	second.predecessor = &m
	second.captured()
	if target, _, err = second.restored(0); err != nil {
		t.Fatal(err)
	}
	names["from-c"] = "after the first cut"
	next := second.compare(target, names, 100)
	if next.Cut.Slot.Serial <= m.Cut.Slot.Serial {
		t.Fatalf("the second cut is at %d, the first at %d", next.Cut.Slot.Serial, m.Cut.Slot.Serial)
	}
	e.kept(before)
}
