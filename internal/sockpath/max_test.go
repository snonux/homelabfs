//go:build linux || freebsd

package sockpath

import (
	"testing"

	"golang.org/x/sys/unix"
)

// The constant of each build tag is the system's sun_path without its NUL.
func TestMaxIsSunPathWithoutNUL(t *testing.T) {
	if want := len(unix.RawSockaddrUnix{}.Path) - 1; Max != want {
		t.Fatalf("Max is %d, sun_path holds %d bytes and a NUL", Max, want)
	}
}
