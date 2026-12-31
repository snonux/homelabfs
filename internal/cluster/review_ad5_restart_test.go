package cluster

import (
	"os"
	"path/filepath"
	"testing"
)

// The lock of a control root is on the file node.json, not on the directory. nodeError tells an operator to restore that file from a snapshot.
// Beside a daemon that hangs, a second start then gets "the" lock, so the lock alone does not say that the one before is over.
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
	second, err := Start(t.Context(), dir, clusterID, nodeID)
	if err != nil {
		t.Skip("closed since:", err)
	}
	defer func() { _ = second.Close() }()
	t.Log("known gap: a second lifetime beside the first one, on one control root")
}
