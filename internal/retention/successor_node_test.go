package retention_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The nodes of the successor simulation (successor_sim_test.go): each has a
// simulated disk that loses everything unsynced, a real own stream, a real
// receiver and a real closure store.

const (
	simFrames = 8  // per instance
	simSealed = 16 // two sealed instances: what a trim may take
	simWrites = 18 // frames of the target stream
)

var (
	simLimit = segment.OriginLimits{Instance: segment.Limits{Segments: simFrames, Bytes: 64 << 10}, Instances: 64}
	simNames = []string{"A", "B", "C"}
)

func simID(b byte) record.UUID { return record.UUID{0: b, 15: b} }

func simStream(node, journal record.UUID) record.OriginStream {
	return record.OriginStream{Cluster: simID(1), Volume: simID(2), Generation: simID(3), Configuration: simID(4), Epoch: 1, Origin: node, Journal: journal}
}

type simNode struct {
	name      string
	launch    record.Launch
	stream    record.OriginStream
	disk      *vfs.Simulator
	b         segment.Backend // disk, or C's stepping disk
	own       *segment.OriginSource
	rcv       *receiver.Receiver
	store     *closurestore.Store
	clock     time.Time
	authority int
	// member: it has its old copies and archives, so it counts as a replica.
	member bool
	// resynced: its archive came from another node after its disk was replaced.
	resynced bool
	granted  map[record.OriginStream]uint64 // what A let others release; memory only
	need     *simNeed
}

// simNeed is what a successor's work rests on after it began: the frames below
// from come from the node's own archive, those from from on out of C's stream.
type simNeed struct{ from uint64 }

func newSimNode(i int, wrap func(segment.Backend) segment.Backend) (*simNode, error) {
	id := simID(byte(10 + i))
	n := &simNode{name: simNames[i], launch: record.Launch{Node: id, Incarnation: simID(byte(30 + i))}, stream: simStream(id, simID(byte(20+i))), clock: time.Unix(1000, 0), member: true}
	return n, n.newDisk(wrap)
}

func (n *simNode) newDisk(wrap func(segment.Backend) segment.Backend) error {
	disk, err := vfs.NewSimulator(vfs.Config{DataLoss: vfs.Lose, NamespaceLoss: vfs.Lose})
	if err != nil {
		return err
	}
	n.disk, n.b, n.store = disk, disk, nil
	if wrap != nil {
		n.b = wrap(disk)
	}
	for _, dir := range []string{segment.OriginDirectory(n.stream), simIntents} {
		if err := simMkdir(disk, dir); err != nil {
			return err
		}
	}
	return n.open()
}

