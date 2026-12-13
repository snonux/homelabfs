package emergency

import (
	"bytes"
	"testing"
)

// TestAcceptanceEncodersAgree pins the frame codec's CheckpointAcceptance
// writer (EM05, kinds_acceptance.go) to the object codec's Encode (EM06,
// checkpoint_types.go): one value has one encoding wherever it is embedded,
// and the frame reader decodes the object codec's bytes back to the value.
func TestAcceptanceEncodersAgree(t *testing.T) {
	a := ckAcceptance()
	obj, err := a.Encode(Minor21)
	if err != nil {
		t.Fatal(err)
	}
	frame, err := a.encode(Minor21)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(obj, frame) {
		t.Fatalf("encoders disagree:\nobject %x\nframe  %x", obj, frame)
	}
	r := &reader{b: frame}
	if got := r.checkpointAcceptance(Minor21); r.err != nil || got != a {
		t.Fatalf("frame reader: %+v, %v", got, r.err)
	}
}
