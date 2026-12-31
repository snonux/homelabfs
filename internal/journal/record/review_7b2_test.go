package record

import "testing"

// The word about A's own work goes over the wire up to selection.OwnKept (3), and never as selection.OwnDenied (4).
func TestReview7b2TheWordOfOwnWork(t *testing.T) {
	for own := range uint8(6) {
		raw, err := EncodeReportSaid(ReportSaid{Look: fixtureUUID(1), GivenUp: []Launch{{Node: fixtureUUID(2), Incarnation: fixtureUUID(3)}}, Own: own})
		if (err == nil) != (own <= 3) {
			t.Fatalf("%d: %v", own, err)
		}
		if err != nil {
			continue
		}
		if back, err := DecodeReportSaid(raw); err != nil || back.Own != own {
			t.Fatalf("%d: %+v, %v", own, back, err)
		}
	}
}
