package local

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"sort"
	"sync"

	"git.buetow.org/homelabfs/internal/emergency/registry"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Config is one launch's journal. Disk holds the journal; Control is the
// independent control storage of the protected witness (never the same
// storage as Disk outside tests). Streams lists the emergency histories this
// journal owns, one per volume, with Sequence the first sequence of the
// stream.
type Config struct {
	Minor   uint16
	Launch  em.NodeLaunch
	Disk    Disk
	Control vfs.FS
	Streams []em.Position
}

func (c Config) validate() error {
	if c.Minor != em.Minor20 && c.Minor != em.Minor21 {
		return fmt.Errorf("%w: minor %d", ErrConfig, c.Minor)
	}
	if err := c.Launch.Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrConfig, err)
	}
	if c.Disk == nil || c.Control == nil || len(c.Streams) == 0 {
		return fmt.Errorf("%w: disk, control storage and streams are required", ErrConfig)
	}
	seen := map[em.UUID]bool{}
	for _, p := range c.Streams {
		if p.Volume.IsZero() || p.Generation.IsZero() || p.Configuration.IsZero() || p.Epoch == 0 || p.Sequence == 0 || seen[p.Volume] {
			return fmt.Errorf("%w: stream of volume %x", ErrConfig, p.Volume[:4])
		}
		seen[p.Volume] = true
	}
	return nil
}

// streamID is a stream identity: a Position without its sequence.
type streamID struct {
	Volume, Generation, Configuration em.UUID
	Epoch                             uint64
}

func streamOf(p em.Position) streamID {
	return streamID{Volume: p.Volume, Generation: p.Generation, Configuration: p.Configuration, Epoch: p.Epoch}
}

func (s streamID) at(seq uint64) em.Position {
	return em.Position{Volume: s.Volume, Generation: s.Generation, Configuration: s.Configuration, Epoch: s.Epoch, Sequence: seq}
}

// entry is one stored frame. durable means this launch synced the bytes and
// their directory entry (or re-synced them in Restart).
type entry struct {
	ref     em.RecordRef
	frame   em.Frame
	bytes   []byte
	name    string
	durable bool
}

// stream holds the contiguous frames base, base+1, ...
type stream struct {
	base   uint64
	frames []*entry
}

func (s *stream) next() uint64 { return s.base + uint64(len(s.frames)) }

// blob is one stored object or evidence frame.
type blob struct {
	bytes   []byte
	durable bool
}

// Completion is a protected completion: Target is locally durable with all
// its dependencies and Proof is its durable E_PROTECT, number Index (from
// 1) on the proof chain. Only Protect and Restart produce one.
type Completion struct {
	Target, Proof em.RecordRef
	Index         uint64
}

// Journal is the local-only journal of one launch. It is safe for
// concurrent use; storage operations are serialized.
type Journal struct {
	mu                     sync.Mutex
	cfg                    Config
	generation, designated em.UUID
	streams                map[streamID]*stream
	byRef                  map[em.RecordRef]*entry
	objects                map[em.ObjectRef]*blob
	evidence               map[[32]byte]*blob
	dirty                  map[string]bool // directories with unsynced names
	chain                  []Completion
	done                   map[em.RecordRef]Completion
	gate                   error
}

func newJournal(cfg Config, generation, designated em.UUID) *Journal {
	j := &Journal{cfg: cfg, generation: generation, designated: designated,
		streams: map[streamID]*stream{}, byRef: map[em.RecordRef]*entry{},
		objects: map[em.ObjectRef]*blob{}, evidence: map[[32]byte]*blob{},
		dirty: map[string]bool{}, done: map[em.RecordRef]Completion{}}
	for _, p := range cfg.Streams {
		j.streams[streamOf(p)] = &stream{base: p.Sequence}
	}
	return j
}

