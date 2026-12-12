package sequencer

import (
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
// fresh (no slot, queue, barrier or recorded coverage), else STALE. The batch
// is all or nothing.
//
// The trusted cut is not seeded here: grants of the successor authority start
// at serial 1 with no predecessor, so the successor's verifier starts with no
// trusted cut, and verify.Trust refuses a cut of a predecessor authority.
func (m *Machine) SeedReplacedA(predecessors []record.NormalAuthority, sources []record.SourceCoverage) error {
	if len(predecessors) == 0 {
		return reject(fsapi.Invalid, "replaced A seed without predecessor")
	}
	a := m.config.Authority
	for _, p := range predecessors {
		if p.Cluster != a.Cluster || p.RecoveryGeneration != a.RecoveryGeneration {
			return reject(fsapi.Invalid, "predecessor of another cluster or recovery generation")
		}
		if p.Sequencer == a.Sequencer {
			return reject(fsapi.Invalid, "sequencer is continuous, not replaced")
		}
	}
	if m.slot != nil || len(m.queued) != 0 || len(m.barriers) != 0 || m.barrier != nil || len(m.covered) != 0 {
		return reject(fsapi.Stale, "replaced A seed of a machine that already has history")
	}
	longest := map[record.OriginStream]record.SourceCoverage{}
	var order []record.OriginStream
	for _, s := range sources {
		if s.Holder.Node != s.Stream.Origin {
			continue
		}
		old, ok := longest[s.Stream]
		switch {
		case !ok:
			order = append(order, s.Stream)
		case s.Through < old.Through:
			continue
		case s.Through == old.Through && (s.Holder != old.Holder || s.Last != old.Last):
			return reject(fsapi.Stale, "two recovered coverage entries at one prefix")
		}
		longest[s.Stream] = s
	}
	seed := make([]record.SourceCoverage, 0, len(order))
	for _, s := range order {
		seed = append(seed, longest[s])
	}
	return m.SeedCoverage(seed)
}
