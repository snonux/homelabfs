//go:build linux

package nodemount

import (
	"log/slog"
	"net/netip"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/guestmount"
)

// Without PrivateNamespaceForTest a Manager mounts hard and checks its place.
// With it only these two things differ, and only until it is taken back.
func TestPrivateNamespaceForTest(t *testing.T) {
	c := Config{StateDir: t.TempDir(), Server: netip.MustParseAddr("10.9.0.1"), Export: &hostExport{}, Log: slog.New(slog.DiscardHandler)}
	options := func() []string {
		t.Helper()
		m, err := Open(c)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = m.Close() }()
		return m.opts
	}
	place := checkPlacement()
	normal := func() {
		t.Helper()
		m, err := Open(c)
		if place != nil {
			wantReason(t, err, CodeRefused, "wrong-namespace")
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = m.Close() }()
		if !slices.Equal(m.opts, guestmount.FixedOptions) || !slices.Contains(m.opts, "hard") {
			t.Fatalf("options %v", m.opts)
		}
	}
	normal()
	undo := PrivateNamespaceForTest(true)
	if got := options(); !slices.Contains(got, "soft") || slices.Contains(got, "hard") {
		t.Fatalf("soft: %v", got)
	}
	undo()
	undo = PrivateNamespaceForTest(false)
	if got := options(); !slices.Equal(got, guestmount.FixedOptions) {
		t.Fatalf("hard: %v", got)
	}
	undo()
	normal()
}

// No command can use the hook: outside a test binary it panics.
func TestPrivateNamespaceHookPanicsInACommand(t *testing.T) {
	out, err := exec.Command("go", "run", "./testdata/hook").CombinedOutput()
	if err == nil || !strings.Contains(string(out), "PrivateNamespaceForTest outside a test") {
		t.Fatalf("%v: %s", err, out)
	}
}
