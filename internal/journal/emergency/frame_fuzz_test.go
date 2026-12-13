package emergency

import (
	"bytes"
	"testing"
)

// FuzzDecodeFrame checks that every accepted 2.x frame re-encodes to the
// exact input bytes, that its ref validates, and that a graph of that one
// frame never panics.
func FuzzDecodeFrame(f *testing.F) {
	for _, g := range frameGoldens {
		seedFixture(f, g.name)
	}
	for _, minor := range []uint16{Minor20, Minor21} {
		for _, kind := range []uint16{RecordMutation, RecordOrdinaryResult, RecordRequestClaim, 33, 35, 37, 38, RecordRetention, RecordSegmentOpen} {
			if b, err := EncodeFrame(inheritedFrame(f, kind, minor)); err == nil {
				f.Add(b)
			}
		}
	}
	f.Add([]byte(FrameMagic))
	f.Fuzz(func(t *testing.T, in []byte) {
		frame, err := DecodeFrame(in)
		if err != nil {
			return
		}
		out, err := EncodeFrame(frame)
		if err != nil || !bytes.Equal(out, in) {
			t.Fatalf("accepted frame did not round trip: %v", err)
		}
		if frame.Header.Kind != RecordSegmentSeal && (!structural(frame.Header.Kind) || frame.Header.Minor != Minor20) {
			if _, err := FrameRecordRef(frame, in); err != nil {
				t.Fatalf("ref of accepted frame: %v", err)
			}
		}
		_, _ = VerifyEmergencyGraph(GraphInput{Minor: frame.Header.Minor, Frames: [][]byte{in}})
	})
}
