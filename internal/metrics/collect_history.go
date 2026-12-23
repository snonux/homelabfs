package metrics

import "slices"

// historyLimits are the values of the limit label. A name outside them is
// not exposed, so a status row cannot grow the number of series.
var historyLimits = []string{"operations", "frames", "bytes", "segments", "reservations"}

// collectHistory repeats the history use of the volume's own status row
// (task ec5), so the metrics and the admin status cannot disagree. A row
// without one emits nothing: unknown is absent, not 0.
func collectHistory(b *builder, in VolumeInput) {
	if in.Admin == nil {
		return
	}
	for _, v := range in.Admin.Volumes {
		if v.VolumeID != in.Volume.String() || v.History == nil {
			continue
		}
		for _, l := range v.History.Limits {
			if !slices.Contains(historyLimits, l.Name) {
				continue
			}
			label := Label{"limit", l.Name}
			b.add(famHistoryUse, opMax, float64(l.Use), label)
			b.add(famHistoryGrowthLimit, opMax, float64(l.GrowthLimit), label)
			b.add(famHistoryLimit, opMax, float64(l.Limit), label)
			b.add(famHistoryFirstLimit, opMax, boolValue(l.Name == v.History.FirstLimit), label)
		}
		b.add(famUnreclaimableOrphans, opMax, float64(v.History.UnreclaimableOrphans))
		b.add(famUnreclaimableOrphanBytes, opMax, float64(v.History.UnreclaimableOrphanBytes))
	}
}
