package vmproc

import (
	"context"
	"strings"
	"testing"
	"time"
)

// TestReview2Descriptions: more texts with line breaks, on each interface that the chain
// uses. None may prove the VM "other".
func TestReview2Descriptions(t *testing.T) {
	const pid, description = "\tOpened by PID 500\n", "\tdescription: vmnet/rocky/0/public\n"
	for what, text := range map[string]string{
		"a PID and a made-up interface":      "\tdescription: x\n" + pid + "x9: flags=0\n",
		"a PID and tap0 again":               "\tdescription: x\n" + pid + "tap0: flags=0\n",
		"a PID and a line without a tab":     "\tdescription: x\n" + pid + "rest\n",
		"a made-up bridge with tap0":         "\tdescription: x\nx9: flags=0\n\tmember: tap0 flags=0\n\tmaxage 20 holdcnt 6 proto rstp maxaddr 2000 timeout 1200\n",
		"a member and a timeout in the tap":  "\tdescription: x\n\tmember: tap0 flags=0\n\tmaxage 20 holdcnt 6 proto rstp maxaddr 2000 timeout 1200\n",
		"a carriage return instead of a tab": "\tdescription: x\r" + pid,
	} {
		n, o, launch := besideRocky(t)
		n.links = replaced(n.links, description, text)
		if err := o.Client(t.Context(), launch); err == nil {
			t.Error("proved:", what)
		} else {
			t.Log(what, "->", err)
		}
	}
	// On the bridge: tap1 as a member once more, or another timeout.
	for _, text := range []string{"\tmember: tap1 flags=0\n", "\tmaxage 20 holdcnt 6 proto rstp maxaddr 2000 timeout 9999\n"} {
		n, o, launch := besideRocky(t)
		n.links = replaced(n.links, "\tgroups: bridge vm-switch viid-4c918@\n", text+"\tgroups: bridge vm-switch viid-4c918@\n")
		if err := o.Client(t.Context(), launch); err == nil {
			t.Error("proved:", text)
		}
	}
}

// TestReview2RealProcessAfterTheLimit: a command that is killed at its limit gives its
// place back, so ordinary time-outs do not use up the places.
func TestReview2RealProcessAfterTheLimit(t *testing.T) {
	for range 2 * maxHanging {
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		if _, err := command(ctx, "/bin/sleep", "60"); err == nil || strings.Contains(err.Error(), "still hang") {
			t.Error(err)
		}
		cancel()
	}
	if len(hanging) != 0 {
		t.Error("places taken:", len(hanging))
	}
}
