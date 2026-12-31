package workstats

import "testing"

func TestCountersAndSub(t *testing.T) {
	before := Read()
	Hashed(10)
	HashedPayload(5)
	Encoded(7)
	RecordRead(100)
	RecordRead(20)
	Visited(3)
	IndexRecords(4)
	FrameRead()
	FrameDecoded()
	FrameDecoded()
	got := Read().Sub(before)
	want := Snapshot{HashedBytes: 15, PayloadHashedBytes: 5, EncodedBytes: 7, RecordsRead: 2, RecordBytesRead: 120, Visited: 3, IndexRecords: 4, FramesRead: 1, FramesDecoded: 2}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	if (Read().Sub(Read()) != Snapshot{}) {
		t.Fatal("no work between two reads must count zero")
	}
}
