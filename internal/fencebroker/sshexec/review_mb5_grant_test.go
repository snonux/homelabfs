package sshexec

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
)

// A stopped guest is down, whatever is left of a start or a stop refuses, and nothing of that lasts longer than its cause.
func TestReviewDownIsWhatTheGuardAsks(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t)
	f.does(f.args...)
	allow, err := codec.DecodeAllowlist(f.list)
	if err != nil {
		t.Fatal(err)
	}
	down := func() error { return isDown(t.Context(), f.h.client, allow.Targets[0]) }
	if err := down(); err != nil {
		t.Fatal("a stopped guest: ", err)
	}
	row, ps := f.h.get("vms/hfs-test0"), f.h.get("processes")
	f.h.put("processes", ps+" 5000 /bin/sh /usr/local/sbin/vm _run hfs-test0\n")
	if down() == nil {
		t.Error("a start that has no bhyve yet")
	}
	f.h.put("processes", ps)
	f.h.put("vms/hfs-test0", "hfslab bhyveload 2 2G - No Locked (f2)")
	if down() == nil {
		t.Error("locked")
	}
	f.h.put("vms/hfs-test0", row)
	other := allow.Targets[0]
	other.Disks = nil
	if isDown(t.Context(), f.h.client, other) == nil {
		t.Error("other disks")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := isDown(ctx, f.h.client, allow.Targets[0]); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
	if err := down(); err != nil {
		t.Fatal("it does not go away: ", err)
	}
}
