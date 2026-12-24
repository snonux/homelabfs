package fencebroker

// InventoryGone makes every look refuse.
func (s *StoreRig) InventoryGone() { s.r.exec.inventoryErr = errGone }

// InventoryBack undoes InventoryGone.
func (s *StoreRig) InventoryBack() { s.r.exec.inventoryErr = nil }
