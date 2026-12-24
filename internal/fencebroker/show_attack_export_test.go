package fencebroker

// InventoryGone makes every look refuse.
func (s *StoreRig) InventoryGone() { s.r.exec.inventoryErr = errGone }
