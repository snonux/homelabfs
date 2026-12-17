//go:build !linux

package nfsfront

import (
	"net"
	"testing"
)

// receiveQueue is measured on Linux only; elsewhere the wire check of
// TestRevokeCutsStalledReader is skipped.
func receiveQueue(t *testing.T, _ net.Conn) int {
	t.Helper()
	t.Skip("receive queue size is read on Linux only")
	return 0
}