// Activate starts the journal of the activating launch on empty storage:
// it creates the directories and publishes the empty witness. The Control
// must be an active emergency designating this node. An existing witness is
// never replaced; a later launch uses Restart. A journal disk that already
// holds any frame, object, evidence or quarantined file refuses too: with
// the witness gone that is an authority-reconstruction incident, never a
// fresh start over the old journal.
func Activate(ctx context.Context, cfg Config, control em.Control) (*Journal, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	if !registry.Active(control.Phase) || control.Designated != cfg.Launch.Node {
		return nil, fmt.Errorf("%w: phase %d, designated %x", ErrNotDesignated, control.Phase, control.Designated[:4])
	}
	if _, missing, err := loadWitness(ctx, cfg.Control); !missing {
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("%w: a protected witness exists", ErrConflict)
	}
	for _, dir := range []string{framesDir, objectsDir, evidenceDir, quarantineDir} {
		names, err := listDir(ctx, cfg.Disk, dir)
		if err != nil {
			return nil, err
		}
		if len(names) > 0 {
			return nil, fmt.Errorf("%w: %s holds %d files and the witness is gone", ErrConflict, dir, len(names))
		}
	}
	for _, dir := range []string{framesDir, objectsDir, evidenceDir, quarantineDir} {
		if err := mkdir(ctx, cfg.Disk, dir); err != nil {
			return nil, err
		}
	}
	if err := cfg.Disk.SyncDir(ctx, "."); err != nil {
		return nil, err
	}
	w := witness{Minor: cfg.Minor, Generation: control.Generation, Designated: control.Designated}
	if err := publishWitness(ctx, cfg.Control, w); err != nil {
		return nil, err
	}
	return newJournal(cfg, control.Generation, control.Designated), nil
}

// Gated returns the storage failure that gated this launch, or nil.
func (j *Journal) Gated() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.gate
}

// fail gates the journal and returns the gated error for cause.
func (j *Journal) fail(what string, cause error) error {
	j.gate = fmt.Errorf("%w: %s: %w", ErrGated, what, cause)
	return j.gate
}

// Next returns the next sequence of the stream of p, or 0 for a stream the
// journal does not own.
func (j *Journal) Next(p em.Position) uint64 {
	j.mu.Lock()
	defer j.mu.Unlock()
	if s := j.streams[streamOf(p)]; s != nil {
		return s.next()
	}
	return 0
}

// Append writes one mode-E frame of this launch as the next frame of its
// stream. It syncs nothing: the frame is not durable until Sync. Structural
// frames belong to the segment writer and E_PROTECT enters only through
// Protect. A refusal writes nothing; a failed write gates the journal.
func (j *Journal) Append(ctx context.Context, b []byte) (em.RecordRef, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.gate != nil {
		return em.RecordRef{}, j.gate
	}
	e, s, err := j.admit(b)
	if err != nil {
		return em.RecordRef{}, err
	}
	if e.frame.Header.Kind == em.RecordEProtect {
		return em.RecordRef{}, fmt.Errorf("%w: E_PROTECT is appended only by Protect", ErrFrame)
	}
	if err := j.put(ctx, e, s); err != nil {
		return em.RecordRef{}, err
	}
	return e.ref, nil
}

// admit decodes b and checks that it is the next mode-E frame of this
// launch in one of the journal's streams.
func (j *Journal) admit(b []byte) (*entry, *stream, error) {
	f, err := em.DecodeFrame(b)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrFrame, err)
	}
	h := f.Header
	switch {
	case h.Minor != j.cfg.Minor:
		return nil, nil, fmt.Errorf("%w: 2.%d frame in a 2.%d journal", ErrFrame, h.Minor, j.cfg.Minor)
	case h.Kind == em.RecordSegmentOpen || h.Kind == em.RecordSegmentSeal:
		return nil, nil, fmt.Errorf("%w: structural kind %d", ErrFrame, h.Kind)
	case f.Mode != em.ModeEmergency:
		return nil, nil, fmt.Errorf("%w: payload mode %d", ErrFrame, f.Mode)
	case h.Incarnation != j.cfg.Launch.Incarnation:
		return nil, nil, fmt.Errorf("%w: frame of incarnation %x", ErrIncarnation, h.Incarnation[:4])
	}
	s := j.streams[streamOf(em.Position{Volume: h.Volume, Generation: h.Generation, Configuration: h.Configuration, Epoch: h.Epoch})]
	if s == nil {
		return nil, nil, fmt.Errorf("%w: stream of volume %x is not this journal's", ErrFrame, h.Volume[:4])
	}
	if h.Sequence != s.next() {
		return nil, nil, fmt.Errorf("%w: sequence %d, next is %d", ErrSequence, h.Sequence, s.next())
	}
	ref, err := em.FrameRecordRef(f, b)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrFrame, err)
	}
	return &entry{ref: ref, frame: f, bytes: bytes.Clone(b), name: framesDir + "/" + hexName(ref.Frame.SHA256)}, s, nil
}

