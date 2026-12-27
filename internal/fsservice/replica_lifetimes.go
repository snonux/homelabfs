package fsservice

import (
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// positions holds what the replayed history has used so far: the last
// sequence of each stream and the journal of each daemon lifetime. Both
// start from the cut and advance with each publication.
type positions struct {
	ends map[record.OriginStream]uint64
	lifetimes
}

func cutPositions(m record.ClosureCheckpoint) (positions, error) {
	l, err := cutLifetimes(m)
	if err != nil {
		return positions{}, err
	}
	pos := positions{ends: make(map[record.OriginStream]uint64), lifetimes: l}
	for _, sc := range m.Sources {
		pos.ends[sc.Stream] = sc.Through
	}
	return pos, nil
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
// journal at every start (serveRoles), so a node has as many as it had
// lifetimes, but one lifetime never has two: a second one would start with
// no earlier cut and could reuse a position. The launches of a node follow
// each other, so a publication of one ends all others known by then.
type lifetimes struct {
	journals map[record.Launch]record.UUID         // the one journal of a launch
	writers  map[record.OriginStream]record.Launch // who wrote the last known frame
	known    map[record.UUID][]record.Launch       // each node's launches so far
	ended    map[record.Launch]bool
}

// cutLifetimes takes from the cut what it proves about launches and
// journals. A cut that contradicts the rule is refused. Its slots give the
// order of the launches that wrote them. The other journals of a node
// stand there in no order of time: whichever launch publishes first after
// the cut is the present one, since all of them began before the cut.
func cutLifetimes(m record.ClosureCheckpoint) (lifetimes, error) {
	l := lifetimes{journals: make(map[record.Launch]record.UUID), writers: make(map[record.OriginStream]record.Launch),
		known: make(map[record.UUID][]record.Launch), ended: make(map[record.Launch]bool)}
	for _, s := range m.Slots {
		// The origin that staged the grant wrote the fragment. Its successor
		// may have written the choice, so the choice proves less.
		for _, ref := range []record.NormalRef{s.Grant, s.Fragment} {
			if !l.publish(ref.Creator, ref.Stream.Journal) {
				return lifetimes{}, fsapi.Unsupported
			}
		}
	}
	if c := m.Cut.Certificate; !l.publish(c.Creator, c.Stream.Journal) {
		return lifetimes{}, fsapi.Unsupported
	}
	for _, sc := range m.Sources { // after the slots: these end no launch
		if sc.Last == nil {
			continue
		}
		l.writers[sc.Stream] = sc.Last.Creator
		l.meet(sc.Last.Creator)
		if ownJournal(sc.Last.Kind) && !l.bind(sc.Last.Creator, sc.Stream.Journal) {
			return lifetimes{}, fsapi.Unsupported
		}
	}
	return l, nil
}

// ownJournal says that a frame of this kind lies in its creator's own
// journal. A successor also writes into the journals of its predecessors:
// its LifetimeReport, then DECLINEs (recovery.Machine.continueStream).
func ownJournal(kind uint16) bool {
	return kind != record.NormalLifetimeReportKind && kind != record.NormalChoiceKind
}

func (l lifetimes) bind(launch record.Launch, journal record.UUID) bool {
	if j, ok := l.journals[launch]; ok {
		return j == journal
	}
	l.journals[launch] = journal
	return true
}

func (l lifetimes) meet(launch record.Launch) {
	if !slices.Contains(l.known[launch.Node], launch) {
		l.known[launch.Node] = append(l.known[launch.Node], launch)
	}
}

// publish notes that launch has a frame in the next publication.
func (l lifetimes) publish(launch record.Launch, journal record.UUID) bool {
	if l.ended[launch] || !l.bind(launch, journal) {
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

// write is publish for an exact frame after the cut. Another launch than
// the last known writer needs a report in that stream first, which this
// replay does not read, so a change of writer within a stream is refused.
func (l lifetimes) write(ref record.NormalRef) bool {
	if w, ok := l.writers[ref.Stream]; ok && w != ref.Creator || !l.publish(ref.Creator, ref.Stream.Journal) {
		return false
	}
	l.writers[ref.Stream] = ref.Creator
	return true
}
