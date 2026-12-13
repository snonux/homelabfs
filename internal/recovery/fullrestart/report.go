package fullrestart

import (
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/evidence"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// report builds and encodes the RC04 evidence report into s. Unknown values
// stay unknown: the promise, selected cuts and request identities are not
// survey inputs here, and the issued frontier is known only from a proven
// ledger frontier of a complete survey.
func (c *Coordinator) report(s *Status, in selection.Input, origins []evidence.Origin, exclusions []evidence.Exclusion, now time.Time) {
	complete := len(s.Missing) == 0 && len(s.Unexcluded) == 0
	ein := evidence.Input{Observer: c.cfg.Observer, ObservedAt: now, Blocked: s.State == Blocked, Reasons: s.Reasons,
		Origins: origins, Exclusions: exclusions, UnknownFrontier: !complete || in.Frontier.Basis == selection.FrontierUnproven}
	for i, p := range c.cfg.Predecessors {
		a := p.Authority
		if i == 0 {
			ein.Cluster, ein.Closure = a.Cluster, a.Closure
		}
		ein.Authorities = append(ein.Authorities, a)
		issued := evidence.Issued{Sequencer: a.Sequencer}
		if !ein.UnknownFrontier {
			through, continuous := in.Frontier.Through, in.Frontier.Basis == selection.FrontierSealedLedger
			issued.IssuedThrough, issued.Continuous = &through, &continuous
		}
		ein.Issued = append(ein.Issued, issued)
		for _, v := range a.Volumes {
			ein.Selected = append(ein.Selected, evidence.Selected{Volume: v.Volume})
		}
	}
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
