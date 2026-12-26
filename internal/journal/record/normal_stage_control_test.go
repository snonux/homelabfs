package record

import (
	"bytes"
	"testing"
)

func TestStageControlRoundTrip(t *testing.T) {
	header := ControlHeader{Authority: Hash{1}, Closure: UUID{1}, Sender: Launch{Node: UUID{2}, Incarnation: UUID{3}}, Receiver: Launch{Node: UUID{4}, Incarnation: UUID{5}}, Session: UUID{6}}
	req := StageRequest{Checkpoint: Hash{7}, Part: 1, Index: 0, Count: 1}
	raw, err := EncodeControl(NormalControl{Header: header, Payload: req})
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeControl(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got.Payload.(StageRequest) != req {
		t.Fatalf("%+v", got.Payload)
	}
	chunk := StageChunk{Checkpoint: Hash{7}, Part: 3, Artifact: "baseline", Index: 0, Length: 3, Code: 0, Data: []byte("abc")}
	raw, err = EncodeControl(NormalControl{Header: header, Payload: chunk})
	if err != nil {
		t.Fatal(err)
	}
	got, err = DecodeControl(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Payload.(StageChunk).Data, chunk.Data) {
		t.Fatalf("%+v", got.Payload)
	}
}

func TestStageControlRefusesAManifestWithAnArtifactName(t *testing.T) {
	header := ControlHeader{Authority: Hash{1}, Closure: UUID{1}, Sender: Launch{Node: UUID{2}, Incarnation: UUID{3}}, Receiver: Launch{Node: UUID{4}, Incarnation: UUID{5}}, Session: UUID{6}}
	_, err := EncodeControl(NormalControl{Header: header, Payload: StageRequest{Checkpoint: Hash{7}, Part: 1, Artifact: "baseline", Count: 1}})
	if err == nil {
		t.Fatal("a manifest request with an artifact name was encoded")
	}
}
