//go:build linux

package csicommand

import (
	"fmt"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/sockpath"
)

// The endpoint's limit is the system's (task il5): the longest path that fits
// is taken, one byte more is refused with its length and the limit.
func TestEndpointLengthIsTheSocketLimit(t *testing.T) {
	fits := "/" + strings.Repeat("e", sockpath.Max-1)
	if got, err := parseEndpoint("unix://" + fits); err != nil || got != fits {
		t.Fatalf("%d bytes: %q, %v", len(fits), got, err)
	}
	_, err := parseEndpoint("unix://" + fits + "e")
	want := fmt.Sprintf("--endpoint: the unix socket path %q is too long: %d bytes, the limit on this system is %d", fits+"e", sockpath.Max+1, sockpath.Max)
	if err == nil || err.Error() != want {
		t.Fatalf("%v, want %q", err, want)
	}
}
