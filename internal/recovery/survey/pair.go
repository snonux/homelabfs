package survey

import (
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// ErrPair: this disk does not have yet what the two nodes of a takeover have in common behind S2.
var ErrPair = errors.New("survey: this disk does not have the survey of both nodes")

// Said is what the disk of a node says outside of its report. The controller brings it (record.ReportHoldings).
type Said struct {
	Statements []selection.Statement
	Selected   uint64
	// Start is where the survey begins, nil for the first frame of each journal. Both nodes are told the same one, and each reads the
	// rest of it from its own disk.
	Start *Start
}

// SaidOf is what the other node keeps of it, as its own disk would give it.
func SaidOf(s record.ReportSaid) Said {
	out := Said{Selected: s.Selected}
	for _, c := range s.Checkpoint {
		out.Statements = append(out.Statements, selection.Statement{Stream: c.Stream, Through: c.Through, Frame: c.Last})
	}
	out.Statements = append(out.Statements, statementsOf(s.Copies)...)
	return out
}

func statementsOf(ends []record.NormalRef) (out []selection.Statement) {
	for _, last := range ends {
		out = append(out, selection.Statement{Stream: last.Stream, Through: last.Sequence, Frame: &last})
	}
	return out
}

// EndsOfCopies are those of last, the ends of the copies at one node, that are of the journals of the other one, whose report is
// of. With them the pair at that other node says by itself that its disk was set back: no frame there does. What only a
// recovery wrote behind the report is no such word, and comes at any time, so that end is the one of the report.
func EndsOfCopies(of Set, last []record.NormalRef) (out []record.NormalRef) {
	ends := map[record.OriginStream]record.NormalRef{}
	for _, r := range of.Records {
		for _, f := range r.Frontiers {
			for _, c := range f.Sources {
				ends[f.Stream] = c.Last
			}
		}
	}
	for _, ref := range last {
		if ref.Stream.Origin != of.Reporter().Node {
			continue
		}
		if end := ends[ref.Stream]; ref.Sequence > end.Sequence && segment.RecoveryKind(ref.Kind) {
			if ref = end; end.Sequence == 0 {
				continue
			}
		}
		out = append(out, ref)
	}
	slices.SortFunc(out, func(x, y record.NormalRef) int { return compareStream(x.Stream, y.Stream) })
	return out
}

func compareStream(x, y record.OriginStream) int {
	return cmp.Or(compareID(x.Origin, y.Origin), compareID(x.Journal, y.Journal), compareID(x.Volume, y.Volume))
}

// Pair gives the disks of both nodes of a takeover as either of them has them behind S2 (task ad5, T8b): from d, its own
// disk, with its own report and the one that it keeps of the other node, and what the other disk says beside its
// report. Both nodes get the same, in the order of their IDs. Both reports are sealed again from what is here, so a
// copy that is not what the other node reported is an error. That says nothing of A's journals, of which no report has the
// end, nor of a frame in the middle of any: for these both nodes have to have one Digest.
func Pair(a record.NormalAuthority, d Disk, own, other Set, said Said) (disks []Disk, reports []Report, err error) {
	if own.Reporter().Node != d.Reporter.Node || other.Reporter().Node == own.Reporter().Node {
		return nil, nil, fmt.Errorf("%w: these are not the reports of this node and of another one", ErrInput)
	}
	if own.Unknown() || other.Unknown() || d.Mark != "" || d.Unread != "" {
		return nil, nil, fmt.Errorf("%w: a disk has a mark or was not read whole (%s%s)", ErrPair, d.Mark, d.Unread)
	}
	journals, err := shared(d.Journals, own, other)
	if err != nil {
		return nil, nil, err
	}
	if said.Start != nil {
		if journals, err = said.Start.behindAll(journals); err != nil {
			return nil, nil, notPair(d, err)
		}
	}
	var copies []record.NormalRef
	for _, j := range d.Journals {
		last, err := j.Last()
		if err != nil {
			return nil, nil, err
		}
		if last != nil {
			copies = append(copies, *last)
		}
	}
	mine := slices.Concat(d.Statements, statementsOf(EndsOfCopies(other, copies)))
	pair := []struct {
		set  Set
		said Said
		cuts []record.TornTail // of the other disk only its report has them. That one holds itself against its disk
	}{{own, Said{Statements: mine, Selected: d.Selected}, d.Cuts}, {other, said, other.Cuts()}}
	var again []*sealer
	for _, x := range pair {
		it := Disk{Reporter: x.set.Reporter(), LostRAM: x.set.lostRAM(), Journals: journals, Statements: x.said.Statements, Selected: x.said.Selected, Cuts: x.cuts}
		for _, r := range x.set.Records {
			it.Lifetimes = append(it.Lifetimes, r.Origin)
		}
		s, err := x.set.resealer(a, it, journals) // shared cut them for both
		if err != nil {
			return nil, nil, notPair(it, err)
		}
		disks, again = append(disks, it), append(again, s)
	}
	readFor(journals, again...)
	for i, x := range pair {
		r, err := x.set.same(again[i], disks[i], said.Start)
		if err != nil {
			return nil, nil, notPair(disks[i], err)
		}
		reports = append(reports, r)
	}
	if compareID(disks[0].Reporter.Node, disks[1].Reporter.Node) > 0 {
		slices.Reverse(disks)
		slices.Reverse(reports)
	}
	return disks, reports, nil
}

func notPair(d Disk, err error) error {
	return fmt.Errorf("%w: node %s: %w", ErrPair, d.Reporter.Node, err)
}

// shared are the journals that both nodes have: those of each up to its report, and every copy of anybody else's. One
// that is empty at its own node has no copy, so its report brings it in. An empty copy of anybody else's stays out: a node makes
// one before it has a frame, no other node hears of it, and nothing is in it.
func shared(all []Journal, sets ...Set) (out []Journal, err error) {
	for _, j := range all {
		i := slices.IndexFunc(sets, func(s Set) bool { return s.Reporter().Node == j.Stream.Origin })
		var named bool
		if i >= 0 {
			if j, named, err = sets[i].cut(j); err != nil {
				return nil, err
			}
		} else {
			named = len(j.Frames)+len(j.Left) > 0
		}
		if named {
			out = append(out, j)
		}
	}
	for _, s := range sets {
		for _, r := range s.Records {
			for _, f := range r.Frontiers {
				if f.Durable == 0 && !slices.ContainsFunc(out, func(j Journal) bool { return j.Stream == f.Stream }) {
					out = append(out, Journal{Stream: f.Stream})
				}
			}
		}
	}
	slices.SortFunc(out, func(x, y Journal) int { return compareStream(x.Stream, y.Stream) })
	return out, nil
}

func compareID(x, y record.UUID) int { return slices.Compare(x[:], y[:]) }

// Basis is what S4 proved of the launches without a report, whose disk is given up. No report has it, and a decision at each
// node of the pair needs the same.
type Basis struct {
	GivenUp []record.Launch
	Own     selection.OwnWrites
}

// GaveUpBeside is the node without which the attempt goes on beside a sequencer of a that lives, false if it is the sequencer that is given up
// or nobody. One without a copy does not count: it is given up in every attempt. Check holds that against the reports.
func (b Basis) GaveUpBeside(a record.NormalAuthority) (record.UUID, bool) {
	none := NoCopy(a)
	i := slices.IndexFunc(b.GivenUp, func(l record.Launch) bool { return !slices.Contains(none, l.Node) })
	if i < 0 || b.GivenUp[i].Node == a.Sequencer.Node {
		return record.UUID{}, false
	}
	return b.GivenUp[i].Node, true
}

// proof is what stands for the launch l that is given up: one of a node beside a sequencer that lives, of a node without a copy, or of the sequencer.
func (b Basis) proof(a record.NormalAuthority, l record.Launch) selection.FrontierBasis {
	if slices.Contains(NoCopy(a), l.Node) {
		return selection.FrontierNoCopy
	}
	if _, beside := b.GaveUpBeside(a); beside {
		return selection.FrontierLostPartner
	}
	return selection.FrontierLostSequencer
}

// BasisOf is that of proven. Another proof than those of LostSequencer and of LostPartner is not in it, and no node can decide by it.
func BasisOf(proven []selection.Equivalent) (out Basis) {
	for _, e := range proven {
		switch e.Proof {
		case selection.FrontierLostSequencer, selection.FrontierLostPartner:
			out.Own = e.Own
			fallthrough
		case selection.FrontierNoCopy:
			out.GivenUp = append(out.GivenUp, e.Missing)
		}
	}
	slices.SortFunc(out.GivenUp, func(x, y record.Launch) int { return compareID(x.Incarnation, y.Incarnation) })
	return out
}

// Both is the survey of the two nodes of a takeover, at either of them.
type Both struct {
	Disks   []Disk
	Reports []Report
	Basis   Basis
	Start   *Start // Said.Start
}

// Attempt is what a decision over b is held against, with what S3 and S4 proved: every launch that does not report is over.
func (b Both) Attempt(a record.NormalAuthority, p record.TransitionPromise) Attempt {
	out := Attempt{Authority: a, Promise: p, Excluded: slices.Clone(b.Basis.GivenUp), NoOwnWrites: b.Basis.Own == selection.OwnNone, Kept: KeptWord{Whole: b.Basis.Own == selection.OwnKept}}
	for _, d := range b.Disks {
		for _, l := range d.Lifetimes {
			if l != d.Reporter {
				out.Excluded = append(out.Excluded, l)
			}
		}
	}
	for _, l := range b.Basis.GivenUp {
		e := selection.Equivalent{Missing: l, Proof: b.Basis.proof(a, l)}
		if e.Proof != selection.FrontierNoCopy {
			e.Own = b.Basis.Own
		}
		out.Equivalents = append(out.Equivalents, e)
	}
	return out
}

// Check holds the basis against the reports, as far as these say anything of it.
func (b Both) Check(a record.NormalAuthority, p record.TransitionPromise) error {
	if len(b.Basis.GivenUp) == 0 && b.Basis.Own == selection.OwnUnknown {
		return nil
	}
	var said []record.OriginCloseReport
	for _, r := range b.Reports {
		said = append(said, r.Records...)
	}
	attempt := b.Attempt(a, p)
	if _, beside := b.Basis.GaveUpBeside(a); beside {
		err := attempt.lostPartner(said)
		if b.Basis.Own != selection.OwnUnknown {
			err = errors.Join(err, fmt.Errorf("%w: a word about clients of a sequencer that is not lost", ErrNotProven))
		}
		if err != nil {
			return fmt.Errorf("%w: what is said to be proven of the node that is lost beside its sequencer is not so by the reports: %w", ErrPair, err)
		}
		return nil
	}
	attempt.Kept = KeptWord{}
	if len(b.Disks) > 0 { // both have the same journals; without any there is no set, whatever is said
		var err error
		if attempt.Kept, err = KeptWordOf(a, b.Disks[0].Journals); err != nil {
			return fmt.Errorf("%w: %w", ErrPair, err)
		}
		if err := b.within(a); err != nil {
			return fmt.Errorf("%w: %w", ErrPair, err)
		}
	}
	if own, err := attempt.lost(said); err != nil || own != b.Basis.Own || own == selection.OwnUnknown {
		return fmt.Errorf("%w: what is said to be proven of the lost sequencer is not so by the reports: %w", ErrPair, errors.Join(err, ErrNotProven))
	}
	return nil
}

// digestName begins what Digest is made of.
const digestName = "HOMELABFS-SURVEY/2\x00"

// digestBehind is that for a survey that begins at a start.
const digestBehind = "HOMELABFS-SURVEY/3\x00"

// Digest names all that Pair gave: every frame of each journal in its order, both reports, what each disk says beside
// its report, and what S4 proved. sets are the two reports. The successor is chosen at two nodes, each from its own disk. They
// choose the same only if they begin with the same, and no single end of a journal shows that.
func Digest(a record.NormalAuthority, b Both, sets ...Set) (out record.Hash, err error) {
	hash, err := record.NormalAuthorityHash(a)
	if err != nil || len(b.Disks) != 2 || len(sets) != 2 {
		return out, errors.Join(ErrInput, err)
	}
	if b.Disks[0].Reporter.Node != sets[0].Reporter().Node {
		sets = []Set{sets[1], sets[0]}
	}
	h := sha256.New()
	put := func(fixed ...any) {
		for _, v := range fixed {
			err = errors.Join(err, binary.Write(h, binary.BigEndian, v))
		}
	}
	if s := b.Start; s != nil {
		put([]byte(digestBehind), s.Serial, s.Digest)
	} else {
		put([]byte(digestName))
	}
	put(hash, uint8(b.Basis.Own), uint64(len(b.Basis.GivenUp)), b.Basis.GivenUp)
	for i, d := range b.Disks {
		put(d.Reporter, d.LostRAM, uint64(len(d.Lifetimes)), d.Lifetimes, d.Selected, uint64(len(d.Statements)))
		for _, s := range d.Statements {
			if put(s.Stream, s.Through, s.Frame != nil); s.Frame != nil {
				put(*s.Frame)
			}
		}
		put(uint64(len(sets[i].Refs)), sets[i].Refs)
	}
	putJournals(put, b.Disks[0].Journals) // Pair gives both the same
	h.Sum(out[:0])
	return out, err
}

func putJournals(put func(...any), journals []Journal) {
	for _, j := range journals {
		all := j.inOrder()
		put(j.Stream, uint64(len(all)))
		for _, f := range all {
			if f.left != nil {
				put(f.left.Ref.SHA256)
			} else {
				put(sha256.Sum256(f.raw))
			}
		}
	}
}
