package activation

import (
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/evidence"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// reasonOf maps a selection block to the RC04 wait reason of its report.
var reasonOf = map[selection.Reason]evidence.WaitReason{
	selection.ReasonContradiction:     evidence.Contradiction,
	selection.ReasonUnknownFrontier:   evidence.MissingReport,
	selection.ReasonMissingReport:     evidence.MissingReport,
	selection.ReasonUnknownSource:     evidence.MissingSource,
	selection.ReasonUnknownDependency: evidence.MissingDependency,
	selection.ReasonDoubtfulDisk:      evidence.MissingReport,
	selection.ReasonUnknownChoice:     evidence.UncertainResult,
}

// blocked builds the BlockedError of a closure whose selection is blocked:
// the recovery evidence report (recovery/evidence) names the wait reason,
// the origins without a sealed report and the unknown slots. The report is
// an observation; building it writes nothing.
func (c *Controller) blocked(v view, k em.ClosureKey, d selection.Decision) error {
	in := evidence.Input{Cluster: record.UUID(v.plan.Cluster), Closure: record.UUID(k.Closure), Blocked: true}
	if l, err := designatedLaunch(v.plan); err == nil {
		in.Observer = record.Launch{Node: record.UUID(l.Node), Incarnation: record.UUID(l.Incarnation)}
	}
	now := c.cfg.Now()
	in.ObservedAt = time.Unix(now.Seconds, int64(now.Nanoseconds)).UTC()
	for _, b := range d.Blocks {
		if r, ok := reasonOf[b.Reason]; ok && !slices.Contains(in.Reasons, r) {
			in.Reasons = append(in.Reasons, r)
		}
		switch {
		case b.Reason == selection.ReasonUnknownFrontier:
			in.UnknownFrontier = true
		case b.Reason == selection.ReasonMissingReport && b.Origin != (record.Launch{}):
			in.Origins = append(in.Origins, evidence.Origin{Launch: b.Origin, Report: evidence.Missing})
		case b.Serial != 0:
			in.Slots = append(in.Slots, evidence.Slot{Serial: b.Serial, Result: evidence.Indeterminate})
		}
	}
	if len(in.Reasons) == 0 {
		in.Reasons = []evidence.WaitReason{evidence.UncertainResult}
	}
	out := &BlockedError{Closure: k.Closure, Decision: d}
	rep, err := evidence.Build(in)
	if err != nil {
		return err
	}
	b, err := admin.EncodeRecoveryEvidence(rep)
	if err != nil {
		return err
	}
	out.Evidence, out.Report = rep, b
	return out
}
