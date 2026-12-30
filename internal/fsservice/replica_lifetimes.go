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
	// last has the frame at the end of each stream, and prior that of an origin's
	// journal before the present publication.
	last, prior map[record.OriginStream]record.NormalRef
	// since has for each journal of an origin the certificate of its last known
	// slot. The launch that wrote the result behind it ended later, so A's seal of
	// that end lies behind it too. If no slot is known, it is the cut's (from).
	since map[record.OriginStream]record.NormalRef
	from  record.NormalRef
	later record.NormalRef // A's last frame in the cut, if this node has no older one
	// moved has the changes of the present publication that verify must prove.
	moved map[record.OriginStream]verify.Handover
	// genesis: the history starts with slot 1, the only slot that has none before it.
	genesis bool
	lifetimes
}

// owners are the launches of the slots in one journal, in their order.
type owners []record.Launch

func (o owners) add(l record.Launch) owners {
	if n := len(o); n != 0 && o[n-1] == l {
		return o
	}
	return append(o, l)
}

// endWith says that l may have written the last slot's end: it is the last owner,
// or a launch that finished that slot and owns none. One before the last had ended.
func (o owners) endWith(l record.Launch) bool {
	i := slices.Index(o, l)
	return i < 0 || i == len(o)-1
}

// journalOrigins names for each journal the launches that A gave grants to there.
// A successor's choice or result in it changes nothing about that. It notes the
// certificate of each journal's last slot in since.
func journalOrigins(retired logicalview.RetiredClaims, since map[record.OriginStream]record.NormalRef) (map[record.OriginStream]owners, error) {
	out := make(map[record.OriginStream]owners)
	if retired == nil {
		return out, nil
	}
	return out, retired(func(c logicalview.Claim) error {
		origin := c.Stage.Origin
		out[origin] = out[origin].add(c.Stage.OriginLaunch)
		if c.Evidence != nil {
			since[origin] = c.Evidence.Selected.Certificate
		}
		return nil
	})
}

func cutPositions(m record.ClosureCheckpoint, retired logicalview.RetiredClaims) (positions, error) {
	since := make(map[record.OriginStream]record.NormalRef)
	l, err := cutLifetimes(m, retired, since)
	if err != nil {
		return positions{}, err
	}
	pos := newPositions(l)
	pos.since, pos.from = since, m.Cut.Certificate
	for _, s := range m.Slots {
		since[s.Fragment.Stream] = s.Selection
	}
	for _, sc := range m.Sources {
		pos.ends[sc.Stream] = sc.Through
		if sc.Last != nil && sc.Stream == pos.from.Stream {
			pos.later = *sc.Last
		}
		if sc.Last != nil {
			pos.last[sc.Stream] = *sc.Last
		}
	}
	return pos, nil
}

func newPositions(l lifetimes) positions {
	return positions{ends: make(map[record.OriginStream]uint64), since: make(map[record.OriginStream]record.NormalRef),
		last: make(map[record.OriginStream]record.NormalRef), prior: make(map[record.OriginStream]record.NormalRef),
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
	p.ends[ref.Stream], p.last[ref.Stream] = ref.Sequence, ref
	return true
}

// grant notes the launch that A gave a slot in journal. It is the present one of
// its node, and that is its journal, also if it wrote nothing for the slot. If
// another launch wrote last there, the caller must have verify prove the change.
func (p positions) grant(launch record.Launch, journal record.OriginStream) bool {
	last, ok := p.last[journal]
	if !ok {
		last = record.NormalRef{Stream: journal, Sequence: p.ends[journal]}
	}
	p.prior[journal] = last
	if w, ok := p.writers[journal]; ok && w != launch {
		h := verify.Handover{Old: w, Next: launch, Last: p.ends[journal], Since: p.from, Later: p.later, Late: true}
		if cert, ok := p.since[journal]; ok {
			h.Since, h.Late = cert, false
		}
		p.moved[journal] = h
		p.writers[journal] = launch
	}
	return p.begin(launch) && p.own(journalUse{launch: launch}, journal.Journal)
}

// take uses one position for a frame of a publication.
func (p positions) take(ref record.NormalRef) bool {
	if ref.Sequence <= p.ends[ref.Stream] || !p.write(ref) {
		return false
	}
	p.ends[ref.Stream], p.last[ref.Stream] = ref.Sequence, ref
	return true
}

// lifetimes binds each launch to its one journal. The daemon opens a new
// journal at every start (serveRoles), or goes on in the one of the launch
// before it, behind its LifetimeReport. One lifetime never has two journals: a
// second one would start with no earlier cut and could reuse a position. The
// launches of a node follow each other, so a publication of one ends all others
// known by then.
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
// retired claims of the checkpoint have. They are read for every journal without
// a listed slot whose launch may have a successor, for the certificate of its last
// slot (since): a sync or a report at its end says nothing about that.
func cutLifetimes(m record.ClosureCheckpoint, retired logicalview.RetiredClaims, since map[record.OriginStream]record.NormalRef) (lifetimes, error) {
	l := newLifetimes(m.Cut.Certificate.Creator)
	slots := make(map[record.OriginStream]owners)
	for _, s := range m.Slots {
		if !l.slot(s) {
			return lifetimes{}, fsapi.Unsupported
		}
		slots[s.Fragment.Stream] = slots[s.Fragment.Stream].add(s.Fragment.Creator)
	}
	if !l.publish(m.Cut.Certificate) {
		return lifetimes{}, fsapi.Unsupported
	}
	present := maps.Clone(l.known) // by the slots alone
	var origins map[record.OriginStream]owners
	for _, sc := range m.Sources {
		if sc.Last == nil {
			continue
		}
		if origins == nil && slots[sc.Stream] == nil && (endsSlot(sc.Last.Kind) || sc.Last.Creator.Node != l.sequencer.Node) {
			var err error
			if origins, err = journalOrigins(retired, since); err != nil {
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

// source takes the last frame of a journal in the cut. slots are the owners of
// the cut's slots in this journal, present is who wrote the latest slots.
//
// A choice or result ends a slot. If the cut has slots of the journal, they
// name its owner, and this frame may be a successor's. If not, its slot is
// older than the cut's: a launch with later slots there followed this one.
// Its owner is then the last launch in origins, and those before it ended.
// Without one there it counts as the writer's own journal, which refuses the
// cut if the writer has another. A last frame of an owner that a later one
// followed contradicts the slots.
func (l lifetimes) source(last record.NormalRef, slots owners, origins map[record.OriginStream]owners, present map[record.UUID][]record.Launch) bool {
	launch := last.Creator
	l.writers[last.Stream] = launch
	if !slices.Contains(l.known[launch.Node], launch) {
		l.known[launch.Node] = append(l.known[launch.Node], launch)
	}
	if last.Kind == record.NormalLifetimeReportKind { // stands in a predecessor's journal
		return true
	}
	if endsSlot(last.Kind) {
		if slots != nil {
			return slots.endWith(launch)
		}
		if now := present[launch.Node]; len(now) != 0 && !slices.Contains(now, launch) {
			l.ended[launch] = true
		}
		owners := origins[last.Stream]
		if !owners.endWith(launch) {
			return false
		}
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
// grant leave to verify. Any other change of writer within a stream is refused.
func (l lifetimes) write(ref record.NormalRef) bool {
	if w, ok := l.writers[ref.Stream]; ok && w != ref.Creator || !l.publish(ref) {
		return false
	}
	l.writers[ref.Stream] = ref.Creator
	return true
}
