package record

// ReportHoldings are what a node has of the journals of others, for S2 of a takeover (ReportHolds). It is no evidence
// and is stored nowhere: with it a controller finds which frames the other node of the pair lacks.
type ReportHoldings struct {
	Copies     []NormalRef `wire:"max=4096"` // the last frame of each copy that has one
	Selected   uint64      // the slot of the closure checkpoint, 0 for none
	Checkpoint []SourceCut `wire:"max=4096"` // and what that covers
}

// EncodeReportHoldings gives the canonical bytes of h.
func EncodeReportHoldings(h ReportHoldings) ([]byte, error) { return marshal(h) }

// DecodeReportHoldings takes exactly one.
func DecodeReportHoldings(data []byte) (h ReportHoldings, err error) {
	if err = unmarshal(data, &h, false); err != nil {
		return ReportHoldings{}, err
	}
	return h, nil
}
