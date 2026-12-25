package normalnode

import (
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/retention"
)

// The pin of B's copy of A's stream (r15 slice 4d-4g, part 3, slice 3c;
// docs/spec/Transactions/09-one-order-own-writes-recovery.md, item 4, P3). Only
// RoleConfig.runs reaches it, which no daemon sets.

// partnerPins are the pins that this node, as B, puts on its copy of stream.
func (r *Replication) partnerPins(record.OriginStream) []retention.Pin { return nil }