func simMkdir(b segment.Backend, dir string) error {
	cur := "."
	for part := range strings.SplitSeq(dir, "/") {
		next := path.Join(cur, part)
		if err := b.Mkdir(context.Background(), next, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		if err := b.SyncDir(context.Background(), cur); err != nil {
			return err
		}
		cur = next
	}
	return nil
}

func (n *simNode) open() error {
	ctx := context.Background()
	var err error
	if n.own, err = segment.OpenRollingOriginSource(ctx, n.b, n.stream, simLimit); err != nil {
		return err
	}
	nodes := []record.UUID{simID(10), simID(11), simID(12)}
	a := record.NormalAuthority{Cluster: simID(1), Admitted: nodes, Volumes: []record.NormalVolume{{Volume: simID(2), Generation: simID(3), Configuration: simID(4), Epoch: 1, Replicas: nodes}}}
	n.rcv, err = receiver.Open(ctx, receiver.Config{Backend: n.b, Self: n.launch, Authority: a, Volume: simID(2), Own: n.own, OwnStream: n.stream,
		OwnLimits: simLimit, CopyLimits: simLimit, Interval: time.Second, Now: func() time.Time { n.clock = n.clock.Add(time.Hour); return n.clock }})
	if err != nil {
		return err
	}
	n.store, err = closurestore.Open(ctx, n.disk, simID(1), simID(9))
	return err
}

// restart is a new lifetime. Without power the disk forgets what was not synced.
func (n *simNode) restart(powerCut bool) error {
	if err := n.store.Close(); err != nil {
		return err
	}
	if powerCut {
		n.disk.Crash()
	}
	n.launch.Incarnation[7]++
	n.granted = nil
	return n.open()
}

// write appends k plain frames to the own stream.
func (n *simNode) write(k int) error {
	for range k {
		seq := uint64(1)
		if in := n.own.Instances(); len(in) > 0 {
			seq = in[len(in)-1].Last + 1
		}
		// The content is that of a segment's open and seal. Nothing here reads it.
		r := record.NormalRecord{Stream: n.stream, Sequence: seq, Operation: simOperation(n.stream, seq), Creator: n.launch, Payload: record.OriginOpen{Segment: simID(70), MaximumBytes: 1024}}
		if seq > 1 {
			r.Payload = record.OriginSeal{Segment: simID(70), First: seq - 1, Last: seq - 1, Bytes: 1, SHA256: record.Hash{1}}
		}
		b, err := record.EncodeNormal(r)
		if err != nil {
			return err
		}
		if _, err := n.own.Append(context.Background(), b); err != nil {
			return err
		}
	}
	return nil
}

func simOperation(s record.OriginStream, seq uint64) record.UUID {
	h := sha256.Sum256(binary.BigEndian.AppendUint64(slices.Clone(s.Origin[:]), seq))
	return record.UUID(h[:16])
}

type simFrame struct {
	ref record.NormalRef
	raw []byte
}

// simRead returns every frame that src still holds.
func simRead(src *segment.OriginSource) (out []simFrame, err error) {
	cur, err := src.Cursor(context.Background(), nil)
	if err != nil {
		return nil, err
	}
	for {
		b, ref, err := cur.Next(context.Background())
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		out = append(out, simFrame{ref, b})
	}
}

// take ingests what the copy of from's own stream lacks, and returns what this
// node then confirms: the end of its durable checkpoint.
func (n *simNode) take(from *simNode) (uint64, error) {
	frames, err := simRead(from.own)
	if err != nil {
		return 0, err
	}
	have := n.rcv.Status(from.stream).Through
	for _, f := range frames {
		if f.ref.Sequence <= have {
			continue
		}
		rep, err := n.rcv.Ingest(context.Background(), from.launch.Node, f.raw)
		if err == nil && rep.Action == receiver.Hole {
			break // an empty copy of a trimmed stream takes nothing and confirms nothing
		}
		if err != nil || rep.Action != receiver.Appended {
			return 0, fmt.Errorf("%s takes frame %d of %s: %+v, %w", n.name, f.ref.Sequence, from.name, rep, err)
		}
	}
	return n.confirm(from.stream)
}

// confirm writes the due checkpoints. When the small budget is used up, writes
// of the node's own begin the next instance.
func (n *simNode) confirm(s record.OriginStream) (uint64, error) {
	for range 2 * simFrames {
		if err := n.rcv.Flush(context.Background()); err != nil {
			return 0, err
		}
		st := n.rcv.Status(s)
		if !st.Blocked {
			return st.CheckpointThrough, nil
		}
		if err := n.write(1); err != nil {
			return 0, err
		}
	}
	return 0, fmt.Errorf("%s: the checkpoint stays blocked", n.name)
}

// source is this node's own stream or its copy of s.
func (n *simNode) source(s record.OriginStream) (*segment.OriginSource, error) {
	if s == n.stream {
		return n.own, nil
	}
	if _, err := n.confirm(s); err != nil {
		return nil, err
	}
	e, err := n.rcv.CopyEvidence(s)
	return e.Source, err
}

// capture publishes a checkpoint at n whose archive holds every sealed instance
// of streams, up to the last seal.
func (n *simNode) capture(streams ...record.OriginStream) error {
	ctx := context.Background()
	slices.SortFunc(streams, func(a, b record.OriginStream) int { return bytes.Compare(a.Origin[:], b.Origin[:]) })
	var m record.ClosureCheckpoint
	for _, s := range streams {
		src, err := n.source(s)
		if err != nil {
			return err
		}
		refs, err := n.store.Archive(ctx, s, src)
		if err != nil || len(refs) == 0 {
			return fmt.Errorf("archive of %d instances: %w", len(refs), err)
		}
		frames, err := simRead(src)
		if err != nil {
			return err
		}
		end := refs[len(refs)-1].Last
		last := frames[slices.IndexFunc(frames, func(f simFrame) bool { return f.ref.Sequence == end })].ref
		m.Sources = append(m.Sources, record.SourceCut{Stream: s, Anchor: 1, Through: end, Last: &last})
		m.Archive = append(m.Archive, refs...)
	}
	baseline, err := n.store.Put(ctx, []byte("baseline"))
	if err != nil {
		return err
	}
	simManifest(&m, baseline)
	if c, ok, err := n.store.Current(); err != nil {
		return err
	} else if ok {
		m.Predecessor, m.Checkpoint = &c.Digest, simID(201)
	}
	_, err = n.store.Publish(ctx, m, nil)
	return err
}

// simManifest fills in the fields that the encoder wants and no trim reads.
func simManifest(m *record.ClosureCheckpoint, baseline record.ArtifactRef) {
	kind := func(k uint16) record.NormalRef { r := *m.Sources[0].Last; r.Kind = k; return r }
	k := record.SelectedRef{Slot: record.OrderedSlot{Authority: record.Hash{1}, Sequencer: m.Sources[0].Last.Creator, Serial: 1}, Certificate: kind(record.NormalSelectionKind)}
	m.Checkpoint, m.Cluster, m.Closure, m.Authority, m.Cut = simID(200), simID(1), simID(9), record.Hash{1}, k
	m.Volumes = []record.VolumeCut{{Volume: simID(2), Generation: simID(3), Cut: k}}
	m.Slots = []record.SlotMapping{{Serial: 1, Selection: k.Certificate, Grant: kind(record.NormalGrantKind), Fragment: kind(record.NormalFragmentKind), Choice: kind(record.NormalChoiceKind)}}
	m.IssuedThrough, m.Baseline = 1, baseline
}

// fetch copies the current checkpoint of from with every artifact, as the
// distribution and a resync from an archive do.
func (n *simNode) fetch(from *simNode) error {
	ctx := context.Background()
	c, ok, err := from.store.Current()
	if err != nil || !ok {
		return fmt.Errorf("%s has no checkpoint to give: %w", from.name, err)
	}
	refs := []record.ArtifactRef{c.Manifest.Baseline}
	for _, a := range c.Manifest.Archive {
		refs = append(refs, a.Artifact)
	}
	for _, ref := range refs {
		b, err := from.store.Get(ctx, ref)
		if err != nil {
			return err
		}
		if _, err := n.store.Put(ctx, b); err != nil {
			return err
		}
	}
	_, err = n.store.Publish(ctx, c.Manifest, nil)
	return err
}

// archived is the last frame of s that the node's own archive covers.
func (n *simNode) archived(s record.OriginStream) (end uint64) {
	c, _, _ := n.store.Current()
	for _, a := range c.Manifest.Archive {
		if a.Stream == s {
			end = max(end, a.Last)
		}
	}
	return end
}

// stepDisk calls step before everything that changes C's disk, and fails for
// good once C has lost its power.
type stepDisk struct {
	segment.Backend
	step func() error
}

type stepFile struct {
	vfs.File
	d stepDisk
}

func (d stepDisk) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	if flag&os.O_CREATE != 0 {
		if err := d.step(); err != nil {
			return nil, err
		}
	}
	f, err := d.Backend.Open(ctx, name, flag, perm)
	if err != nil {
		return nil, err
	}
	return stepFile{f, d}, nil
}

func (d stepDisk) Rename(ctx context.Context, from, to string) error {
	if err := d.step(); err != nil {
		return err
	}
	return d.Backend.Rename(ctx, from, to)
}

func (d stepDisk) Unlink(ctx context.Context, name string) error {
	if err := d.step(); err != nil {
		return err
	}
	return d.Backend.Unlink(ctx, name)
}

func (d stepDisk) SyncDir(ctx context.Context, name string) error {
	if err := d.step(); err != nil {
		return err
	}
	return d.Backend.SyncDir(ctx, name)
}

func (f stepFile) Stat(ctx context.Context) (vfs.Info, error) { return f.File.(vfs.Statter).Stat(ctx) }

func (f stepFile) WriteAt(ctx context.Context, p []byte, off int64) (int, error) {
	if err := f.d.step(); err != nil {
		return 0, err
	}
	return f.File.WriteAt(ctx, p, off)
}

func (f stepFile) Sync(ctx context.Context) error {
	if err := f.d.step(); err != nil {
		return err
	}
	return f.File.Sync(ctx)
}
