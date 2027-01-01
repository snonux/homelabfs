package daemoncli

import (
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// ledgerLevels are the percentages at which A's log says how full its ledger is.
var ledgerLevels = []int{50, 75, 90, 95, 100}

// What the log says at a level, and at the limit. The ledger never gives an entry back,
// so there is nothing to wait for (docs/design/Core-client-ledger.md). Only with transactions beside nameless end do its entries go, and the next view
// begins with room again (docs/spec/Transactions/23-no-end-of-the-ledger.md).
const (
	ledgerFilling = "the ledger of operation IDs and objects fills up: at the limit all writing on this volume ends and cannot be resumed; copy the data to a new volume before"
	ledgerFull    = "the ledger of operation IDs and objects is full: every write is refused for good, deletes too; neither a new authority nor a restart helps; the data can still be read"

	ledgerFillingRenewed = "the ledger of operation IDs and objects fills up: at the limit all writing on this volume stops. What A keeps for a node goes once that node is back and has it, and a takeover or a restart of the cluster gives room again"
	ledgerFullRenewed    = "the ledger of operation IDs and objects is full: every write is refused, deletes too. What A keeps for a node goes once that node is back and has it, and a takeover or a restart of the cluster gives room again; the data can still be read"
)

// ledgerMessage is what the log says of use at level.
func ledgerMessage(use logicalview.LedgerUse, level int) string {
	switch full := level == 100; {
	case full && use.Renewed:
		return ledgerFullRenewed
	case full:
		return ledgerFull
	case use.Renewed:
		return ledgerFillingRenewed
	}
	return ledgerFilling
}

// ledgerAgain is the percentage below which every level can be told again: what counts can fall with Renewed, and a second filling
// a week later is news. It is well below the first level, so that a use that goes up and down there is told once.
const ledgerAgain = 25

// ledgerLog tells each level once, until the use falls below ledgerAgain or there is another view. The dial loop alone uses it.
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
	if use.Percent() < ledgerAgain {
		l.told = 0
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
// at most five such lines for one filling, and none may be missing.
func (s *replicationServe) reportLedger() {
	use, view, ok := s.node.Replication().Ledger()
	if !ok {
		return
	}
	level := s.ledger.reached(view, use)
	if level == 0 {
		return
	}
	s.log.Warn(ledgerMessage(use, level), "percent", use.Percent(), "ids", use.IDs, "objects", use.Objects, "limit", use.Limit)
}
