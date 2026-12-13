package local

import (
	"bytes"
	"context"
	"fmt"
	"sort"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

// Proof asks for the protected completion of Target. Dependencies and
// Objects are the E_PROTECT's explicit record and object sets (in their
// canonical set order); the journal adds the prefix of every affected
// stream and the predecessor proof. Authority is this launch's
// EmergencyAuthority for the target's volume.
type Proof struct {
	Target       em.RecordRef
	Dependencies []em.RecordRef
	Objects      []em.ObjectRef
	Authority    em.AuthorityRef
	Observed     em.Time
}

// Protect is the emergency protection predicate (Emergency.md "Local-only
// commit and visibility"). It refuses with ErrUnprotected, writing nothing,
// unless the target, the complete contiguous prefix of every affected
// stream and everything they name are synced by this launch and verify as
// one graph. It then appends and syncs the E_PROTECT and publishes the
// witness; only after all of that does it return the Completion. A storage
// failure on the way gates the journal and returns no success: the
// operation is uncertain until a restart replays or quarantines it.
func (j *Journal) Protect(ctx context.Context, p Proof) (Completion, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.gate != nil {
		return Completion{}, j.gate
	}
	if c, ok := j.done[p.Target]; ok {
		return c, nil
	}
	b, err := j.buildProof(p)
	if err != nil {
		return Completion{}, err
	}
	e, s, err := j.admit(b)
	if err != nil {
		return Completion{}, fmt.Errorf("%w: %w", ErrUnprotected, err)
	}
	if err := j.verify(b); err != nil {
		return Completion{}, fmt.Errorf("%w: %w", ErrUnprotected, err)
	}
	if err := j.publishProof(ctx, e, s); err != nil {
		return Completion{}, err
	}
	c := Completion{Target: p.Target, Proof: e.ref, Index: uint64(len(j.chain)) + 1}
	j.chain = append(j.chain, c)
	j.done[p.Target] = c
	return c, nil
}

// buildProof checks actual local sync of the target and of the prefix of
// every affected stream and encodes the E_PROTECT frame.
func (j *Journal) buildProof(p Proof) ([]byte, error) {
	t := j.byRef[p.Target]
	if t == nil {
		return nil, fmt.Errorf("%w: target is not in this journal", ErrUnprotected)
	}
	if k := t.frame.Header.Kind; k == em.RecordEProtect || k == em.RecordEImport {
		return nil, fmt.Errorf("%w: target kind %d", ErrUnprotected, k)
	}
	h := t.frame.Header
	affected := map[streamID]bool{streamOf(t.ref.Frame.Position): true}
	for _, d := range p.Dependencies {
		if e := j.byRef[d]; e != nil {
			affected[streamOf(e.ref.Frame.Position)] = true
		}
	}
	prefix, err := j.prefix(affected)
	if err != nil {
		return nil, err
	}
	body := em.EProtect{Target: p.Target, Prefix: prefix, Dependencies: p.Dependencies, Objects: p.Objects}
	if n := len(j.chain); n > 0 {
		body.Predecessor = &j.chain[n-1].Proof
	}
	s := j.streams[streamOf(t.ref.Frame.Position)]
	b, err := em.EncodeFrame(em.Frame{Mode: em.ModeEmergency, Authority: p.Authority, Body: body,
		Header: em.FrameHeader{Minor: j.cfg.Minor, Kind: em.RecordEProtect, Volume: h.Volume, Generation: h.Generation,
			Configuration: h.Configuration, Epoch: h.Epoch, Sequence: s.next(), Operation: h.Operation,
			Incarnation: j.cfg.Launch.Incarnation, Observed: p.Observed}})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnprotected, err)
	}
	return b, nil
}

// prefix returns the head position of every affected stream, sorted by
// volume, after checking that each of its frames is durable.
func (j *Journal) prefix(affected map[streamID]bool) ([]em.Position, error) {
	var out []em.Position
	for id := range affected {
		s := j.streams[id]
		for _, e := range s.frames {
			if !e.durable {
				return nil, fmt.Errorf("%w: sequence %d of volume %x is not synced", ErrUnprotected, e.frame.Header.Sequence, id.Volume[:4])
			}
		}
		if len(s.frames) > 0 {
			out = append(out, id.at(s.next()-1))
		}
	}
	sort.Slice(out, func(a, b int) bool { return bytes.Compare(out[a].Volume[:], out[b].Volume[:]) < 0 })
	return out, nil
}

// verify checks the candidate proof against the graph of the synced bytes
// alone: a frame, object or evidence frame that is written but not synced
// is absent, so a dependency on it is a missing dependency.
func (j *Journal) verify(proof []byte) error {
	in := em.GraphInput{Minor: j.cfg.Minor, Frames: [][]byte{proof}}
	for _, s := range j.streams {
		for _, e := range s.frames {
			if e.durable {
				in.Frames = append(in.Frames, e.bytes)
			}
		}
	}
	for _, o := range j.evidence {
		if o.durable {
			in.Frames = append(in.Frames, o.bytes)
		}
	}
	for _, o := range j.objects {
		if o.durable {
			in.Objects = append(in.Objects, o.bytes)
		}
	}
	_, err := em.VerifyEmergencyGraph(in)
	return err
}

// publishProof makes the proof durable (file, file sync, directory sync)
// and then publishes the witness naming it.
func (j *Journal) publishProof(ctx context.Context, e *entry, s *stream) error {
	if err := j.put(ctx, e, s); err != nil {
		return err
	}
	if err := syncFile(ctx, j.cfg.Disk, e.name); err != nil {
		return j.fail("sync proof", err)
	}
	if err := j.cfg.Disk.SyncDir(ctx, framesDir); err != nil {
		return j.fail("sync proof directory", err)
	}
	delete(j.dirty, framesDir) // every frame name is durable now
	e.durable = true
	w := witness{Minor: j.cfg.Minor, Generation: j.generation, Designated: j.designated,
		Count: uint64(len(j.chain)) + 1, Head: e.ref}
	if err := publishWitness(ctx, j.cfg.Control, w); err != nil {
		return j.fail("publish witness", err)
	}
	return nil
}
