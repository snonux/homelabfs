package fencebroker

import "git.buetow.org/homelabfs/internal/journal/record"

// PutIncidentOf is PutIncident with a text of its own.
func PutIncidentOf(s Store, vm record.UUID, detail string) error {
	return appendAudit(s, AuditRecord{Event: EventIncident, VM: vm, Detail: detail})
}

// OrdinalPath is the record of the last ordinal.
const OrdinalPath = ordinalPath

// InventoryFails lets each look at the inventory end with err.
func (s *StoreRig) InventoryFails(err error) { s.r.exec.inventoryErr = err }
