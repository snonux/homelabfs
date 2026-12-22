//go:build linux

package nodemount

import (
	"net/netip"
	"testing"
)

// Clear works without the view's port, so a mount of the server counts unless
// another view's record explains its port.
func TestClear(t *testing.T) {
	server := netip.MustParseAddr("10.9.0.1")
	leaked := func(options ...string) mountEntry {
		return mountEntry{ID: 7, Device: "0:30", Root: "/", Target: "/elsewhere", FSType: "nfs", Source: "10.9.0.1:/", SBOptions: options}
	}
	for name, c := range map[string]struct {
		change func(*rig)
		reason string
	}{
		"nothing mounted":              {func(*rig) {}, ""},
		"other view mounted":           {func(r *rig) { r.stage(1) }, ""},
		"other server":                 {func(r *rig) { x := leaked("port=1"); x.Source = "10.9.0.2:/"; r.other = []mountEntry{x} }, ""},
		"other server's superblock":    {func(r *rig) { r.alive = []superblock{{netip.MustParseAddr("10.9.0.2"), 1}} }, ""},
		"unrecorded mount":             {func(r *rig) { r.other = []mountEntry{leaked("port=1")} }, "older-mount"},
		"beside another view's":        {func(r *rig) { r.stage(1); r.other = []mountEntry{leaked("port=1")} }, "older-mount"},
		"unrecorded, port not shown":   {func(r *rig) { r.stage(1); r.other = []mountEntry{leaked("rw")} }, "older-mount"},
		"unrecorded superblock":        {func(r *rig) { r.alive = []superblock{{server, port}} }, "superblock-alive"},
		"other view's late superblock": {func(r *rig) { r.stage(1); r.alive = []superblock{{server, port}} }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			bubble(t, func(t *testing.T, r *rig) {
				c.change(r)
				err := r.m.Clear("vol-b", "other")
				if c.reason != "" {
					wantReason(t, err, CodeUnavailable, c.reason)
				} else if err != nil {
					t.Fatal(err)
				}
			})
		})
	}
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		wantReason(t, r.m.Clear("vol-a", "music-writer"), CodeUnavailable, "older-mount")
		if _, err := r.unmount(1); err != nil {
			t.Fatal(err)
		}
		if err := r.m.Clear("vol-a", "music-writer"); err != nil {
			t.Fatal(err)
		}
	})
}
