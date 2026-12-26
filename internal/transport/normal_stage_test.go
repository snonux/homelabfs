package transport

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func TestStageControlTravelsOnBulk(t *testing.T) {
	req, _ := controlFrame(t, NormalControl, Bulk, record.StageRequest{Checkpoint: record.Hash{7}, Part: 1, Count: 1})
	if _, err := EncodeNormalFrame(req, 1<<20, runtimeCapability); err != nil {
		t.Fatal(err)
	}
	live, _ := controlFrame(t, NormalControl, Live, record.StageRequest{Checkpoint: record.Hash{7}, Part: 1, Count: 1})
	if _, err := EncodeNormalFrame(live, 1<<20, runtimeCapability); err == nil {
		t.Fatal("a StageRequest was encoded on the live class")
	}
	cancel, _ := controlFrame(t, NormalControl, Bulk, record.Cancel{Operation: uid(30)})
	if _, err := EncodeNormalFrame(cancel, 1<<20, runtimeCapability); err == nil {
		t.Fatal("a Cancel was encoded on the bulk class")
	}
}
