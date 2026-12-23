package admin

// HistoryLimit is one limit of a volume's history (task ec5). Growing
// commands stop at GrowthLimit; Limit is what a reopen enforces.
type HistoryLimit struct {
	Name        string `json:"name"` // operations, frames, bytes, segments or reservations
	Use         int64  `json:"use"`
	GrowthLimit int64  `json:"growth_limit"`
	Limit       int64  `json:"limit"`
}

// HistoryUse shows how far a volume is from refusing writes. FirstLimit names
// the limit closest to its GrowthLimit. The unreclaimable orphans are removed
// files whose space no journal frame can give back before a trim.
type HistoryUse struct {
	Limits                   []HistoryLimit `json:"limits"`
	FirstLimit               string         `json:"first_limit"`
	UnreclaimableOrphans     int            `json:"unreclaimable_orphans"`
	UnreclaimableOrphanBytes int64          `json:"unreclaimable_orphan_bytes"`
}
