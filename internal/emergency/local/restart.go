package local

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sort"

	"git.buetow.org/homelabfs/internal/emergency/gate"
	"git.buetow.org/homelabfs/internal/emergency/registry"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

// Replayed is what a restart replayed: the persisted generation and
// designated node, the selected manifest, the protected outcomes in
// proof-chain order, and the intact frames that no durable proof covers.
// Uncertain frames (and Torn files, whose bytes do not match their name)
// were moved to quarantine/; they are evidence of uncertain operations and
// are never replayed or completed by this package.
type Replayed struct {
	Generation, Designated em.UUID
	Selections             []em.ObjectRef
	Outcomes               []Completion
	Uncertain              []em.RecordRef
	Torn                   int
}

// Restart builds the journal of a new launch of the designated survivor.
// boot is the EM13 boot decision for this launch and control the exact
// current Control bytes it names. Restart needs the witness, the selected
// manifest and every frame the witness covers; it has no applied-tree
// input. Every refusal leaves both disks unchanged. On success the
// accepted bytes are re-synced by this launch, everything else is in
// quarantine/, and the witness names the replayed chain.
func Restart(ctx context.Context, cfg Config, boot gate.Decision, control []byte) (*Journal, Replayed, error) {
	if err := cfg.validate(); err != nil {
		return nil, Replayed{}, err
	}
	c, err := checkBoot(cfg, boot, control)
	if err != nil {
		return nil, Replayed{}, err
	}
	w, _, err := loadWitness(ctx, cfg.Control)
	if err != nil {
		return nil, Replayed{}, err
	}
	if w.Minor != cfg.Minor || w.Generation != c.Generation || w.Designated != c.Designated {
		return nil, Replayed{}, fmt.Errorf("%w: witness of generation %x", ErrLineage, w.Generation[:4])
	}
	d, err := loadDisk(ctx, cfg)
	if err != nil {
		return nil, Replayed{}, err
	}
	rep := Replayed{Generation: c.Generation, Designated: c.Designated, Torn: d.torn()}
	if rep.Selections, err = d.manifest(c); err != nil {
		return nil, Replayed{}, err
	}
	chain, err := d.replay(cfg, w, rep.Selections)
	if err != nil {
		return nil, Replayed{}, err
	}
	j := newJournal(cfg, c.Generation, c.Designated)
	rep.Uncertain = d.install(j, chain)
	rep.Outcomes = append([]Completion(nil), j.chain...)
	if err := d.settle(ctx, cfg, j, w); err != nil {
		return nil, Replayed{}, fmt.Errorf("%w: restart: %w", ErrGated, err)
	}
	return j, rep, nil
}

// checkBoot binds the restart to the boot decision: RECOVERING_EMERGENCY,
// the exact Control it names, an active emergency designating this node,
// and this launch as its current launch.
func checkBoot(cfg Config, boot gate.Decision, control []byte) (em.Control, error) {
	if boot.Outcome != gate.RecoveringEmergency {
		return em.Control{}, errors.Join(fmt.Errorf("%w: boot outcome %v", ErrNotDesignated, boot.Outcome), boot.Err)
	}
	ref, err := registry.ObjectRefOf(control)
	if err != nil || ref != boot.Control {
		return em.Control{}, fmt.Errorf("%w: not the Control of the boot decision", ErrLineage)
	}
	c, err := em.DecodeControlObject(control, cfg.Minor)
	if err != nil {
		return em.Control{}, fmt.Errorf("%w: %w", ErrLineage, err)
	}
	switch {
	case c.Generation != boot.Generation || c.Designated != boot.Designated:
		return em.Control{}, fmt.Errorf("%w: Control and boot decision disagree", ErrLineage)
	case !registry.Active(c.Phase) || c.Designated != cfg.Launch.Node:
		return em.Control{}, fmt.Errorf("%w: phase %d, designated %x", ErrNotDesignated, c.Phase, c.Designated[:4])
	case c.Current == nil || *c.Current != cfg.Launch:
		return em.Control{}, fmt.Errorf("%w: the Control's current launch is another", ErrIncarnation)
	}
	return c, nil
}

// disk is the loaded journal storage before any decision.
type disk struct {
	frames, objects, evidence []stored
	objectRefs                map[em.ObjectRef][]byte
	entries                   map[string]*entry    // intact decodable frames by file name
	streams                   map[streamID]*stream // contiguous run from the base
}

func loadDisk(ctx context.Context, cfg Config) (*disk, error) {
	d := &disk{objectRefs: map[em.ObjectRef][]byte{}, entries: map[string]*entry{}, streams: map[streamID]*stream{}}
	var err error
	if d.frames, err = loadDir(ctx, cfg.Disk, framesDir); err != nil {
		return nil, err
	}
	if d.objects, err = loadDir(ctx, cfg.Disk, objectsDir); err != nil {
		return nil, err
	}
	if d.evidence, err = loadDir(ctx, cfg.Disk, evidenceDir); err != nil {
		return nil, err
	}
	for _, o := range d.objects {
		if !o.intact {
			continue
		}
		ref, err := registry.ObjectRefOf(o.bytes)
		if err != nil {
			return nil, fmt.Errorf("%w: object %s: %w", ErrReplay, o.name, err)
		}
		d.objectRefs[ref] = o.bytes
	}
	return d, d.index(cfg)
}

