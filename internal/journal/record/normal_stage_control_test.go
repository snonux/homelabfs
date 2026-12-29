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

// A piece lies inside its 4 MiB chunk, and only an OK one has a place there.
func TestStageChunkOffset(t *testing.T) {
	header := ControlHeader{Authority: Hash{1}, Closure: UUID{1}, Sender: Launch{Node: UUID{2}, Incarnation: UUID{3}}, Receiver: Launch{Node: UUID{4}, Incarnation: UUID{5}}, Session: UUID{6}}
	for _, tc := range []struct {
		name   string
		offset uint32
		code   uint16
		data   int
		good   bool
	}{
		{"first", 0, 0, 3, true},
		{"empty part", 0, 0, 0, true},
		{"last byte", ClosureChunkSize - 1, 0, 1, true},
		{"not held", 0, 1, 0, true},
		{"over the end", ClosureChunkSize - 1, 0, 2, false},
		{"at the end", ClosureChunkSize, 0, 1, false},
		{"offset near overflow", ^uint32(0), 0, 2, false},
		{"empty behind the start", 1, 0, 0, false},
		{"not held behind the start", 1, 1, 0, false},
	} {
		chunk := StageChunk{Checkpoint: Hash{7}, Part: 3, Artifact: "baseline", Offset: tc.offset, Length: 9 << 20, Code: tc.code, Data: make([]byte, tc.data)}
		raw, err := EncodeControl(NormalControl{Header: header, Payload: chunk})
		if (err == nil) != tc.good {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if err != nil {
			continue
		}
		got, err := DecodeControl(raw)
		if err != nil || got.Payload.(StageChunk).Offset != tc.offset {
			t.Fatalf("%s: %+v, %v", tc.name, got.Payload, err)
		}
	}
}

func TestStageControlRefusesAManifestWithAnArtifactName(t *testing.T) {
	header := ControlHeader{Authority: Hash{1}, Closure: UUID{1}, Sender: Launch{Node: UUID{2}, Incarnation: UUID{3}}, Receiver: Launch{Node: UUID{4}, Incarnation: UUID{5}}, Session: UUID{6}}
	_, err := EncodeControl(NormalControl{Header: header, Payload: StageRequest{Checkpoint: Hash{7}, Part: 1, Artifact: "baseline", Count: 1}})
	if err == nil {
		t.Fatal("a manifest request with an artifact name was encoded")
	}
}
