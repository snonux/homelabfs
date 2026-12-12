package sequencer

import (
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// SeedCoverage installs durable coverage that restart recovery (R19,
// internal/recovery) verified: for example a restarted origin's continued
// stream under its successor holder, through the successor's last appended
// frame. Coverage is otherwise recorded only since this Machine started (see
// cover), so later barriers would name the old holder or omit the stream.
//
// A seed replaces the recorded entry of its stream only at an equal or longer
// prefix: a shorter one would mean durable bytes A already relies on are gone,
// and is refused STALE (seedOver); so is a different holder or Last at the same prefix. Each entry must be a well-formed prefix of an admitted
// origin's stream in this closure. The batch is all or nothing.
func (m *Machine) SeedCoverage(sources []record.SourceCoverage) error {
	for _, s := range sources {
		if !s.Holder.Incarnation.Valid() || s.Holder.Node != s.Stream.Origin || s.Through == 0 || s.Last.Stream != s.Stream || s.Last.Sequence != s.Through ||
			s.Stream.Cluster != m.config.Authority.Cluster || !slices.Contains(m.config.Authority.Admitted, s.Stream.Origin) {
			return reject(fsapi.Invalid, "malformed coverage seed")
		}
		if old, ok := m.covered[s.Stream]; ok {
			if err := seedOver(old, s); err != nil {
				return err
			}
		}
	}
	if m.covered == nil {
		m.covered = map[record.OriginStream]record.SourceCoverage{}
	}
	for _, s := range sources {
		m.covered[s.Stream] = s
	}
	return nil
}

// seedOver checks a seed against the recorded coverage of its stream. A
// shorter prefix is STALE. At the same Through the seed must equal the
// recorded entry (same holder and same Last): a different Last is two frames
// at one sequence, and a different holder at the same prefix cannot be a
// successor, because a successor always appends at least one LifetimeReport
// before it is seeded. Both are refused STALE. Incarnations are UUIDs with no
// order, so an older holder at a longer prefix is not detectable here; the
// caller seeds only from a verified recovery.
func seedOver(old, s record.SourceCoverage) error {
	switch {
	case s.Through < old.Through:
		return reject(fsapi.Stale, "coverage seed shorter than recorded coverage")
	case s.Through == old.Through && (s.Holder != old.Holder || s.Last != old.Last):
		return reject(fsapi.Stale, "coverage seed differs from recorded coverage at the same prefix")
	}
	return nil
}

// EndRevokedBarriers ends every barrier of a revoked origin lifetime, queued
// or dispatched, without DONE, and releases their closure leases. It is the
// R19 resolution of a barrier that was BarrierSynced but never attested when
// its origin restarted: the old lifetime's fsync already failed
// (BarrierBlocked), DONE to the old incarnation would be refused, and the
// durable NormalBarrier frame stays in the continued stream only as verified
// prefix (the successor's LifetimeReport lists no barrier frames). A barrier
// is nonmutating, so ending it changes no history; the successor's fsync
// issues a fresh barrier. It returns how many barriers were ended.
//
// Precondition, not enforced here: call it only after recovery.Install has
// made A expect the successor. Before that the old launch may still be the
// expected incarnation and its barrier could yet complete. A barrier whose
// lease.Release fails is kept and not counted; the caller may retry.
func (m *Machine) EndRevokedBarriers(old record.Launch) int {
	n := 0
	for lease, r := range m.barriers {
		if r.Launch == old && lease.Release() == nil {
			delete(m.barriers, lease)
			n++
		}
	}
	if b := m.barrier; b != nil && b.request.Launch == old && b.lease.Release() == nil {
		m.barrier = nil
		n++
	}
	return n
}
