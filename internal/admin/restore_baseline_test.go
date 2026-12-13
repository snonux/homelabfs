package admin

import (
	"strings"
	"testing"
)

// SN10 (RC17 change list): the restore-baseline action has its own confirm
// prefix, approval action and request field; neither text substitutes for
// the other.
func TestRestoreBaselineConfirmAndApproval(t *testing.T) {
	want := "restore-baseline " + tUUID2 + " " + tHash[:16]
	if got := LossActionConfirmText(ActionRestoreBaseline, tUUID2, tHash); got != want {
		t.Fatalf("confirm text %q", got)
	}
	if err := CheckLossActionConfirm(ActionRestoreBaseline, want, tUUID2, tHash); err != nil {
		t.Fatal(err)
	}
	if CheckLossActionConfirm(ActionRestoreBaseline, LossConfirmText(tUUID2, tHash), tUUID2, tHash) == nil {
		t.Fatal("accept-loss text accepted for restore-baseline")
	}
	if CheckLossActionConfirm(OpAcceptLoss, want, tUUID2, tHash) == nil {
		t.Fatal("restore-baseline text accepted for accept-loss")
	}
	if LossActionConfirmText("approved-run", tUUID2, tHash) != "" {
		t.Fatal("unknown action has a confirm text")
	}
	a := tApproval()
	a.Action = ActionRestoreBaseline
	if _, err := EncodeLossApproval(a); err != nil {
		t.Fatalf("restore-baseline approval refused: %v", err)
	}
	r := LossRequest{Version: 1, Operation: OpLossApprove, Action: ActionRestoreBaseline}
	b, err := EncodeLossRequest(r)
	if err != nil || !strings.Contains(string(b), `"action":"restore-baseline"`) {
		t.Fatalf("request %s %v", b, err)
	}
	r.Action = "approved-run"
	if _, err := EncodeLossRequest(r); err == nil {
		t.Fatal("unknown request action accepted")
	}
	if got := (LossRequest{}).LossAction(); got != OpAcceptLoss {
		t.Fatalf("absent action is %q", got)
	}
}

func TestRestoreBaselineChoiceShape(t *testing.T) {
	art, cp, slots := "set", strings.Repeat("0c", 32), "2"
	ok := sampleEvidence()
	ok.Choices = append(ok.Choices, EvidenceChoice{Action: "RESTORE_BASELINE", Artifact: &art, Checkpoint: &cp, ExcludedSlots: &slots})
	if _, err := EncodeRecoveryEvidence(ok); err != nil {
		t.Fatalf("valid RESTORE_BASELINE refused: %v", err)
	}
	bad := "zz"
	cases := map[string]EvidenceChoice{
		"no checkpoint":     {Action: "RESTORE_BASELINE", Artifact: &art, ExcludedSlots: &slots},
		"no excluded slots": {Action: "RESTORE_BASELINE", Artifact: &art, Checkpoint: &cp},
		"bad checkpoint":    {Action: "RESTORE_BASELINE", Artifact: &art, Checkpoint: &bad, ExcludedSlots: &slots},
		"bad slots":         {Action: "RESTORE_BASELINE", Artifact: &art, Checkpoint: &cp, ExcludedSlots: &bad},
		"slots on WAIT":     {Action: "WAIT", Missing: []string{"x"}, ExcludedSlots: &slots},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			v := sampleEvidence()
			v.Choices = append(v.Choices, c)
			if _, err := EncodeRecoveryEvidence(v); err == nil {
				t.Fatal("bad RESTORE_BASELINE shape encoded")
			}
		})
	}
}
