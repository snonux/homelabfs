package transport

import "testing"

// FINDING: a connection that this node has closed is watched no more, and the kernel goes on
// sending what it had, by whatever way it has then.
func TestReviewPR3ClosedConnectionSendsNothingInClear(t *testing.T) { pr3Escapes(t, "closed") }
