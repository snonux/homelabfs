package sequencer

import (
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// SeedReplacedA seeds a freshly started Machine on a replaced A, after a crash
// transition (er3) installed its successor authority. It is the R04 leftover
// of recovery/doc.go: under 7r3 A is continuous and never re-seeded; a
// replaced A starts with no recorded coverage, so its first barriers would
// omit every origin stream behind the recovered cut.
//
// predecessors are the authorities the transition replaced. Each must share
// the cluster and recovery generation of the installed authority, and none
// may name the installed sequencer launch: a continuous A uses SeedCoverage.
// sources is the installed NormalRecovery's source coverage. Only origin-held
// prefixes (Holder.Node == Stream.Origin) are origin coverage; a copy held by
// the new pair is retention and is skipped. Per stream the longest prefix is
// kept; two different entries at one prefix are STALE. The Machine must be
// fresh (no prior transfer, slot, queue, barrier or recorded coverage), else STALE, except
// that an identical re-seed (same predecessors and entries, nothing changed
// since) is accepted as a no-op, so an I3 retry completes. The batch is all
// or nothing.
//
// The trusted cut is not seeded here: grants of the successor authority start
// at serial 1 with no predecessor, so the successor's verifier starts with no
// trusted cut, and verify.Trust refuses a cut of a predecessor authority.
func (m *Machine) SeedReplacedA(predecessors []record.NormalAuthority, sources []record.SourceCoverage) error {
	preds, err := m.replacedPredecessors(predecessors)
	if err != nil {
		return err
	}
	seed, err := longestOriginCoverage(sources)
	if err != nil {
		return err
	}
	if m.transfer != nil || m.slot != nil || len(m.queued) != 0 || len(m.barriers) != 0 || m.barrier != nil || m.runs.any() || m.runs.gave() {
		return reject(fsapi.Stale, "replaced A seed of a machine that already has history")
	}
	// A recovery with only copies still installed its predecessors.
	if m.replaced != nil || len(m.covered) != 0 {
		if m.replaced.same(preds, seed, m) {
			return nil // an identical retry (I3 after a lost answer)
		}
		return reject(fsapi.Stale, "replaced A seed of a machine that already has history")
	}
	if err := m.SeedCoverage(seed); err != nil {
		return err
	}
	m.replaced = &replacedSeed{predecessors: preds, seed: seed, next: m.config.Ledger.Next()}
	return nil
}

// replacedSeed is the accepted replaced-A seed. A re-seed is idempotent only
// while the Machine still holds exactly what the seed produced: the same
// predecessors and per-stream entries, coverage equal to the seed, and its
// ledger at the same position (no grant since).
type replacedSeed struct {
	predecessors []record.Hash
	seed         []record.SourceCoverage
	next         uint64
}

func (r *replacedSeed) same(preds []record.Hash, seed []record.SourceCoverage, m *Machine) bool {
	if r == nil || !slices.Equal(r.predecessors, preds) || !slices.EqualFunc(r.seed, seed, sameCoverage) ||
		m.config.Ledger.Next() != r.next || len(m.covered) != len(seed) {
		return false
	}
	for _, s := range seed {
		if c, ok := m.covered[s.Stream]; !ok || !sameCoverage(c, s) {
			return false
		}
	}
	return true
}

func sameCoverage(a, b record.SourceCoverage) bool {
	return a.Stream == b.Stream && a.Holder == b.Holder && a.Through == b.Through && a.Last == b.Last && slices.Equal(a.Dependencies, b.Dependencies)
}

// replacedPredecessors checks the predecessors and returns their hashes in
// order.
func (m *Machine) replacedPredecessors(predecessors []record.NormalAuthority) ([]record.Hash, error) {
	if len(predecessors) == 0 {
		return nil, reject(fsapi.Invalid, "replaced A seed without predecessor")
	}
	a := m.config.Authority
	out := make([]record.Hash, 0, len(predecessors))
	for _, p := range predecessors {
		if p.Cluster != a.Cluster || p.RecoveryGeneration != a.RecoveryGeneration {
			return nil, reject(fsapi.Invalid, "predecessor of another cluster or recovery generation")
		}
		if p.Sequencer == a.Sequencer {
			return nil, reject(fsapi.Invalid, "sequencer is continuous, not replaced")
		}
		h, err := record.NormalAuthorityHash(p)
		if err != nil {
			return nil, reject(fsapi.Invalid, "malformed predecessor authority")
		}
		out = append(out, h)
	}
	return out, nil
}

// longestOriginCoverage keeps origin-held entries only, the longest per
// stream in first-seen stream order; two different entries at one prefix are
// STALE.
func longestOriginCoverage(sources []record.SourceCoverage) ([]record.SourceCoverage, error) {
	type prefix struct {
		stream record.OriginStream
		end    uint64
	}
	seen := make(map[prefix]int)
	longest := map[record.OriginStream]record.SourceCoverage{}
	var order []record.OriginStream
	for i, s := range sources {
		if s.Holder.Node != s.Stream.Origin {
			continue
		}
		key := prefix{s.Stream, s.Through}
		if j, ok := seen[key]; ok && !sameCoverage(sources[j], s) {
			return nil, reject(fsapi.Stale, "two recovered coverage entries at one prefix")
		}
		seen[key] = i
		old, ok := longest[s.Stream]
		switch {
		case !ok:
			order = append(order, s.Stream)
		case s.Through <= old.Through:
			continue
		}
		longest[s.Stream] = s
	}
	seed := make([]record.SourceCoverage, 0, len(order))
	for _, s := range order {
		entry := longest[s]
		entry.Dependencies = slices.Clone(entry.Dependencies)
		seed = append(seed, entry)
	}
	return seed, nil
}
