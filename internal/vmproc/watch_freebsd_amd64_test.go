package vmproc

import (
	"context"
	"net/netip"
	"os"
	"strconv"
	"testing"
	"time"
)

// TestRealEnd watches the VM that runs now until its process has ended, and prints each
// change with its time. It fails at once if no tap has the VM's PID now. It only reads:
// somebody else ends the guest meanwhile. It needs
//
//	HOMELABFS_GUEST_VM=hfs-test0 HOMELABFS_GUEST_CLIENT=192.0.2.11 HOMELABFS_GUEST_END=again
//
// "again" wants another run after the end, as for a reboot; "gone" wants none.
// HOMELABFS_GUEST_WAIT is the time in seconds, 300 without it.
func TestRealEnd(t *testing.T) {
	end := os.Getenv("HOMELABFS_GUEST_END")
	if end == "" {
		t.Skip("HOMELABFS_GUEST_END names no end")
	}
	wait := 300
	if text := os.Getenv("HOMELABFS_GUEST_WAIT"); text != "" {
		n, err := strconv.Atoi(text)
		if err != nil {
			t.Fatal(err)
		}
		wait = n
	}
	client, err := netip.ParseAddr(os.Getenv("HOMELABFS_GUEST_CLIENT"))
	if err != nil || end != "again" && end != "gone" || wait < 1 || wait > 900 {
		t.Fatal("HOMELABFS_GUEST_CLIENT, _END or _WAIT:", err, end, wait)
	}
	o, err := New(os.Getenv("HOMELABFS_GUEST_VM"), client)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Duration(wait)*time.Second)
	defer cancel()
	begun := time.Now()
	w, err := newWatcher(ctx, o, end == "again", func(s string) { t.Logf("%8.3fs %s", time.Since(begun).Seconds(), s) })
	if err != nil {
		t.Fatal(err)
	}
	if err := w.follow(ctx, 100*time.Millisecond, 3*time.Second); err != nil {
		t.Fatal(err)
	}
}
