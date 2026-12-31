package resolved

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/survey"
)

var (
	// ErrLacks: a frame that the recovery names is not there with exactly its bytes.
	ErrLacks = errors.New("resolved: a frame that the recovery names is not on this disk")
	// ErrTooLarge: the recovery does not fit its record. Behind it a person decides.
	ErrTooLarge = errors.New("resolved: the recovery does not fit its record")
)

// maxRecovery bounds the payload: a later report has each of them in memory.
const maxRecovery = 1 << 20

// Survey is what a node decides from. Both nodes have the same.
type Survey struct {
	Old, Next record.NormalAuthority
	Promise   record.TransitionPromise
	Both      survey.Both
	Sets      [2]survey.Set // the two reports, in the order of Both.Disks
	Input     selection.Input
	Grants    nextview.Grants
	// Within are frames that both disks have inside of others: what B kept in memory of A's own work, under an authority with
	// transactions (record.PartnerKept).
	Within [][]byte
}

// cutName begins what CutDigest is made of.
const cutName = "HOMELABFS-CUT/1\x00"

// CutDigest names every slot of the cut with how it was decided.
func CutDigest(in selection.Input, cut []selection.Slot) (out record.Hash, err error) {
	h := sha256.New()
	put := func(v any) { err = errors.Join(err, binary.Write(h, binary.BigEndian, v)) }
	put([]byte(cutName))
	put(in.Authority)
	put([]uint64{in.Base, in.Frontier.Through, uint64(in.Frontier.Basis), uint64(len(cut))})
	for _, s := range cut {
		put(s.Serial)
		put(s.Grant)
		put(s.Origin)
		put([]uint8{uint8(s.Outcome), uint8(s.Basis), uint8(s.Class)})
		put([]bool{s.Protected, s.Choice != nil})
		if s.Choice != nil {
			put(*s.Choice)
		}
	}
	h.Sum(out[:0])
	return out, err
}

// Recovery makes the payload of the NormalRecovery of the two nodes, and shows that each frame that it names is on this disk with
// its bytes. Both write the same payload, so the holder of a source is always the next sequencer. The graph has the frames
// that it names and none that those name in turn, though the disks have them: each slot has several frames, the first slot is
// 1, and the list takes 4,096. So record.VerifyNormalGraph refuses it. Whoever checks one makes it again from the
// disk: the digest of the survey, whose frames the sources bind, the cut, and then this payload, byte for byte.
func (s Survey) Recovery(cut []selection.Slot) (record.NormalRecovery, []byte, error) {
	b := builder{Survey: s, has: s.frames(), named: map[record.NormalRef]bool{}}
	r := record.NormalRecovery{Authority: s.Next, Predecessors: []record.NormalAuthority{s.Old}, IssuedThrough: s.Input.Frontier.Through}
	var err error
	if r.Sources, err = b.sources(); err != nil {
		return r, nil, err
	}
	r.Selected = b.certificate()
	b.slots(&r, cut)
	if err = b.givenUp(&r); err != nil {
		return r, nil, err
	}
	for ref := range b.named {
		// One below the agreed start that the survey begins at can be gone: the promise can name a certificate there.
		if !b.has[ref] && !b.Both.Start.Covers(ref) {
			return r, nil, fmt.Errorf("%w: frame %d of journal %s", ErrLacks, ref.Sequence, ref.Stream.Journal)
		}
		r.Graph = append(r.Graph, record.RecoveryNode{Frame: ref})
	}
	raw, err := encode(&r)
	return r, raw, err
}

// encode gives the one form of r, and r in it.
func encode(r *record.NormalRecovery) ([]byte, error) {
	if n := max(len(r.Graph), len(r.Sources), len(r.Unresolved), len(r.Equivalents)); n > 4096 {
		return nil, fmt.Errorf("%w: it names %d frames", ErrTooLarge, n)
	}
	raw, err := record.EncodeNormalRecovery(r)
	if err == nil && len(raw) > maxRecovery {
		err = fmt.Errorf("%w: it has %d bytes", ErrTooLarge, len(raw))
	}
	return raw, err
}

type builder struct {
	Survey
	has   map[record.NormalRef]bool
	named map[record.NormalRef]bool
}

func (b *builder) name(refs ...record.NormalRef) {
	for _, ref := range refs {
		b.named[ref] = true
	}
}