func (d *disk) torn() int {
	n := 0
	for _, set := range [][]stored{d.frames, d.objects, d.evidence} {
		for _, s := range set {
			if !s.intact {
				n++
			}
		}
	}
	return n
}

// index decodes every intact frame and builds each stream's contiguous run
// from its base. Two frames at one position refuse.
func (d *disk) index(cfg Config) error {
	bySeq := map[streamID]map[uint64]*entry{}
	for _, p := range cfg.Streams {
		bySeq[streamOf(p)] = map[uint64]*entry{}
		d.streams[streamOf(p)] = &stream{base: p.Sequence}
	}
	for _, s := range d.frames {
		if !s.intact {
			continue
		}
		f, err := em.DecodeFrame(s.bytes)
		if err != nil {
			return fmt.Errorf("%w: frame %s: %w", ErrReplay, s.name, err)
		}
		ref, err := em.FrameRecordRef(f, s.bytes)
		if err != nil {
			return fmt.Errorf("%w: frame %s: %w", ErrReplay, s.name, err)
		}
		seqs := bySeq[streamOf(ref.Frame.Position)]
		if seqs == nil || f.Header.Minor != cfg.Minor || f.Mode != em.ModeEmergency {
			return fmt.Errorf("%w: frame %s is not of this journal", ErrReplay, s.name)
		}
		if seqs[f.Header.Sequence] != nil {
			return fmt.Errorf("%w: two frames at sequence %d", ErrConflict, f.Header.Sequence)
		}
		e := &entry{ref: ref, frame: f, bytes: s.bytes, name: framesDir + "/" + s.name}
		seqs[f.Header.Sequence], d.entries[s.name] = e, e
	}
	for id, s := range d.streams {
		for e := bySeq[id][s.base]; e != nil; e = bySeq[id][s.next()] {
			s.frames = append(s.frames, e)
		}
	}
	return nil
}

// manifest returns the Selections the Control cites; each must be on disk
// byte for byte. Without a selected manifest there is nothing to replay
// from, whatever else the disk holds.
func (d *disk) manifest(c em.Control) ([]em.ObjectRef, error) {
	var out []em.ObjectRef
	for _, ref := range c.Evidence {
		if ref.Kind != em.KindSelection {
			continue
		}
		if _, ok := d.objectRefs[ref]; !ok {
			return nil, fmt.Errorf("%w: selection %x is not on disk", ErrManifest, ref.SHA256[:4])
		}
		out = append(out, ref)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: the Control cites no selection", ErrManifest)
	}
	return out, nil
}

// replay returns the longest proof chain that the witness allows and the
// disk fully backs. A chain shorter than the witness, or another chain at
// the witnessed head, refuses.
func (d *disk) replay(cfg Config, w witness, selections []em.ObjectRef) ([]*entry, error) {
	chain, err := d.chain()
	if err != nil {
		return nil, err
	}
	var last error
	for k := len(chain); uint64(k) >= w.Count; k-- {
		if k == 0 {
			return nil, nil
		}
		if w.Count > 0 && chain[w.Count-1].ref != w.Head {
			return nil, fmt.Errorf("%w: proof %d is not the witnessed one", ErrShortStream, w.Count)
		}
		if last = d.verify(cfg, chain[:k], selections); last == nil {
			return chain[:k], nil
		}
		if errors.Is(last, ErrManifest) {
			return nil, last
		}
	}
	return nil, errors.Join(fmt.Errorf("%w: %d proofs replay, the witness names %d", ErrShortStream, len(chain), w.Count), last)
}

// chain orders the E_PROTECT frames of the contiguous runs by their
// predecessor links, from the one without a predecessor.
func (d *disk) chain() ([]*entry, error) {
	var first *entry
	next := map[em.RecordRef]*entry{}
	for _, s := range d.streams {
		for _, e := range s.frames {
			p, ok := e.frame.Body.(em.EProtect)
			switch {
			case !ok:
			case p.Predecessor == nil && first == nil:
				first = e
			case p.Predecessor == nil || next[*p.Predecessor] != nil:
				return nil, fmt.Errorf("%w: forked proof chain", ErrConflict)
			default:
				next[*p.Predecessor] = e
			}
		}
	}
	var out []*entry
	for e := first; e != nil; e = next[e.ref] {
		out = append(out, e)
	}
	return out, nil
}

// frontier returns, per stream, the highest sequence the chain covers: the
// proofs themselves and every prefix they assert.
func frontier(chain []*entry) map[streamID]uint64 {
	cut := map[streamID]uint64{}
	raise := func(p em.Position) {
		if id := streamOf(p); p.Sequence > cut[id] {
			cut[id] = p.Sequence
		}
	}
	for _, e := range chain {
		raise(e.ref.Frame.Position)
		for _, p := range e.frame.Body.(em.EProtect).Prefix {
			raise(p)
		}
	}
	return cut
}

