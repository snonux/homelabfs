package launchguard

import (
	"bytes"
	"errors"
	"os"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/fencebroker/handin"
)

// The permit of a killed guard names its launch. The next start, whatever it is called, must not carry that one, and one that is
// refused leaves none.
func TestReviewTheNextStartDoesNotCarryTheOldLaunch(t *testing.T) {
	w := newWorld(t)
	target := allowlist().Targets[0]
	left := identity(1)
	stale := handin.Bhyve(codec.Target{VM: target.VM, Launch: codec.NodeLaunch{Node: target.Node, Incarnation: left.Incarnation, Launch: left.Launch}})
	w.write("store/permits/permit-hfs-test0", stale)
	var permit []byte
	w.host.onStart = func() {
		var err error
		permit, err = os.ReadFile(w.guard().permitPath("hfs-test0"))
		must(t, err)
	}
	s, err := w.launch("hfs-test0", identity(2))
	must(t, err)
	if want := handin.Bhyve(codec.Target{VM: target.VM, Launch: s.Launch}); !bytes.Equal(permit, want) {
		t.Errorf("the start carries %q, want %q", permit, want)
	}
	w.wantPermit("hfs-test0", false, "after the start")

	w = newWorld(t) // and the guest runs: refused, and nothing is left for a start by hand
	w.write("store/permits/permit-hfs-test0", stale)
	runs := w.host.facts["hfs-test0"]
	runs.Stopped, runs.PID = false, "4242"
	w.host.facts["hfs-test0"] = runs
	w.host.onStart = func() { t.Error("a guest that runs was started") }
	if _, err := w.launch("hfs-test0", identity(3)); !errors.Is(err, ErrHost) {
		t.Error(err)
	}
	w.wantPermit("hfs-test0", false, "after a refusal")
}
