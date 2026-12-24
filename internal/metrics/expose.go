package metrics

import (
	"slices"
)

// Exposition builds one volume's reply to the admin `metrics` operation: the
// text exposition of every family its snapshot supports, every series
// labelled with the volume, within the origin cap, the series budget and the
// reply bound (measured on the JSON reply envelope). It is pure: it reads only in, adds this scrape's dropped
// series to drops, and fails without changing drops when even the
// never-dropped health families exceed the reply bound.
func Exposition(in VolumeInput, drops *Drops, cfg Config) ([]byte, error) {
	if drops == nil {
		return nil, invalid("nil Drops")
	}
	if err := validateInput(in); err != nil {
		return nil, err
	}
	cfg = cfg.withDefaults()
	b := &builder{volume: in.Volume.String(), origins: in.Origins}
	collectHealth(b, in)
	collectReadiness(b, in.Recovery, in.ServingAdmitted, in.PhaseAge)
	collectAdminState(b, in)
	collectHistory(b, in)
	collectFrontier(b, in.Volume, in.Frontier)
	collectRetention(b, in.Retention)
	collectUsage(b, in.Usage)
	collectJournalsLeft(b, in.JournalsLeft)
	if err := collectPlacement(b, in.Volume, in.Placement); err != nil {
		return nil, err
	}
	fams, folded := b.finish(cfg.OriginCap)
	d := *drops
	d.OriginCap += folded
	fams = applyBudget(fams, cfg.SeriesBudget, &d.SeriesBudget)
	text, err := encodeWithin(b.volume, fams, cfg.ReplyBytes, &d)
	if err != nil {
		return nil, err
	}
	*drops = d
	return text, nil
}

func validateInput(in VolumeInput) error {
	if !in.Volume.Valid() {
		return invalid("volume UUID")
	}
	seen := map[[16]byte]bool{}
	for _, o := range in.Origins {
		if !o.Valid() || seen[o] {
			return invalid("origin set")
		}
		seen[o] = true
	}
	return nil
}

// droppedSeries is the series count of the dropped-series family, which is
// itself never dropped.
const droppedSeries = 3

// applyBudget drops whole families, last catalog entry first and never a
// health family, until the reply fits budget series.
func applyBudget(fams []Family, budget int, dropped *uint64) []Family {
	total := droppedSeries
	for _, f := range fams {
		total += len(f.Samples)
	}
	for total > budget {
		i := lastDroppable(fams)
		if i < 0 {
			break
		}
		n := len(fams[i].Samples)
		*dropped += uint64(n)
		total -= n
		fams = slices.Delete(fams, i, i+1)
	}
	return fams
}

func lastDroppable(fams []Family) int {
	for i := len(fams) - 1; i >= 0; i-- {
		if catalog[catalogIndex[fams[i].Name]].section != sectionHealth {
			return i
		}
	}
	return -1
}

// encodeWithin encodes fams plus the dropped-series family and drops more
// families until the reply envelope (EncodeAdminReply), which is what the
// 1 MiB bound applies to, fits limit bytes.
func encodeWithin(volume string, fams []Family, limit int, d *Drops) ([]byte, error) {
	for {
		text, err := Encode(withDropped(volume, fams, *d))
		if err != nil {
			return nil, err
		}
		if _, err := encodeAdminReply(text, limit); err == nil {
			return text, nil
		}
		i := lastDroppable(fams)
		if i < 0 {
			return nil, invalid("health families alone exceed the %d-byte reply bound", limit)
		}
		d.ReplyBound += uint64(len(fams[i].Samples))
		fams = slices.Delete(slices.Clone(fams), i, i+1)
	}
}

// withDropped inserts the dropped-series family at its catalog position.
func withDropped(volume string, fams []Family, d Drops) []Family {
	s := catalog[catalogIndex[famDropped]]
	f := Family{Name: s.name, Help: s.help, Type: s.typ}
	for _, r := range []struct {
		reason string
		n      uint64
	}{{"origin_cap", d.OriginCap}, {"reply_bound", d.ReplyBound}, {"series_budget", d.SeriesBudget}} {
		f.Samples = append(f.Samples, Sample{Labels: []Label{{"volume", volume}, {"reason", r.reason}}, Value: float64(r.n)})
	}
	out := make([]Family, 0, len(fams)+1)
	at := catalogIndex[famDropped]
	inserted := false
	for _, x := range fams {
		if !inserted && catalogIndex[x.Name] > at {
			out, inserted = append(out, f), true
		}
		out = append(out, x)
	}
	if !inserted {
		out = append(out, f)
	}
	return out
}
