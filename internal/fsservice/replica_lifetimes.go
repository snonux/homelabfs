package fsservice

import (
	"maps"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/verify"
)

// positions holds what the replayed history has used so far: the last
// sequence of each stream and the journal of each daemon lifetime. Both
// start from the cut, or from nothing, and advance with each publication.
type positions struct {
	ends map[record.OriginStream]uint64
	// since has for each journal of an origin the grant of its last slot, a
	// frame of A from before the end of the launch that wrote it. For a journal
	// without a slot after the cut, A's last frame in the cut (from) is one.
	since map[record.OriginStream]record.NormalRef
	from  record.NormalRef
	// moved has the changes of the present publication that verify must prove.
	moved map[record.OriginStream]verify.Handover
	// genesis: the history starts with slot 1, the only slot that has none before it.
	genesis bool
	lifetimes
}

// journalOrigins names for each journal the launches that A gave grants to there,
// in their order. A successor's choice or result in it changes nothing about that.
func journalOrigins(retired logicalview.RetiredClaims) (map[record.OriginStream][]record.Launch, error) {
	out := make(map[record.OriginStream][]record.Launch)
	if retired == nil {
		return out, nil
	}
	return out, retired(func(c logicalview.Claim) error {
		at := out[c.Stage.Origin]
		if n := len(at); n == 0 || at[n-1] != c.Stage.OriginLaunch {
			out[c.Stage.Origin] = append(at, c.Stage.OriginLaunch)
		}
		return nil
	})
}

func cutPositions(m record.ClosureCheckpoint, retired logicalview.RetiredClaims) (positions, error) {
	l, err := cutLifetimes(m, retired)
	if err != nil {
		return positions{}, err
	}
	pos := newPositions(l)
	pos.from = m.Cut.Certificate
	for _, sc := range m.Sources {
		pos.ends[sc.Stream] = sc.Through
		if sc.Last != nil && sc.Stream == pos.from.Stream {
			pos.from = *sc.Last
		}
	}
	return pos, nil
}

func newPositions(l lifetimes) positions {
	return positions{ends: make(map[record.OriginStream]uint64), since: make(map[record.OriginStream]record.NormalRef),
		moved: make(map[record.OriginStream]verify.Handover), lifetimes: l}
}

// genesisPositions has nothing used and no launch known but the sequencer.
func genesisPositions(a record.NormalAuthority) positions {
	pos := newPositions(newLifetimes(a.Sequencer))
	pos.genesis = true
	return pos
}

// follows says that stage and certificate name the same slot before theirs.
func (p positions) follows(g logicalview.Stage, s record.SlotSelection) bool {
	if p.genesis && g.Slot.Serial == 1 {
		return g.Previous == nil && s.Predecessor == nil
	}
	return s.Predecessor != nil && g.Previous != nil && *s.Predecessor == *g.Previous
}

// finish is take for what a successor of the launch in the grant wrote for it in
// that launch's journal: the result, before it a DECLINE, and before that the
// fragment if that launch had not saved the grant. It ends that launch, and binds
// the successor to no journal: its own grants do that. verify proves the rest.
func (p positions) finish(ref record.NormalRef) bool {
	if ref.Sequence <= p.ends[ref.Stream] || !p.begin(ref.Creator) {
		return false
	}
	p.writers[ref.Stream] = ref.Creator
	p.ends[ref.Stream] = ref.Sequence
	return true
}

// handedOver says that part, the first frame of a slot of its writer, stands in
// a journal that another launch of the same node wrote last.
func (p positions) handedOver(part record.NormalRef) bool {
	w, ok := p.writers[part.Stream]
	return ok && w != part.Creator && w.Node == part.Creator.Node
}

// handOver is take for such a frame. The caller must have verify prove it.
func (p positions) handOver(part record.NormalRef) bool {
	h := verify.Handover{Old: p.writers[part.Stream], Next: part.Creator, Last: p.ends[part.Stream], Since: p.from}
	if grant, ok := p.since[part.Stream]; ok {
		h.Since = grant
	}
	if !p.finish(part) { // the choice behind it binds the writer to the journal
		return false
	}
	p.moved[part.Stream] = h
	return true
}

// take uses one position for a frame of a publication.
func (p positions) take(ref record.NormalRef) bool {
	if ref.Sequence <= p.ends[ref.Stream] || !p.write(ref) {
		return false
	}
	p.ends[ref.Stream] = ref.Sequence
	return true
}

// lifetimes binds each launch to its one journal. The daemon opens a new
// journal at every start (serveRoles), or goes on in the one of the launch
// before it, behind its LifetimeReport. One lifetime never has two journals: a second one would start with
// no earlier cut and could reuse a position. The launches of a node follow
// each other, so a publication of one ends all others known by then.
type lifetimes struct {
	sequencer record.Launch
	journals  map[journalUse]record.UUID
	writers   map[record.OriginStream]record.Launch // who wrote the last known frame
	known     map[record.UUID][]record.Launch       // each node's launches so far
	ended     map[record.Launch]bool
}

// journalUse is what a launch has one journal for. B's receipts for A's own
// writes may have a stream of their own beside B's journal (KeptPartners.For),
// again one for each lifetime. A's receipts stand between A's grants.
type journalUse struct {
	launch   record.Launch
	receipts bool
}

