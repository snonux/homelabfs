package cluster

import (
	"os"
	"path/filepath"
	"testing"
)

// nodeError tells an operator to restore node.json from a snapshot. Beside a daemon that hangs, the lock on the new file is free, but that on the
// directory is not: the lock alone says that the one before is over, for a start and for each offline command.
// (docs/reviews/REVIEW-ad5-restart.md)
func TestReviewRestartALockOnAReplacedIdentity(t *testing.T) {
	dir, clusterID, nodeID := newControl(t), testID(1), testID(2)
	first, err := Start(t.Context(), dir, clusterID, nodeID)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = first.Close() }()
	if second, err := Start(t.Context(), dir, clusterID, nodeID); err == nil {
		_ = second.Close()
		t.Fatal("two lifetimes at once")
	}
	name := filepath.Join(dir, "node.json")
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name+".new", raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(name+".new", name); err != nil {
		t.Fatal(err)
	}
	if second, err := Start(t.Context(), dir, clusterID, nodeID); err == nil {
		_ = second.Close()
		t.Error("a second lifetime beside the first one, on one control root")
	}
	if held, err := HoldNode(dir, nodeID); err == nil {
		_ = held.Close()
		t.Error("an offline command beside a daemon")
	}
	if held, err := HoldStopped(dir, nodeID); err == nil {
		_ = held.Close()
		t.Error("a rollback beside a daemon")
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	second, err := Start(t.Context(), dir, clusterID, nodeID)
	if err != nil {
		t.Fatal("behind the end of the first one: ", err)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
}