// frames are the names of all frames on this disk, each made from the bytes: those of the journals, those of both reports, and those
// inside of others.
func (s Survey) frames() map[record.NormalRef]bool {
	out := map[record.NormalRef]bool{}
	add := func(raw []byte) {
		if at, err := record.PlaceOf(raw); err == nil { // the survey decoded it
			out[at.Ref(raw)] = true
		}
	}
	for _, j := range s.Both.Disks[0].Journals { // both disks have the same
		for _, raw := range j.Frames {
			add(raw)
		}
		for _, l := range j.Left {
			out[l.Ref] = true
		}
	}
	for _, set := range s.Sets {
		for _, raw := range set.Frames {
			add(raw)
		}
	}
	for _, raw := range s.Within {
		add(raw)
	}
	return out
}

func (b *builder) sources() (out []record.SourceCoverage, err error) {
	for _, j := range b.Both.Disks[0].Journals {
		last, err := j.Last()
		if err != nil {
			return nil, err
		}
		if last != nil {
			out = append(out, b.source(*last))
		}
	}
	return out, nil
}

func (b *builder) source(last record.NormalRef) record.SourceCoverage {
	b.name(last)
	return record.SourceCoverage{Stream: last.Stream, Holder: b.Next.Sequencer, Through: last.Sequence, Last: last}
}

// certificate is that of the highest slot of which this disk has one. The disk of a lost A can have had higher ones, and
// the grant of the next slot names each of them.
func (b *builder) certificate() (out *record.SelectedRef) {
	serials := make(map[record.NormalRef]uint64, len(b.Input.Grants))
	for _, g := range b.Input.Grants {
		serials[g.Ref] = g.Serial
	}
	for _, s := range b.Input.Selections {
		serial, ok := serials[s.Grant]
		if !ok || !b.has[s.Ref] || out != nil && out.Slot.Serial >= serial {
			continue
		}
		out = &record.SelectedRef{Slot: record.OrderedSlot{Authority: b.Input.Authority, Sequencer: b.Old.Sequencer, Serial: serial}, Certificate: s.Ref}
	}
	if out != nil {
		b.name(out.Certificate)
	}
	return out
}

// slots puts each grant that nobody chose into r, and the result of the last slot. All before that one are bound by its
// grant, which names the certificate of the slot before it.
func (b *builder) slots(r *record.NormalRecovery, cut []selection.Slot) {
	for i, s := range cut {
		if s.Basis == selection.BasisClosedAbsence {
			b.grant(s.Grant)
			r.Unresolved = append(r.Unresolved, s.Grant)
		}
		if i < len(cut)-1 {
			continue
		}
		b.grant(s.Grant)
		o := record.ResultObservation{Grant: s.Grant, State: resultPending}
		for _, x := range b.Input.Results {
			if x.Grant == s.Grant && b.has[x.Ref] {
				o.State, o.Result = resultTerminal, new(x.Ref)
				b.name(x.Ref)
				break
			}
		}
		r.Results = append(r.Results, o)
	}
}

const (
	resultPending  uint8 = 1
	resultTerminal uint8 = 3
)

// grant names a grant, which can be there inside of a fragment alone.
func (b *builder) grant(ref record.NormalRef) {
	b.name(ref)
	if raw, ok := b.Grants.Grant(ref); ok && !b.has[ref] {
		at, err := record.NormalReference(raw)
		b.has[ref] = err == nil && at == ref
	}
}

// givenUp puts in what stands for each launch without a report: both reports, and how far they show the grants.
func (b *builder) givenUp(r *record.NormalRecovery) error {
	var ends []record.NormalRef
	var sources []record.SourceCoverage
	for _, set := range b.Sets {
		if len(set.Refs) == 0 {
			return fmt.Errorf("%w: a report without a frame", ErrLacks)
		}
		last := set.Refs[len(set.Refs)-1]
		ends, sources = append(ends, last), append(sources, b.source(last))
	}
	for _, l := range b.Both.Basis.GivenUp {
		b.name(ends...)
		b.name(b.Promise.Exclusions...)
		r.Equivalents = append(r.Equivalents, record.ReportEquivalent{Missing: l, FrontierProof: slices.Clone(ends), Promise: b.Promise, IssuedThrough: r.IssuedThrough, Sources: slices.Clone(sources)})
	}
	return nil
}

// SortedSets gives the two reports in the order of the disks.
func SortedSets(b survey.Both, x, y survey.Set) [2]survey.Set {
	if b.Disks[0].Reporter.Node != x.Reporter().Node {
		x, y = y, x
	}
	return [2]survey.Set{x, y}
}
