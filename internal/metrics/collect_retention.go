package metrics

import (
	"slices"
	"strconv"

	"git.buetow.org/homelabfs/internal/replication/delivery"
	"git.buetow.org/homelabfs/internal/retention"
)

var (
	stateNames = map[delivery.State]string{delivery.StateUnknown: "unknown", delivery.StateBehind: "behind",
		delivery.StateCurrent: "current", delivery.StateHole: "hole", delivery.StateConflict: "conflict",
		delivery.StateLost: "lost", delivery.StateUnavailable: "unavailable"}
	causeNames = map[delivery.Cause]string{delivery.CauseCheckpointBlocked: "checkpoint_blocked",
		delivery.CauseOffline: "offline", delivery.CauseReleased: "released"}
)

// collectRetention emits the retention, replica lag and capacity families
// (Observability.md, "Retention, replica lag and capacity").
func collectRetention(b *builder, src *RetentionSource) {
	if src == nil {
		return
	}
	streamFamilies(b, src.Report.Streams)
	reasonsAndPins(b, src.Report.Reasons, src.Input)
	for _, bl := range src.Report.Backlog {
		r := Label{"replica", bl.Replica.Node.String()}
		b.add(famBacklog, opSum, float64(bl.BytesBehind), r)
	}
	lagFamilies(b, src.Report.Lag)
	b.add(famSurveyKnown, opMax, boolValue(src.Input.Delivery.Survey != nil))
	if lv := src.Report.Backpressure.Level; lv >= retention.LevelAdmit && lv <= retention.LevelPause {
		for l := retention.LevelAdmit; l <= retention.LevelPause; l++ {
			b.add(famAdmissionLevel, opMax, boolValue(l == lv), Label{"level", l.String()})
		}
	}
	for _, q := range src.Input.Queues {
		r := Label{"replica", q.Replica.Node.String()}
		b.add(famQueueBytes, opSum, float64(q.Bytes), r)
		b.add(famQueueLimit, opSum, float64(q.Limit), r)
	}
	if c := src.Input.Capacity; c.Total > 0 {
		for _, f := range []struct {
			name string
			v    int64
		}{{"total", c.Total}, {"used", c.Used}, {"reserve", c.Reserve}, {"max_record", c.MaxRecord}, {"throttle_margin", c.ThrottleMargin}} {
			b.add(famDataset, opMax, float64(f.v), Label{"field", f.name})
		}
	}
}

// collectJournalsLeft emits one sample per bound that is known.
func collectJournalsLeft(b *builder, left *JournalsLeft) {
	if left == nil {
		return
	}
	add := func(limit string, n int) { b.add(famJournalsLeft, opMin, float64(n), Label{"limit", limit}) }
	add("streams", left.Streams)
	if left.CheckpointRoom != nil {
		add("checkpoint_room", *left.CheckpointRoom)
	}
}

// streamFamilies aggregates stream reports per origin. A stream with
// Oldest 0 retains no frame and contributes no oldest position or age.
func streamFamilies(b *builder, streams []retention.StreamReport) {
	for _, s := range streams {
		o := s.Stream.Origin
		if s.Oldest != 0 {
			b.addOrigin(famOldestSeq, o, opMin, float64(s.Oldest))
			b.addOrigin(famOldestAge, o, opMax, s.OldestAge.Seconds())
		}
		b.addOrigin(famRetained, o, opSum, float64(s.RetainedBytes))
		b.addOrigin(famReclaimable, o, opSum, float64(s.ReclaimableBytes))
		b.addOrigin(famBlocked, o, opSum, boolValue(s.Blocked))
	}
}

// reasonsAndPins counts reasons by category and pins by category. A pin
// category is reported (possibly 0) only when it was surveyed or holds pins;
// an unsurveyed empty category is unknown and absent.
func reasonsAndPins(b *builder, reasons []retention.Reason, in retention.Input) {
	for _, r := range reasons {
		b.add(famReasons, opSum, 1, Label{"category", r.Category.String()}, Label{"unknown", strconv.FormatBool(r.Unknown)})
	}
	for _, c := range in.Surveyed {
		b.add(famPins, opSum, 0, Label{"category", c.String()})
	}
	for _, p := range in.Pins {
		b.add(famPins, opSum, 1, Label{"category", p.Category.String()})
	}
}

// lagFamilies aggregates lag entries per (replica node, origin). Frames and
// bytes are absent for a group with any UNKNOWN entry: UNKNOWN is never a
// measured distance.
func lagFamilies(b *builder, lags []delivery.Lag) {
	for _, l := range lags {
		o, r := l.Stream.Origin, Label{"replica", l.Replica.Node.String()}
		if l.State == delivery.StateUnknown {
			b.poisonOrigin(famLagFrames, o, r)
			b.poisonOrigin(famLagBytes, o, r)
		} else {
			b.addOrigin(famLagFrames, o, opSum, float64(l.FramesBehind), r)
			b.addOrigin(famLagBytes, o, opSum, float64(l.BytesBehind), r)
		}
		if name, ok := stateNames[l.State]; ok {
			b.addOrigin(famLagStreams, o, opSum, 1, r, Label{"state", name})
		}
		for _, c := range slices.Compact(slices.Sorted(slices.Values(l.Causes))) {
			if name, ok := causeNames[c]; ok {
				b.addOrigin(famLagCauses, o, opSum, 1, r, Label{"cause", name})
			}
		}
	}
}
