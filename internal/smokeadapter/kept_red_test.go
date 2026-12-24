package smokeadapter

import (
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// S1: SQLite unlinks the shared memory of a WAL database while it is open, so an NFS client
// renames it, and a cut there leaves a .nfs name in L06's directory. The record must say so.
//
// THIS TEST IS RED until S1 is cured.
func TestDatabasesCanLeaveAnNFSName(t *testing.T) {
	var req labrunner.SmokeRequest
	req.Operation, req.Plan.Live = "L06", &labrunner.LivePlan{}
	if o := operationOf(req, nil, 1); !slices.Contains(o.OnlyIfCut, ".nfs*") {
		t.Errorf("only_if_cut of L06 is %q", o.OnlyIfCut)
	}
}

// S2: the frames of the step also say what it changed outside its own directory. The journal
// has it, and the step passes.
//
// THIS TEST IS RED until S2 is cured.
func TestStepThatWritesElsewhere(t *testing.T) {
	t.Setenv("SSH_AUTH_SOCK", fakeAgent(t))
	m := writing(t, "\nplain = Probe.semantics\ndef more(self):\n    plain(self)\n    os.mkdir('../elsewhere')\nProbe.semantics = more\n")
	r, err := m.step(t, "L03")
	if !m.exists("mirrored.elsewhere") {
		t.Fatalf("nothing elsewhere: this tests nothing: %q, %v", r.Message, err)
	}
	if err != nil || r.Success || !strings.Contains(r.Message, "elsewhere") {
		t.Errorf("passed %v, %q, %v", r.Success, r.Message, err)
	}
}
