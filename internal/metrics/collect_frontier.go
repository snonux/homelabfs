package metrics

import (
	"git.buetow.org/homelabfs/internal/journal/record"
)

// serialFrontiers are the per-volume slot cuts of a NormalFrontier.
var serialFrontiers = []struct {
	name string
	cut  func(record.NormalFrontier) *record.SelectedRef
}{
	{"commit", func(f record.NormalFrontier) *record.SelectedRef { return f.Selected }},
	{"visible", func(f record.NormalFrontier) *record.SelectedRef { return f.Visible }},
	{"installed", func(f record.NormalFrontier) *record.SelectedRef { return f.Installed }},
	{"checkpoint", func(f record.NormalFrontier) *record.SelectedRef { return f.Checkpoint }},
}

var gapPairs = [][2]string{{"commit", "visible"}, {"visible", "installed"}, {"installed", "checkpoint"}}

// collectFrontier emits the five frontiers and the origin durable sources
// from the node's records of this volume (Observability.md, "The five
// frontiers and origin durable sources").
func collectFrontier(b *builder, volume record.UUID, src *FrontierSource) {
	if src == nil {
		return
	}
	var recs []record.NormalFrontier
	for _, r := range src.Records {
		if r.Stream.Volume == volume {
			recs = append(recs, r)
		}
	}
	b.add(famAuthorityChanges, opMax, float64(src.AuthorityChanges))
	openSequences(b, src.Open, recs)
	serials := slotSerials(b, src, recs)
	for _, p := range gapPairs {
		from, okF := serials[p[0]]
		to, okT := serials[p[1]]
		if okF && okT {
			b.add(famGapSlots, opMax, float64(from)-float64(to), Label{"from", p[0]}, Label{"to", p[1]})
		}
	}
	sourceCoverage(b, recs)
}

// openSequences reports received/durable of each origin's open stream.
func openSequences(b *builder, open []record.OriginStream, recs []record.NormalFrontier) {
	for _, s := range open {
		var rec *record.NormalFrontier
		for i := range recs {
			if recs[i].Stream == s {
				rec = &recs[i]
			}
		}
		for _, f := range []string{"receipt", "durable"} {
			b.addOrigin(famFrontierKnown, s.Origin, opMin, boolValue(rec != nil), Label{"frontier", f})
		}
		if rec == nil {
			continue
		}
		b.addOrigin(famFrontierSeq, s.Origin, opMin, float64(rec.Received), Label{"frontier", "receipt"})
		b.addOrigin(famFrontierSeq, s.Origin, opMin, float64(rec.Durable), Label{"frontier", "durable"})
		b.addOrigin(famGapSequence, s.Origin, opSum, float64(rec.Received)-float64(rec.Durable))
	}
}

// slotSerials emits each cut's minimum serial over the records whose cut is
// known and belongs to the current authority and sequencer; any other record
// is ignored, and none leaves the value absent with known=0.
func slotSerials(b *builder, src *FrontierSource, recs []record.NormalFrontier) map[string]uint64 {
	out := map[string]uint64{}
	for _, sf := range serialFrontiers {
		found := false
		var low uint64
		for _, r := range recs {
			c := sf.cut(r)
			if c == nil || c.Slot.Authority != src.Authority || c.Slot.Sequencer != src.Sequencer {
				continue
			}
			if !found || c.Slot.Serial < low {
				low = c.Slot.Serial
			}
			found = true
		}
		b.add(famFrontierKnown, opMin, boolValue(found), Label{"frontier", sf.name})
		if found {
			out[sf.name] = low
			b.add(famFrontierSerial, opMin, float64(low), Label{"frontier", sf.name})
		}
	}
	return out
}

type coverageKey struct {
	stream record.OriginStream
	holder record.Launch
}

// sourceCoverage folds the records' SourceCoverage entries per (stream,
// holder), keeping the highest Through, then reports per origin the minimum
// and the entry count; it also counts distinct retained acceptances.
func sourceCoverage(b *builder, recs []record.NormalFrontier) {
	through := map[coverageKey]uint64{}
	acc := map[record.NormalRef]bool{}
	for _, r := range recs {
		for _, s := range r.Sources {
			k := coverageKey{s.Stream, s.Holder}
			through[k] = max(through[k], s.Through)
		}
		for _, a := range r.Acceptances {
			acc[a] = true
		}
	}
	for k, t := range through {
		b.addOrigin(famCoverageSeq, k.stream.Origin, opMin, float64(t))
		b.addOrigin(famCoverageStreams, k.stream.Origin, opSum, 1)
	}
	if len(recs) > 0 {
		b.add(famAcceptances, opMax, float64(len(acc)))
	}
}
