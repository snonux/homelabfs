package transport

import (
	"bytes"
	"testing"
)

// The first upgraded endpoint in an existing pair must keep the original
// greeting. Closing a bulk connection must leave its control binding intact.
func TestReviewM15RollingPeer(t *testing.T) {
	for _, dial := range []bool{false, true} {
		t.Run(map[bool]string{false: "accept", true: "dial"}[dial], func(t *testing.T) {
			x, y := normalConfig(t, 2, 15), normalConfig(t, 3, 15)
			x.VersionGate = true
			a, b := endpoint(t, x), endpoint(t, y)
			if !dial {
				a, b = b, a
			}
			control, other := connect(t, a, b, Control)
			bulk, data := connect(t, a, b, Bulk)
			if !dial {
				a, b = b, a
				control, bulk = other, data
			}
			id := control.Info().Session
			if b.versions != nil || !bytes.Equal(bulk.NormalDescriptor(), control.NormalDescriptor()) {
				t.Fatal("gate changed the other endpoint or the bulk descriptor")
			}
			if err := bulk.Close(); err != nil {
				t.Fatal(err)
			}
			if d, ok := a.versions.Bound(y.Identity, id); !ok || d.Features != 15 {
				t.Fatalf("lost binding after bulk close: %+v %v", d, ok)
			}
			if err := control.Close(); err != nil {
				t.Fatal(err)
			}
			if _, ok := a.versions.Bound(y.Identity, id); ok {
				t.Fatal("control close left a binding")
			}
		})
	}
}