func newLifetimes(sequencer record.Launch) lifetimes {
	return lifetimes{sequencer: sequencer, journals: make(map[journalUse]record.UUID), writers: make(map[record.OriginStream]record.Launch),
		known: make(map[record.UUID][]record.Launch), ended: make(map[record.Launch]bool)}
}

// cutLifetimes takes from the cut what it proves about launches and
// journals. A cut that contradicts the rule is refused. Its slots give the
// order of the launches that wrote them. The other journals of a node
// stand there in no order of time: whichever launch publishes first after
// the cut is the present one, since all of them began before the cut.
//
// A journal that ends in a choice or result of an older slot than those does
// not say whose it is. Then the grants of all earlier slots do, which the
// retired claims of the checkpoint have.
func cutLifetimes(m record.ClosureCheckpoint, retired logicalview.RetiredClaims) (lifetimes, error) {
	l := newLifetimes(m.Cut.Certificate.Creator)
	slots := make(map[record.OriginStream]bool)
	for _, s := range m.Slots {
		if !l.slot(s) {
			return lifetimes{}, fsapi.Unsupported
		}
		slots[s.Fragment.Stream] = true
	}
	if !l.publish(m.Cut.Certificate) {
		return lifetimes{}, fsapi.Unsupported
	}
	present := maps.Clone(l.known) // by the slots alone
	var origins map[record.OriginStream][]record.Launch
	for _, sc := range m.Sources {
		if sc.Last == nil {
			continue
		}
		if origins == nil && !slots[sc.Stream] && endsSlot(sc.Last.Kind) {
			var err error
			if origins, err = journalOrigins(retired); err != nil {
				return lifetimes{}, err
			}
		}
		if !l.source(*sc.Last, slots[sc.Stream], origins, present) {
			return lifetimes{}, fsapi.Unsupported
		}
	}
	return l, nil
}

// slot takes one slot of the cut. The launch that staged the grant wrote
// the fragment, in its own journal. If it ended before the slot did, its
// successor wrote the rest into that same journal.
func (l lifetimes) slot(s record.SlotMapping) bool {
	if !l.publish(s.Grant) || !l.publish(s.Fragment) {
		return false
	}
	end := []record.NormalRef{s.Choice}
	if s.Result != nil {
		end = append(end, *s.Result)
	}
	for _, ref := range end {
		if !l.begin(ref.Creator) {
			return false
		}
	}
	return true
}

func endsSlot(kind uint16) bool {
	return kind == record.NormalChoiceKind || kind == record.NormalResultKind
}

// source takes the last frame of a journal in the cut. slots says that the
// cut has slots of this journal, present who wrote the latest slots.
//
// A choice or result ends a slot. If the cut has slots of the journal, they
// name its owner, and this frame may be a successor's. If not, its slot is
// older than the cut's: a launch with later slots there followed this one.
// Its owner is then the last launch in origins, and those before it ended.
// Without one there it counts as the writer's own journal, which refuses the
// cut if the writer has another.
func (l lifetimes) source(last record.NormalRef, slots bool, origins map[record.OriginStream][]record.Launch, present map[record.UUID][]record.Launch) bool {
	launch := last.Creator
	l.writers[last.Stream] = launch
	if !slices.Contains(l.known[launch.Node], launch) {
		l.known[launch.Node] = append(l.known[launch.Node], launch)
	}
	if last.Kind == record.NormalLifetimeReportKind { // stands in a predecessor's journal
		return true
	}
	if endsSlot(last.Kind) {
		if slots {
			return true
		}
		if now := present[launch.Node]; len(now) != 0 && !slices.Contains(now, launch) {
			l.ended[launch] = true
		}
		owners := origins[last.Stream]
		for _, origin := range owners {
			if origin != launch { // launch finished its last slot, or followed it
				l.ended[origin] = true
			}
		}
		if n := len(owners); n != 0 && owners[n-1] != launch {
			return l.own(journalUse{launch: owners[n-1]}, last.Stream.Journal)
		}
	}
	return l.bind(last)
}

func (l lifetimes) bind(ref record.NormalRef) bool {
	return l.own(journalUse{ref.Creator, ref.Kind == record.NormalAcceptanceKind && ref.Creator != l.sequencer}, ref.Stream.Journal)
}

func (l lifetimes) own(use journalUse, journal record.UUID) bool {
	if j, ok := l.journals[use]; ok {
		return j == journal
	}
	l.journals[use] = journal
	return true
}

// begin makes launch the present one of its node and ends the others.
func (l lifetimes) begin(launch record.Launch) bool {
	if l.ended[launch] {
		return false
	}
	for _, other := range l.known[launch.Node] {
		if other != launch {
			l.ended[other] = true
		}
	}
	l.known[launch.Node] = []record.Launch{launch}
	return true
}

// publish notes a frame that its creator wrote for the next publication.
func (l lifetimes) publish(ref record.NormalRef) bool {
	return l.begin(ref.Creator) && l.bind(ref)
}

// write is publish for an exact frame after the cut. Another launch than
// the last known writer needs a report in that stream first, which finish and
// handOver leave to verify. Any other change of writer within a stream is refused.
func (l lifetimes) write(ref record.NormalRef) bool {
	if w, ok := l.writers[ref.Stream]; ok && w != ref.Creator || !l.publish(ref) {
		return false
	}
	l.writers[ref.Stream] = ref.Creator
	return true
}
