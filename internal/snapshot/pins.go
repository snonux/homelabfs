package snapshot

import (
	"encoding/hex"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/retention"
)

// PinID is the retention holder name of a set's pins.
func PinID(set record.UUID) string { return "snapshot-set/" + hex.EncodeToString(set[:]) }

// Pins applies the pin rule of Backup-policy.md ("Pins of a set"): a set's
// pins are a function of its kind 24 CUT record and its latest kind 26
// record, and nothing else. cut is nil (or not a CUT record) when the set
// never reached CUT; latest is nil without a kind 26 record.
//
//	latest kind 26     SNAPSHOT pins      BACKUP pins
//	none (CUT exists)  at the CUT floors  none
//	REPLACE            none               at its Installed floors
//	DISCARD, RETIRE    none               none
func Pins(cut *Barrier, latest *BackupRelease) []retention.Pin {
	if cut == nil || cut.Phase != PhaseCut {
		return nil
	}
	if latest == nil {
		return pinsAt(retention.CategorySnapshot, cut.Set, cut.Floors)
	}
	if latest.Mode == ModeReplace {
		return pinsAt(retention.CategoryBackup, cut.Set, latest.Installed)
	}
	return nil
}

func pinsAt(c retention.Category, set record.UUID, floors []Floor) []retention.Pin {
	var out []retention.Pin
	for _, f := range floors {
		out = append(out, retention.Pin{Category: c, Stream: f.Stream, From: f.Floor, ID: PinID(set)})
	}
	return out
}
