package record

import "testing"

// The stage kinds have their own transcript alongside the original wire walk.
func TestReview4m5WireWalkIncludesStageKinds(t *testing.T) {
	if controlPayload(ControlStageRequestKind) == nil || controlPayload(ControlStageChunkKind) == nil {
		t.Fatal("kinds 32 and 33 are missing from controlPayload, so a hash change would not be justified")
	}
	if _, ok := controlPayload(ControlStageRequestKind).(StageRequest); !ok {
		t.Fatalf("kind 32 is %T", controlPayload(ControlStageRequestKind))
	}
	if _, ok := controlPayload(ControlStageChunkKind).(StageChunk); !ok {
		t.Fatalf("kind 33 is %T", controlPayload(ControlStageChunkKind))
	}
	if controlKind(StageRequest{}) != ControlStageRequestKind || controlKind(StageChunk{}) != ControlStageChunkKind {
		t.Fatal("stage payloads do not encode as kinds 32 and 33")
	}
}

func TestReview4m5StageChunkRefusesDataWhenNotOK(t *testing.T) {
	header := ControlHeader{Authority: Hash{1}, Closure: UUID{1}, Sender: Launch{Node: UUID{2}, Incarnation: UUID{3}}, Receiver: Launch{Node: UUID{4}, Incarnation: UUID{5}}, Session: UUID{6}}
	_, err := EncodeControl(NormalControl{Header: header, Payload: StageChunk{Checkpoint: Hash{7}, Part: 3, Artifact: "baseline", Code: 1, Data: []byte("x")}})
	if err == nil {
		t.Fatal("a NOT_HELD StageChunk with data was encoded")
	}
}