// put writes the frame file and adds the entry, not yet durable.
func (j *Journal) put(ctx context.Context, e *entry, s *stream) error {
	if err := writeFile(ctx, j.cfg.Disk, e.name, e.bytes); err != nil {
		return j.fail("write frame", err)
	}
	s.frames = append(s.frames, e)
	j.byRef[e.ref] = e
	j.dirty[framesDir] = true
	return nil
}

// PutObject writes one HFS2OBJ object (a selection, authority or other
// object that frames name). It is not durable until Sync.
func (j *Journal) PutObject(ctx context.Context, object []byte) (em.ObjectRef, error) {
	ref, err := registry.ObjectRefOf(object)
	if err != nil {
		return em.ObjectRef{}, fmt.Errorf("%w: %w", ErrFrame, err)
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.gate != nil {
		return em.ObjectRef{}, j.gate
	}
	if _, ok := j.objects[ref]; ok {
		return ref, nil
	}
	if err := writeFile(ctx, j.cfg.Disk, objectsDir+"/"+hexName(ref.SHA256), object); err != nil {
		return em.ObjectRef{}, j.fail("write object", err)
	}
	j.objects[ref] = &blob{bytes: bytes.Clone(object)}
	j.dirty[objectsDir] = true
	return ref, nil
}

// PutEvidence writes one retained normal frame (v1 in a 2.0 journal,
// normal3 in a 2.1 journal) that an E_IMPORT or a dependency names, exactly.
// Only the magic and version are checked here; the graph decodes and
// verifies it at Protect. It is not durable until Sync.
func (j *Journal) PutEvidence(ctx context.Context, frame []byte) error {
	if len(frame) < 10 || len(frame) > em.FrameMaxLength {
		return fmt.Errorf("%w: evidence of %d bytes", ErrFrame, len(frame))
	}
	v1 := j.cfg.Minor == em.Minor20 && string(frame[:8]) == em.FrameMagic && frame[8] == 0 && frame[9] == 1
	normal3 := j.cfg.Minor == em.Minor21 && string(frame[:8]) == "HFSNREC\x00"
	if !v1 && !normal3 {
		return fmt.Errorf("%w: evidence is not a normal frame of this minor's predecessor format", ErrFrame)
	}
	sum := sha256.Sum256(frame)
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.gate != nil {
		return j.gate
	}
	if _, ok := j.evidence[sum]; ok {
		return nil
	}
	if err := writeFile(ctx, j.cfg.Disk, evidenceDir+"/"+hexName(sum), frame); err != nil {
		return j.fail("write evidence", err)
	}
	j.evidence[sum] = &blob{bytes: bytes.Clone(frame)}
	j.dirty[evidenceDir] = true
	return nil
}

// Sync makes every written frame, object and evidence frame durable: each
// file, then each changed directory. A failure gates the journal and leaves
// everything unsynced uncertain.
func (j *Journal) Sync(ctx context.Context) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.gate != nil {
		return j.gate
	}
	return j.syncLocked(ctx)
}

func (j *Journal) syncLocked(ctx context.Context) error {
	var names []string
	mark := []*bool{}
	for _, e := range j.byRef {
		if !e.durable {
			names, mark = append(names, e.name), append(mark, &e.durable)
		}
	}
	for ref, o := range j.objects {
		if !o.durable {
			names, mark = append(names, objectsDir+"/"+hexName(ref.SHA256)), append(mark, &o.durable)
		}
	}
	for sum, o := range j.evidence {
		if !o.durable {
			names, mark = append(names, evidenceDir+"/"+hexName(sum)), append(mark, &o.durable)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		if err := syncFile(ctx, j.cfg.Disk, name); err != nil {
			return j.fail("sync "+name, err)
		}
	}
	for _, dir := range []string{evidenceDir, framesDir, objectsDir} {
		if !j.dirty[dir] {
			continue
		}
		if err := j.cfg.Disk.SyncDir(ctx, dir); err != nil {
			return j.fail("sync directory "+dir, err)
		}
		delete(j.dirty, dir)
	}
	for _, d := range mark {
		*d = true
	}
	return nil
}

// Completed returns the protected completion of target, if any.
func (j *Journal) Completed(target em.RecordRef) (Completion, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	c, ok := j.done[target]
	return c, ok
}

// Outcomes returns the protected completions in proof-chain order.
func (j *Journal) Outcomes() []Completion {
	j.mu.Lock()
	defer j.mu.Unlock()
	return append([]Completion(nil), j.chain...)
}
