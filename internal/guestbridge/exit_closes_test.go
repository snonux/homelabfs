package guestbridge

import (
	"maps"
	"testing"
)

// TestDropExitedCloses (jt4): a completed PROCESS_EXIT drops exactly the
// exiting process's close sequences, on every description, and keeps every
// other process's, including one whose id has the exiting id as a prefix.
func TestDropExitedCloses(t *testing.T) {
	closes := map[string]uint64{"d1:p": 1, "d2:p": 7, "d1:q": 2, "d2:pp": 3}
	dropExitedCloses(closes, "p")
	if want := map[string]uint64{"d1:q": 2, "d2:pp": 3}; !maps.Equal(closes, want) {
		t.Fatalf("after p exited: %v, want %v", closes, want)
	}
	dropExitedCloses(closes, "p")
	if len(closes) != 2 {
		t.Fatalf("a replayed exit dropped more: %v", closes)
	}
}
