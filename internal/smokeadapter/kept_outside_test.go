package smokeadapter

import (
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// S1: SQLite unlinks the shared memory of a WAL database while it is open, so an NFS client
// renames it, and a cut there leaves a .nfs name in L06's directory. The record must say so.
func TestDatabasesCanLeaveAnNFSName(t *testing.T) {
	var req labrunner.SmokeRequest
	req.Operation, req.Plan.Live = "L06", &labrunner.LivePlan{}
	if o := operationOf(req, nil, 1); !slices.Contains(o.OnlyIfCut, ".nfs*") {
		t.Errorf("only_if_cut of L06 is %q", o.OnlyIfCut)
	}
}

// S3: the frames of the step also say what it changed outside its own directory.
func TestStepThatWritesElsewhere(t *testing.T) {
	t.Parallel()
	m := writing(t, "\nplain = Probe.semantics\ndef more(self):\n    plain(self)\n    os.mkdir('../elsewhere')\nProbe.semantics = more\n")
	r, err := m.step(t, "L03")
	if !m.exists("mirrored.elsewhere") {
		t.Fatalf("nothing elsewhere: this tests nothing: %q, %v", r.Message, err)
	}
	if err != nil || r.Success || !strings.Contains(r.Message, "elsewhere") {
		t.Errorf("passed %v, %q, %v", r.Success, r.Message, err)
	}
}

// A step that changes a file of an earlier step, and no name outside its directory.
func TestStepThatChangesAnEarlierFile(t *testing.T) {
	t.Parallel()
	m := writing(t, "")
	if r, err := m.step(t, "L02"); err != nil || !r.Success {
		t.Fatalf("%q, %v", r.Message, err)
	}
	m.file(t, "earlier", "")
	if r, err := m.step(t, "L03"); err != nil || r.Success || !strings.Contains(r.Message, "changed an object outside its directory") {
		t.Errorf("passed %v, %q, %v", r.Success, r.Message, err)
	}
}
