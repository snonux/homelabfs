package fullrestart

import (
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/evidence"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// report builds and encodes the RC04 evidence report into s. Unknown values
// stay unknown: the promise, selected cuts, request identities and the
// report/equivalent refs are not survey inputs here. A sequencer launch's
// issued frontier is known only from a frontier its own ledger proved, in a
// complete survey. Authorities are listed once per hash, selected cuts once
// per volume and issued frontiers once per sequencer launch, however many
// predecessor authorities share them.
func (c *Coordinator) report(s *Status, in selection.Input, ledgers map[record.Launch]selection.Frontier, origins []evidence.Origin, exclusions []evidence.Exclusion, now time.Time) {
	complete := len(s.Missing) == 0 && len(s.Unexcluded) == 0
	ein := evidence.Input{Observer: c.cfg.Observer, ObservedAt: now, Blocked: s.State == Blocked, Reasons: s.Reasons,
		Origins: origins, Exclusions: exclusions, UnknownFrontier: !complete || in.Frontier.Basis == selection.FrontierUnproven, AcceptLoss: c.offer}
	c.authorityFields(&ein, complete, ledgers)
	ended := map[record.Launch]bool{}
	for _, x := range exclusions {
		ended[x.Launch] = x.Route != evidence.RouteNone
	}
	for i := range ein.Origins {
		if ended[ein.Origins[i].Launch] {
			lost := true
			ein.Origins[i].LostRAM = &lost
		}
	}
	for _, cov := range in.Sources {
		ein.Sources = append(ein.Sources, evidence.Source{Coverage: cov, Verified: true})
	}
	ein.Slots = slotsOf(s.Decision, in)
	b, digest, err := evidence.Encode(dedupe(ein))
	if err != nil {
		// The inputs are typed and every wait reason is set; an encode
		// failure is a bug, and the closure stays blocked without a report.
		s.State, s.Err = Blocked, err
		return
	}
	s.Report, s.ReportDigest = b, digest
}

// slotsOf lists every slot a selection block names, with its grant when
// the survey holds it. Its class and choice are unknown.
func slotsOf(d selection.Decision, in selection.Input) []evidence.Slot {
	grants := map[uint64]record.NormalRef{}
	for _, g := range in.Grants {
		grants[g.Serial] = g.Ref
	}
	seen := map[uint64]bool{}
	var out []evidence.Slot
	for _, b := range d.Blocks {
		if b.Serial == 0 || seen[b.Serial] {
			continue
		}
		seen[b.Serial] = true
		slot := evidence.Slot{Serial: b.Serial, Result: evidence.Indeterminate}
		if g, ok := grants[b.Serial]; ok {
			slot.Grant = &g
		}
		out = append(out, slot)
	}
	return out
}

// dedupe drops repeated source coverage (one holder may report a prefix
// twice, through several contributions).
func dedupe(in evidence.Input) evidence.Input {
	type key struct {
		stream record.OriginStream
		holder record.Launch
	}
	best := map[key]int{}
	var out []evidence.Source
	for _, s := range in.Sources {
		k := key{s.Coverage.Stream, s.Coverage.Holder}
		if i, ok := best[k]; ok {
			if s.Coverage.Through > out[i].Coverage.Through {
				out[i] = s
			}
			continue
		}
		best[k] = len(out)
		out = append(out, s)
	}
	in.Sources = out
	return in
}

// authorityFields lists each predecessor authority, sequencer launch and
// volume once.
func (c *Coordinator) authorityFields(ein *evidence.Input, complete bool, ledgers map[record.Launch]selection.Frontier) {
	hashes := map[record.Hash]bool{}
	sequencers := map[record.Launch]bool{}
	volumes := map[record.UUID]bool{}
	for i, p := range c.cfg.Predecessors {
		a := p.Authority
		if i == 0 {
			ein.Cluster, ein.Closure = a.Cluster, a.Closure
		}
		if h, err := record.NormalAuthorityHash(a); err != nil || !hashes[h] {
			hashes[h] = true
			ein.Authorities = append(ein.Authorities, a)
		}
		if !sequencers[a.Sequencer] {
			sequencers[a.Sequencer] = true
			issued := evidence.Issued{Sequencer: a.Sequencer}
			if f, ok := ledgers[a.Sequencer]; ok && complete {
				through, continuous := f.Through, f.Basis == selection.FrontierSealedLedger
				issued.IssuedThrough, issued.Continuous = &through, &continuous
			}
			ein.Issued = append(ein.Issued, issued)
		}
		for _, v := range a.Volumes {
			if !volumes[v.Volume] {
				volumes[v.Volume] = true
				ein.Selected = append(ein.Selected, evidence.Selected{Volume: v.Volume})
			}
		}
	}
}