// verify checks that the disk backs chain: every covered sequence is in
// its stream's contiguous run, every import is of the selected manifest,
// and the covered frames with the intact objects and evidence verify as
// one graph.
func (d *disk) verify(cfg Config, chain []*entry, selections []em.ObjectRef) error {
	in := em.GraphInput{Minor: cfg.Minor}
	for id, cut := range frontier(chain) {
		s := d.streams[id]
		if s == nil || cut < s.base || cut >= s.next() {
			return fmt.Errorf("%w: volume %x is not covered to sequence %d", ErrShortStream, id.Volume[:4], cut)
		}
		for _, e := range s.frames[:cut-s.base+1] {
			if im, ok := e.frame.Body.(em.EImport); ok && !containsRef(selections, im.Selection) {
				return fmt.Errorf("%w: import of selection %x", ErrManifest, im.Selection.SHA256[:4])
			}
			in.Frames = append(in.Frames, e.bytes)
		}
	}
	for _, s := range d.evidence {
		if s.intact {
			in.Frames = append(in.Frames, s.bytes)
		}
	}
	for _, b := range d.objectRefs {
		in.Objects = append(in.Objects, b)
	}
	_, err := em.VerifyEmergencyGraph(in)
	return err
}

func containsRef(set []em.ObjectRef, ref em.ObjectRef) bool {
	for _, r := range set {
		if r == ref {
			return true
		}
	}
	return false
}

// install fills j with the covered frames, the intact objects and evidence
// and the chain's completions, and returns the uncovered intact frames in
// stream order.
func (d *disk) install(j *Journal, chain []*entry) []em.RecordRef {
	cut := frontier(chain)
	kept := map[*entry]bool{}
	for id, s := range d.streams {
		if cut[id] < s.base {
			continue
		}
		for _, e := range s.frames[:cut[id]-s.base+1] {
			j.streams[id].frames = append(j.streams[id].frames, e)
			j.byRef[e.ref], kept[e] = e, true
		}
	}
	for ref, b := range d.objectRefs {
		j.objects[ref] = &blob{bytes: b}
	}
	for _, s := range d.evidence {
		if s.intact {
			j.evidence[sha256.Sum256(s.bytes)] = &blob{bytes: s.bytes}
		}
	}
	for i, e := range chain {
		c := Completion{Target: e.frame.Body.(em.EProtect).Target, Proof: e.ref, Index: uint64(i) + 1}
		j.chain = append(j.chain, c)
		j.done[c.Target] = c
	}
	var uncertain []*entry
	for _, e := range d.entries {
		if !kept[e] {
			uncertain = append(uncertain, e)
		}
	}
	sort.Slice(uncertain, func(a, b int) bool { return before(uncertain[a].ref, uncertain[b].ref) })
	refs := make([]em.RecordRef, len(uncertain))
	for i, e := range uncertain {
		refs[i] = e.ref
	}
	return refs
}

func before(a, b em.RecordRef) bool {
	pa, pb := a.Frame.Position, b.Frame.Position
	if c := bytes.Compare(pa.Volume[:], pb.Volume[:]); c != 0 {
		return c < 0
	}
	if pa.Sequence != pb.Sequence {
		return pa.Sequence < pb.Sequence
	}
	return bytes.Compare(a.Frame.SHA256[:], b.Frame.SHA256[:]) < 0
}

// settle makes the restart durable under the new launch: everything j did
// not accept moves to quarantine/, every accepted file is synced again by
// this launch (it inherits no sync receipt of the old one), the
// directories are synced, and the witness is raised to the replayed chain.
func (d *disk) settle(ctx context.Context, cfg Config, j *Journal, w witness) error {
	if err := mkdir(ctx, cfg.Disk, quarantineDir); err != nil {
		return err
	}
	if err := d.quarantine(ctx, cfg, j); err != nil {
		return err
	}
	if err := j.syncLocked(ctx); err != nil {
		return err
	}
	for _, dir := range []string{".", evidenceDir, framesDir, objectsDir, quarantineDir} {
		if err := cfg.Disk.SyncDir(ctx, dir); err != nil {
			return err
		}
	}
	if n := uint64(len(j.chain)); n > w.Count {
		w.Count, w.Head = n, j.chain[n-1].Proof
		return publishWitness(ctx, cfg.Control, w)
	}
	return nil
}

// quarantine renames every frame j does not hold and every torn file into
// quarantine/ under its name.
func (d *disk) quarantine(ctx context.Context, cfg Config, j *Journal) error {
	move := func(dir string, s stored) error {
		return cfg.Disk.Rename(ctx, dir+"/"+s.name, quarantineDir+"/"+s.name)
	}
	for _, s := range d.frames {
		e := d.entries[s.name]
		if e != nil && j.byRef[e.ref] == e {
			continue
		}
		if err := move(framesDir, s); err != nil {
			return err
		}
	}
	for dir, set := range map[string][]stored{objectsDir: d.objects, evidenceDir: d.evidence} {
		for _, s := range set {
			if s.intact {
				continue
			}
			if err := move(dir, s); err != nil {
				return err
			}
		}
	}
	return nil
}
