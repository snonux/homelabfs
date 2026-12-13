package transition

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func stepIDs(steps []Step) []string {
	var ids []string
	for _, s := range steps {
		ids = append(ids, s.ID)
	}
	return ids
}

// The PLACEMENT and ADMIT step sets of Takeover.md "EM20 assignment".
func TestPlacementStepSets(t *testing.T) {
	move := []string{"D1", "D2", "D5", "P1", "I6", "I7", "P2", "I8", "I1", "I2", "I3", "I4", "I5", "V1"}
	admit := []string{"D1", "D2", "D5", "I6", "I7", "I8", "I1", "I2", "I3", "I4", "I5", "V1"}
	if got := stepIDs(StepsFor(TriggerPlacement)); !slices.Equal(got, move) {
		t.Fatalf("PLACEMENT steps %v, want %v", got, move)
	}
	if got := stepIDs(StepsFor(TriggerAdmit)); !slices.Equal(got, admit) {
		t.Fatalf("ADMIT steps %v, want %v", got, admit)
	}
	if TriggerPlacement != 4 || TriggerAdmit != 5 {
		t.Fatal("placement trigger values changed")
	}
	for id, code := range map[string]uint16{"P1": 107, "P2": 108} {
		s, ok := StepByCode(code)
		if !ok || s.ID != id || !s.Participant || s.Phase() != Installing {
			t.Fatalf("step %d = %+v %v, want participant step %s of INSTALLING", code, s, ok, id)
		}
	}
	if n := len(ControllerPointsFor(TriggerPlacement)); n != 56 {
		t.Fatalf("%d PLACEMENT controller points, want 56", n)
	}
}

// A PLACEMENT or ADMIT attempt header is accepted by the store; a P1 record
// in an ADMIT log and a C1 record in a PLACEMENT log fail closed on load.
func TestPlacementHeaderAndStepScope(t *testing.T) {
	for _, tr := range []Trigger{TriggerPlacement, TriggerAdmit} {
		if err := testHeader(tr).validate(); err != nil {
			t.Fatalf("trigger %d header refused: %v", tr, err)
		}
	}
	if err := testHeader(TriggerAdmit + 1).validate(); err == nil {
		t.Fatal("trigger 6 header accepted")
	}
	inst := nodeY
	for _, c := range []struct {
		trigger Trigger
		code    uint16
		inst    *record.UUID
	}{{TriggerAdmit, 107, &inst}, {TriggerAdmit, 108, &inst}, {TriggerPlacement, 33, &inst}, {TriggerPlacement, 81, nil}} {
		recs := []Record{{Type: TypeAttempt, Header: &AttemptHeader{Trigger: c.trigger}}, {Type: TypeIntent, Step: c.code, Instance: c.inst}}
		if err := checkTriggerSteps(recs); err == nil {
			t.Fatalf("trigger %d accepted step %d", c.trigger, c.code)
		}
	}
	ok := []Record{{Type: TypeAttempt, Header: &AttemptHeader{Trigger: TriggerPlacement}}, {Type: TypeIntent, Step: 107, Instance: &inst}}
	if err := checkTriggerSteps(ok); err != nil {
		t.Fatalf("PLACEMENT refused P1: %v", err)
	}
}
