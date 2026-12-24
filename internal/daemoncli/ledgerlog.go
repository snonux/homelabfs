package daemoncli

import (
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// ledgerLevels are the percentages at which A's log says how full its ledger is.
var ledgerLevels = []int{50, 75, 90, 95, 100}

// What the log says at a level, and at the limit. The ledger never gives an entry back,
// so there is nothing to wait for (docs/design/Core-client-ledger.md).
const (
	ledgerFilling = "the ledger of operation IDs and objects fills up: at the limit all writing on this volume ends and cannot be resumed; copy the data to a new volume before"
	ledgerFull    = "the ledger of operation IDs and objects is full: every write is refused for good, deletes too; neither a new authority nor a restart helps; the data can still be read"
)

// ledgerLog tells each level once in the lifetime of a view. The dial loop alone uses it.
type ledgerLog struct {
	view fsapi.UUID
	told int
}

// reached returns the highest level that use has reached and that was not told yet, or
// 0. The levels below it count as told: a view that starts high says so in one line.
func (l *ledgerLog) reached(view fsapi.UUID, use logicalview.LedgerUse) int {
	if view != l.view {
		*l = ledgerLog{view: view}
	}
	level := 0
	for _, p := range ledgerLevels {
		if use.Percent() >= p {
			level = p
		}
	}
	if level <= l.told {
		return 0
	}
	l.told = level
	return level
}

// reportLedger logs a new level of A's ledger. It passes faultLog's limit by: there are
// at most five such lines for one view, and none may be missing.
func (s *replicationServe) reportLedger() {
	use, view, ok := s.node.Replication().Ledger()
	if !ok {
		return
	}
	level := s.ledger.reached(view, use)
	if level == 0 {
		return
	}
	message := ledgerFilling
	if level == 100 {
		message = ledgerFull
	}
	s.log.Warn(message, "percent", use.Percent(), "ids", use.IDs, "objects", use.Objects, "limit", use.Limit)
}
