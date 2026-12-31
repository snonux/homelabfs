package record

import (
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// VerifyJournalTxnGraphBehind is VerifyJournalTxnGraph for what the journals of an authority have
// behind start, a checkpoint inside of it (docs/spec/Transactions/12-a-checkpoint-while-a-runs.md,
// item 10). The graph has no frame of below its source cuts. A frame may name one of those, and
// the rules then see it as the start states it: a session with its floors, the affinity, the slot
// that the start is at. No transaction is open at a start, so all else that a transaction names
// lies behind it.
//
// The start does not say all, so less is checked than from the first frame on. Of a floor or a
// close the frame that it names as the one before is not known, only that its number is one that
// the session had: a successor repeats the sessions of the authorities before, one frame each, and
// the start does not say how far it had come. The recovery that proves the checkpoint holds the
// number against the last one. Nobody checks which copy of the affinity a bind names, any other
// dependency on a frame below, or that a session, a floor or the request number of an ordinary
// write is not one that was used below. The caller has to know the start by its digest, which holds
// its table of operations too: here only their number is looked at.
func VerifyJournalTxnGraphBehind(recovery NormalRecovery, frames map[NormalRef][]byte, start MixedClosureCheckpoint) error {
	from, err := belowStart(start, recovery.Authority)
	if err != nil {
		return err
	}
	return verifyJournalTxnGraph(recovery, frames, from)
}

// txnBelow is what a start inside an authority says of the frames up to its source cuts. A nil
// one is of a graph without a start: nothing is below it.
type txnBelow struct {
	cut      SelectedRef
	through  map[OriginStream]uint64
	opened   map[NormalRef]TxnSession     // by the frame that opened it
	floors   map[fsapi.SessionID][]uint64 // of each of them, with zero for none
	affinity TxnAffinity
	results  map[NormalRef]RequestID // the answers that no floor covers yet, by their frame in P
	used     map[UUID]bool           // the operations of the transactions that committed, and of the writes that took effect
}

func belowStart(start MixedClosureCheckpoint, a NormalAuthority) (*txnBelow, error) {
	m := start.Mixed
	hash, err := NormalAuthorityHash(a)
	if err != nil {
		return nil, err
	}
	if hash != start.Manifest.Authority || m.Version != 3 || m.Inside == nil || m.Place != start.Manifest.Cut || len(m.Open) > 0 {
		return nil, failure("normal graph behind a checkpoint that is no start inside an authority")
	}
	if !m.HasOperations() {
		return nil, failure("normal graph behind a start without its table of operations")
	}
	b := &txnBelow{cut: m.Place, through: map[OriginStream]uint64{}, opened: map[NormalRef]TxnSession{}, floors: map[fsapi.SessionID][]uint64{},
		affinity: TxnAffinity{Closure: start.Manifest.Closure, ManifestVersion: 1}, results: map[NormalRef]RequestID{}, used: map[UUID]bool{}}
	if len(m.Affinity) > 0 { // one operation for each member volume, the start has it whole or not at all
		for _, v := range a.Volumes {
			b.affinity.Members = append(b.affinity.Members, v.Volume)
		}
	}
	for _, s := range start.Manifest.Sources {
		b.through[s.Stream] = s.Through
	}
	for _, o := range m.Inside.Opened {
		i := slices.IndexFunc(m.Sessions, func(s MixedSession) bool { return s.Operation == o.Operation })
		if i < 0 {
			return nil, failure("normal graph behind a start that opened an unknown session")
		}
		s := m.Sessions[i]
		open := TxnSession{Principal: s.Principal, Anchor: s.Anchor, Nonce: s.Nonce, State: TxnSessionOpen, Credentials: s.Creds}
		b.opened[o.Frame], b.floors[txnSessionID(open)] = open, []uint64{0}
		for _, f := range s.Floors {
			b.floors[txnSessionID(open)] = append(b.floors[txnSessionID(open)], f.Floor)
		}
	}
	if m.Start == nil || len(m.Start.Evidence) != len(m.Answers) {
		return nil, failure("normal graph behind a start without the frames of its answers")
	}
	for i, a := range m.Answers {
		ref, err := NormalReference(m.Start.Evidence[i].Result)
		if err != nil {
			return nil, err
		}
		if b.has(ref) { // one of an authority before is in no floor of this one
			b.results[ref] = a.ID.Request
		}
	}
	for _, x := range m.Identities {
		b.used[x.Operation] = true
	}
	return b, nil
}

// fresh refuses a grant with the operation of a transaction that committed below the start, or of a write that
// took effect there. One that was declined may be asked for again under a successor. A repeat of a transaction that was
// refused or aborted is answered by its session, not by this.
func (b *txnBelow) fresh(graph map[NormalRef]NormalRecord) error {
	if b == nil {
		return nil
	}
	for _, r := range graph {
		if _, ok := grantOf(r); ok && b.used[r.Operation] {
			return failure("normal operation of below the start allocated another grant")
		}
	}
	return nil
}

// terminal puts the results of below the start that a floor from previous to next lists into
// numbers, and refuses one that is not of its range or is missing.
func (b *txnBelow) terminal(f TxnFloor, id fsapi.SessionID, numbers map[uint64]NormalRef) error {
	if b == nil {
		return nil
	}
	in := func(r RequestID) bool { return r.Session == id && r.Number > f.PreviousFloor && r.Number <= f.NewFloor }
	for _, ref := range f.Terminal {
		if !b.has(ref) {
			continue
		}
		if r, ok := b.results[ref]; !ok || !in(r) {
			return failure("normal transaction floor terminal result outside its range")
		}
		numbers[b.results[ref].Number] = ref
	}
	for _, r := range b.results {
		if in(r) && numbers[r.Number] == (NormalRef{}) {
			return failure("normal transaction floor misses a claimed number's result")
		}
	}
	return nil
}

// has reports whether ref lies below the start.
func (b *txnBelow) has(ref NormalRef) bool {
	return b != nil && ref.Sequence <= b.through[ref.Stream]
}

// outside refuses a graph with a frame of below the start.
func (b *txnBelow) outside(graph map[NormalRef]NormalRecord) error {
	for ref := range graph {
		if b.has(ref) {
			return failure("normal graph has a frame below its start")
		}
	}
	return nil
}

// without is the graph without what its frames name below the start.
func (b *txnBelow) without(graph []RecoveryNode) []RecoveryNode {
	graph = slices.Clone(graph)
	for i := range graph {
		if b != nil {
			graph[i].Dependencies = slices.DeleteFunc(slices.Clone(graph[i].Dependencies), b.has)
		}
	}
	return graph
}

// selected holds the name of a slot below the start against the start's own slot.
func (b *txnBelow) selected(ref SelectedRef) error {
	s, k := ref.Slot, b.cut.Slot
	if s.Authority != k.Authority || s.Sequencer != k.Sequencer || s.Serial > k.Serial || (s.Serial == k.Serial) != (ref == b.cut) {
		return failure("normal selected reference below the start is not of its slots")
	}
	return nil
}

// floor is what a frame below the start says of the session id, if one of its floors is floor.
func (b *txnBelow) floor(id fsapi.SessionID, floor uint64) (fsapi.SessionID, uint64) {
	if slices.Contains(b.floors[id], floor) {
		return id, floor
	}
	return fsapi.SessionID{}, 0
}

// session is the session that the frame ref opened, also below the start.
func (x txnIndex) session(ref NormalRef) TxnSession {
	if x.from.has(ref) {
		return x.from.opened[ref]
	}
	return payloadOf[TxnSession](x, ref)
}

// affinity is the affinity that the frame ref is a copy of, also below the start.
func (x txnIndex) affinity(ref NormalRef) TxnAffinity {
	if x.from.has(ref) {
		if ref.Kind != TxnAffinityKind {
			return TxnAffinity{}
		}
		return x.from.affinity
	}
	return payloadOf[TxnAffinity](x, ref)
}
