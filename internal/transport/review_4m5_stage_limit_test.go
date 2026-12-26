package transport

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The daemon's replication-serve limits (internal/daemoncli/replserve.go):
// Message 1 MiB, Bytes 4 MiB. E5 chunks are 4 MiB.
const (
	daemonMessage = 1 << 20
	daemonBytes   = 4 << 20
)

func TestReview4m5AFourMiBChunkDoesNotFitTheDaemonMessage(t *testing.T) {
	chunk := record.StageChunk{Checkpoint: record.Hash{7}, Part: 3, Artifact: "baseline", Index: 0, Length: 4_194_304, Code: 0, Data: make([]byte, 4_194_304)}
	f, body := controlFrame(t, NormalControl, Bulk, chunk)
	if _, err := EncodeNormalFrame(f, MaxMessage, runtimeCapability); err != nil {
		t.Fatalf("a 4 MiB StageChunk does not encode even at MaxMessage: %v (body %d)", err, len(body))
	}
	if _, err := EncodeNormalFrame(f, daemonMessage, runtimeCapability); err == nil {
		t.Fatalf("a 4 MiB StageChunk encoded under the daemon's 1 MiB message limit (body %d)", len(body))
	}
	if uint64(HeaderSize)+uint64(len(body)) <= daemonBytes {
		t.Fatalf("a 4 MiB StageChunk fits the daemon's 4 MiB byte budget: frame %d", HeaderSize+len(body))
	}
}

func TestReview4m5AStageChunkJustOverOneMiBDoesNotFit(t *testing.T) {
	n := daemonMessage // payload alone already exceeds Message once headers are added
	chunk := record.StageChunk{Checkpoint: record.Hash{7}, Part: 3, Artifact: "baseline", Index: 0, Length: uint64(n), Code: 0, Data: make([]byte, n)}
	f, _ := controlFrame(t, NormalControl, Bulk, chunk)
	if _, err := EncodeNormalFrame(f, daemonMessage, runtimeCapability); err == nil {
		t.Fatal("a StageChunk whose data is 1 MiB encoded under the daemon's 1 MiB message limit")
	}
}
