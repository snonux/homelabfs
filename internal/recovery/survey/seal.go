package survey

import (
	"errors"
	"fmt"
	"reflect"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

var (
	// ErrInput means that the caller did not say whose disk it read, or for what.
	ErrInput = errors.New("survey: incomplete input")
	// ErrTooLarge means that a report does not fit its record. An operator has to decide.
	ErrTooLarge = errors.New("survey: the report does not fit its record")
)

// most is the bound of each list in an OriginCloseReport.
const most = 4096

// Journal is one journal as it is on one disk: all of its frames from the first one that
// is there, in order. Its stream's origin says whether it is the node's own or a copy.
// Left are those of its frames that are not in Frames, as only their names are kept.
type Journal struct {
	Stream record.OriginStream
	Frames [][]byte
	Left   []Left
}

// Disk is what one node has on its disk, read after it refused the old authority for good.
type Disk struct {
	// Reporter is the launch that read the disk, Lifetimes every launch of the node that
	// may have acted under the authority: itself, if it lives on, and all before it.
	Reporter  record.Launch
	Lifetimes []record.Launch
	LostRAM   bool // of the Reporter; each launch before it lost its own
	Journals  []Journal
	// Statements and Selected are what the disk says outside of its journals.
	Statements []selection.Statement
	Selected   uint64
	// Unread says why something on the disk could not be read, Mark what says that an own
	// journal lost something or may have: an end that was set aside, a journal that did
	// not open, a copy or a book that is LOST or in doubt.
	Unread string
	Mark   string
	// Cuts are the cut ends of own journals that are taken for frames that were never written (CutNamed).
	Cuts []record.TornTail
}

// Report is the sealed report of one node.
type Report struct {
	Records []record.OriginCloseReport // one for each lifetime
	Disk    selection.Disk

	grants     []selection.Grant
	choices    []selection.Choice
	selections []selection.Selection
	results    []selection.Result
	sources    []record.SourceCoverage
	seals      []lifetimeSeal                          // of the sequencer
	slots      map[record.NormalRef]record.NormalGrant // slot and origin of each ordinary grant
}

type lifetimeSeal struct {
	ref record.NormalRef
	record.LifetimeSeal
}

// scope is the authority that a survey is about.
type scope struct {
	authority record.NormalAuthority
	hash      record.Hash
}

func scopeOf(a record.NormalAuthority) (scope, error) {
	hash, err := record.NormalAuthorityHash(a)
	return scope{a, hash}, err
}

// journal reports whether s is a journal of the authority: of an admitted node, under
// exactly one of its volumes.
func (c scope) journal(s record.OriginStream) bool {
	return s.Cluster == c.authority.Cluster && slices.Contains(c.authority.Admitted, s.Origin) &&
		slices.ContainsFunc(c.authority.Volumes, func(v record.NormalVolume) bool {
			return s.Volume == v.Volume && s.Generation == v.Generation && s.Configuration == v.Configuration && s.Epoch == v.Epoch
		})
}

// Seal makes the report of d. A frame that cannot be read makes the disk one that was not
// read whole; it is no error, since the rest is still evidence.
func Seal(a record.NormalAuthority, p record.TransitionPromise, d Disk) (Report, error) {
	c, err := scopeOf(a)
	if err != nil {
		return Report{}, err
	}
	if p.PredecessorAuthority != c.hash {
		return Report{}, fmt.Errorf("%w: the promise is of another authority", ErrInput)
	}
	if len(d.Lifetimes) == 0 || !slices.Contains(a.Admitted, d.Reporter.Node) ||
		slices.ContainsFunc(d.Lifetimes, func(l record.Launch) bool { return l.Node != d.Reporter.Node }) {
		return Report{}, fmt.Errorf("%w: a disk needs an admitted node and that node's lifetimes", ErrInput)
	}
	s := &sealer{sayings: sayings{scope: c, statements: slices.Clone(d.Statements), selected: d.Selected}, disk: d,
		lifetimes: map[record.Launch]*lifetime{}, seen: map[record.OriginStream]bool{}}
	for _, l := range d.Lifetimes {
		s.lifetimes[l] = &lifetime{}
	}
	s.out.slots = map[record.NormalRef]record.NormalGrant{}
	s.out.Disk = selection.Disk{Node: d.Reporter.Node, Unread: d.Unread, Mark: d.Mark}
	for _, j := range d.Journals {
		if err := s.journalFrames(j); err != nil {
			s.unread(err)
		}
	}
	if s.unknown != nil {
		s.unread(s.unknown)
	}
	if err := s.cutsFollow(); err != nil {
		s.unread(err)
	}
	s.out.Disk.Statements, s.out.Disk.Selected = s.statements, s.selected
	return s.out, s.records(p)
}

// lifetime is what the node's own journals have of one of its launches.
type lifetime struct {
	frames     bool
	issued     uint64
	unresolved []record.NormalRef
}

type sealer struct {
	sayings
	disk      Disk
	lifetimes map[record.Launch]*lifetime
	seen      map[record.OriginStream]bool
	granted   []selection.Grant // of the own fragments, and of A's own ledger
	out       Report
}

func (s *sealer) unread(err error) {
	if s.out.Disk.Unread == "" {
		s.out.Disk.Unread = err.Error()
	}
}

// journalFrames takes one journal. What it reads before an error counts.
func (s *sealer) journalFrames(j Journal) error {
	if !s.journal(j.Stream) {
		return nil // another authority's; no slot of this one can be in it
	}
	if s.seen[j.Stream] {
		return fmt.Errorf("journal %s is there twice", j.Stream.Journal)
	}
	s.seen[j.Stream] = true
	own := j.Stream.Origin == s.disk.Reporter.Node
	end := selection.End{Stream: j.Stream, First: 1, Frames: map[uint64]record.NormalRef{}}
	var last record.NormalRef
	var err error
	by := writers{authority: s.hash}
	for i, f := range j.inOrder() {
		var ref record.NormalRef
		if ref, err = s.either(j.Stream, f, own, &by); err != nil {
			err = fmt.Errorf("journal %s, frame %d of those there: %w", j.Stream.Journal, i+1, err)
			break
		}
		if i == 0 {
			end.First = ref.Sequence
		} else if ref.Sequence != end.Through+1 {
			err = fmt.Errorf("journal %s: frame %d follows frame %d", j.Stream.Journal, ref.Sequence, end.Through)
			break
		}
		end.Through, end.Frames[ref.Sequence], last = ref.Sequence, ref, ref
	}
	if own {
		s.out.Disk.Ends = append(s.out.Disk.Ends, end)
	}
	if end.Through > 0 && end.First == 1 {
		s.out.sources = append(s.out.sources, record.SourceCoverage{Stream: j.Stream, Holder: s.disk.Reporter, Through: end.Through, Last: last})
	}
	return err
}

// either takes one frame of a journal, whole or by its name.
func (s *sealer) either(stream record.OriginStream, f held, own bool, by *writers) (record.NormalRef, error) {
	if l := f.left; l != nil { // no work, so it says nothing of who writes here
		s.statements, s.selected = append(append(s.statements, l.says...), l.frontiers...), max(s.selected, l.selected)
		return l.Ref, s.place(stream, l.Ref, own)
	}
	r, ref, err := decode(f.raw)
	if err == nil {
		err = errors.Join(s.place(stream, ref, own), by.wrote(ref, r))
	}
	if err != nil {
		return ref, err
	}
	return ref, s.payload(ref, r, own)
}

// place takes that the frame ref is in the journal stream.
func (s *sealer) place(stream record.OriginStream, ref record.NormalRef, own bool) error {
	if ref.Stream != stream {
		return errors.New("it is of another journal")
	}
	if !own { // a copy: the frame was on its creator's disk before it was sent
		s.statements = append(s.statements, selection.Statement{Stream: stream, Through: ref.Sequence, Frame: &ref})
	} else if l := s.lifetimes[ref.Creator]; l == nil {
		return fmt.Errorf("launch %s wrote it, which is none of the lifetimes", ref.Creator.Incarnation)
	} else {
		l.frames = true
	}
	return nil
}

func decode(raw []byte) (record.NormalRecord, record.NormalRef, error) {
	r, err := record.DecodeNormal(raw)
	if err != nil {
		return r, record.NormalRef{}, err
	}
	ref, err := record.NormalReference(raw)
	return r, ref, err
}

// payload takes what a frame says, and the frames enclosed in it.
func (s *sealer) payload(ref record.NormalRef, r record.NormalRecord, own bool) error {
	s.walk(reflect.ValueOf(r.Payload))
	switch p := r.Payload.(type) {
	case record.OriginFragment:
		return s.enclosed(p.GrantBytes, own)
	case record.ForwardedReport:
		return s.enclosed(p.Frame, false)
	case record.PartnerKept:
		return s.kept(p)
	case record.OriginChoice:
		if p.Slot.Authority == s.hash {
			s.out.choices = append(s.out.choices, selection.ChoiceOf(ref, p))
		}
	case record.SlotSelection:
		if p.Slot.Authority == s.hash {
			s.out.selections = append(s.out.selections, selection.SelectionOf(ref, p))
			s.selected = max(s.selected, p.Slot.Serial)
		}
	case record.NormalResult:
		if p.Selected.Slot.Authority == s.hash {
			s.out.results = append(s.out.results, selection.ResultOf(ref, p))
		}
	case record.LifetimeSeal:
		if p.Authority == s.hash && ref.Creator == s.authority.Sequencer {
			s.out.seals = append(s.out.seals, lifetimeSeal{ref, p})
		}
	default:
		s.grant(ref, r, own)
	}
	return nil
}

// kept takes a frame that the partner had in memory like one of a copy: its origin sends none of a slot before the choice of
// that slot is on its disk, and the partner gives none of a slot without a choice.
func (s *sealer) kept(p record.PartnerKept) error {
	if p.Closes() || p.Authority != s.hash {
		return nil
	}
	r, ref, err := decode(p.Frame)
	if err != nil {
		return fmt.Errorf("the enclosed frame: %w", err)
	}
	if s.journal(ref.Stream) {
		s.statements = append(s.statements, selection.Statement{Stream: ref.Stream, Through: ref.Sequence, Frame: &ref})
	}
	return s.payload(ref, r, false)
}

// enclosed takes a whole frame within another one.
func (s *sealer) enclosed(raw []byte, own bool) error {
	r, ref, err := decode(raw)
	if err != nil {
		return fmt.Errorf("the enclosed frame: %w", err)
	}
	s.ref(ref)
	s.walk(reflect.ValueOf(r.Payload))
	s.grant(ref, r, own)
	return nil
}

// grant takes a grant of the authority, of whatever kind.
func (s *sealer) grant(ref record.NormalRef, r record.NormalRecord, own bool) {
	g, _, ok := selection.PhaseOf(ref, r)
	if n, normal := r.Payload.(record.NormalGrant); normal {
		g, ok = selection.GrantOf(ref, n), true
	}
	if !ok || !s.journal(ref.Stream) || ref.Creator != s.authority.Sequencer {
		return
	}
	s.out.grants = append(s.out.grants, g)
	if n, normal := r.Payload.(record.NormalGrant); normal {
		s.out.slots[ref] = record.NormalGrant{Slot: n.Slot, Origin: n.Origin, OriginLaunch: n.OriginLaunch}
	}
	if own {
		s.granted = append(s.granted, g)
	}
}

// records makes the close report of each lifetime. The frontiers are the word that every frame of the own journals up to
// their ends is there and stays. No report lists those frames one by one (Retained): there are three for each write, so
// a launch of 1,366 writes, which is an ordinary one, could not have reported.
func (s *sealer) records(p record.TransitionPromise) error {
	chosen := map[record.NormalRef]bool{}
	for _, c := range s.out.choices {
		chosen[c.Grant] = true
	}
	for _, g := range s.granted {
		if t := s.lifetimes[g.Origin]; t != nil {
			t.issued = max(t.issued, g.Serial)
			if !chosen[g.Ref] {
				t.unresolved = append(t.unresolved, g.Ref)
			}
		}
	}
	var frontiers []record.NormalFrontier
	for _, e := range s.out.Disk.Ends {
		f := record.NormalFrontier{Stream: e.Stream, Received: e.Through, Durable: e.Through}
		if e.Through > 0 {
			f.Sources = []record.SourceCoverage{{Stream: e.Stream, Holder: s.disk.Reporter, Through: e.Through, Last: e.Frames[e.Through]}}
		}
		frontiers = append(frontiers, f)
	}
	for _, l := range s.disk.Lifetimes {
		t, lost := s.lifetimes[l], s.disk.LostRAM || l != s.disk.Reporter
		r := record.OriginCloseReport{Origin: l, Reporter: s.disk.Reporter, Promise: p, State: 3, IssuedThrough: t.issued, LostRAM: lost, Continuity: !lost}
		switch {
		case s.out.Disk.Mark != "" || s.out.Disk.Unread != "":
			r.State, r.Continuity = 1, false
		case !t.frames && t.issued == 0:
			r.State = 2
		}
		if r.State != 2 {
			r.Frontiers, r.Unresolved = frontiers, unique(t.unresolved)
		}
		if r.State != 1 && l == s.disk.Reporter {
			r.Cuts = s.disk.Cuts
		}
		if len(r.Frontiers) > most || len(r.Unresolved) > most || len(r.Cuts) > most {
			return fmt.Errorf("%w: lifetime %s", ErrTooLarge, l.Incarnation)
		}
		s.out.Records = append(s.out.Records, r)
	}
	return nil
}

func unique(refs []record.NormalRef) []record.NormalRef {
	var out []record.NormalRef
	seen := map[record.NormalRef]bool{}
	for _, r := range refs {
		if !seen[r] {
			seen[r], out = true, append(out, r)
		}
	}
	return out
}
