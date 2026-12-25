package admin

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/sockpath"
)

// Listen and every Call refuse a path that is too long for a unix socket with
// its length and the limit, before they look at a disk (task il5): without
// that the answer was "bind: invalid argument".
func TestTooLongSocketPathIsRefusedWithItsLength(t *testing.T) {
	path := "/" + strings.Repeat("a", sockpath.Max)
	want := fmt.Sprintf("is too long: %d bytes, the limit on this system is %d", sockpath.Max+1, sockpath.Max)
	config := Config{SocketPath: path, NodeID: "n", VolumeID: "v", Generation: "g",
		Status: func(context.Context) (Status, error) { return Status{}, nil }, Audit: func(context.Context, Event) error { return nil }}
	_, listenErr := Listen(t.Context(), config)
	_, callErr := Call(t.Context(), path, Request{Version: 1, Operation: "status"})
	_, metricsErr := CallMetrics(t.Context(), path)
	for name, err := range map[string]error{"Listen": listenErr, "Call": callErr, "CallMetrics": metricsErr} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", name, err, want)
		}
	}
}
