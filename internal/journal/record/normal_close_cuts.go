package record

// normalCutsMinor is that of an OriginCloseReport with Cuts. A build before it refuses the frame as a version, so no
// takeover begins beside one (AsksLast).
const normalCutsMinor uint16 = 7

// closeCuts is what stands behind the payload of such a frame.
type closeCuts struct {
	Cuts []TornTail `wire:"min=1,max=4096,sort"`
}

// decodeWithCuts reads a report and the cut ends behind it.
func decodeWithCuts(body []byte) (any, error) {
	var in struct {
		Report OriginCloseReport
		Behind closeCuts
	}
	if err := unmarshal(body, &in, false); err != nil {
		return nil, err
	}
	in.Report.Cuts = in.Behind.Cuts
	return in.Report, validate(in.Report)
}
