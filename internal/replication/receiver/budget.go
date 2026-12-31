package receiver

import (
	"cmp"
	"maps"

	"git.buetow.org/homelabfs/internal/journal/segment"
)

// How many checkpoints an own stream takes (docs/spec/Replication-protocol.md,
// D7). Each instance has a budget of one eighth, and only a frame that fills
// the instance begins the next one with a fresh budget. A node that writes
// little of its own would so stop confirming for good, though nearly its whole
// stream is free. With Config.CheckpointLoan its checkpoints may go on above
// the budget, up to a part of the whole stream, and fill instances themselves
// (task sc5).

// loanShare is the part of the stream that the loan is: one 32nd. With the
// budgets, at most 5/32 of a stream are then checkpoints. One that a trim waits
// for is written also above that (writeCheckpoint).
//
// Only a trim gives the loan back, and what pins an instance keeps its part: the
// first snapshot record, say, that the record book does not hold (ownEvidencePins).
// A trim takes sealed instances only. With fewer than 56 instances what the last
// two borrowed can be all of it. Then checkpoints stop until this node writes, as
// without a loan. The default is 1024.
const loanShare = 32

// checkpointUse counts checkpoint frames and their bytes.
type checkpointUse struct{ frames, bytes int64 }

func (u checkpointUse) plus(o checkpointUse) checkpointUse {
	return checkpointUse{u.frames + o.frames, u.bytes + o.bytes}
}

// above is what u has over limit.
func (u checkpointUse) above(limit checkpointUse) checkpointUse {
	return checkpointUse{max(0, u.frames-limit.frames), max(0, u.bytes-limit.bytes)}
}

func (u checkpointUse) within(limit checkpointUse) bool {
	return u.above(limit) == checkpointUse{}
}

// instanceLimits returns the instance limits of l with the defaults filled in, or
// what an instance has when it is left early.
func instanceLimits(l segment.OriginLimits) (frames, bytes int64) {
	frames, bytes = int64(l.Instance.Segments), l.Instance.Bytes
	if frames == 0 {
		frames = 4096
	}
	if bytes == 0 {
		bytes = 64 << 20
	}
	if l.Roll > 0 {
		bytes = min(bytes, l.Roll)
	}
	return frames, bytes
}

// checkpointBudget returns the per-instance checkpoint ceiling: one eighth of
// the own stream's instance limit, rounded down, at least one frame (and one
// byte).
func checkpointBudget(l segment.OriginLimits) checkpointUse {
	frames, bytes := instanceLimits(l)
	return checkpointUse{max(1, frames/8), max(1, bytes/8)}
}

// checkpointLoan returns what all instances together may have above their
// budgets.
func checkpointLoan(l segment.OriginLimits) checkpointUse {
	frames, bytes := instanceLimits(l)
	instances := int64(l.Instances)
	if instances == 0 {
		instances = segment.MaxOriginInstances
	}
	return checkpointUse{instances * frames / loanShare, instances * bytes / loanShare}
}

// noteUse counts one checkpoint of the own stream. It is called for every
// retained one when the stream is read, so opening the same journal again
// renews no loan.
func (r *Receiver) noteUse(instance int, size int64) {
	if r.used == nil {
		r.used = map[int]checkpointUse{}
	}
	r.used[instance] = r.used[instance].plus(checkpointUse{1, size})
}

// forgetTrimmed drops the counts of instances that a trim released. What they had
// borrowed is given back anyway, since only retained instances are added up.
func (r *Receiver) forgetTrimmed(instances []segment.OriginInstance) {
	if len(instances) > 0 {
		maps.DeleteFunc(r.used, func(index int, _ checkpointUse) bool { return index < instances[0].Index })
	}
}

// budgetAllows reports whether a checkpoint of size bytes may be written.
func (r *Receiver) budgetAllows(size int64) bool {
	return r.budgetAllowsIn(r.cfg.Own.Instances(), size)
}

// budgetAllowsIn is budgetAllows for the instances of the own stream. A frame
// that will roll into a new instance meets a fresh budget.
func (r *Receiver) budgetAllowsIn(instances []segment.OriginInstance, size int64) bool {
	use, older := checkpointUse{1, size}, instances
	if n := len(instances); n > 0 {
		open := instances[n-1]
		frames, bytes := instanceLimits(r.cfg.OwnLimits)
		if open.Bytes > bytes { // not left early, for want of instances
			bytes = cmp.Or(r.cfg.OwnLimits.Instance.Bytes, 64<<20)
		}
		if !open.Sealed && open.Last-open.First+1 < uint64(frames) && size <= bytes-open.Bytes {
			use, older = use.plus(r.used[open.Index]), instances[:n-1]
		}
	}
	if use.within(r.budget) {
		return true
	}
	if !r.cfg.CheckpointLoan {
		return false
	}
	borrowed := use.above(r.budget)
	for _, in := range older {
		borrowed = borrowed.plus(r.used[in.Index].above(r.budget))
	}
	return borrowed.within(checkpointLoan(r.cfg.OwnLimits))
}
