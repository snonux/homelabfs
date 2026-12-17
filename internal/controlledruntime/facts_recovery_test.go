package controlledruntime

import (
	"encoding/json"
	"testing"
)

// TestRecoveryRefusesRetainedCuts pins CheckRecovery's retained-cut term
// (durability review of c45, X11): a crash reopen without a barriered
// restart admits only an empty initial ledger, and a ledger value whose only
// content is a retained cut reference (the c45 `Cuts` key) is not empty.
// The pre-c45 inline `Sources` key is not read here: Facts.ledger refuses
// its schema before this check.
func TestRecoveryRefusesRetainedCuts(t *testing.T) {
	for name, tc := range map[string]struct {
		value string
		empty bool
	}{
		"empty":            {`{"Schema":4,"Fences":{},"Cuts":{}}`, true},
		"one retained cut": {`{"Schema":4,"Fences":{},"Cuts":{"k":{"StateBytes":5}}}`, false},
		"pre-c45 sources":  {`{"Schema":4,"Fences":{},"Sources":{"k":{}}}`, true},
	} {
		var l factsLedger
		if err := json.Unmarshal([]byte(tc.value), &l); err != nil {
			t.Fatal(err)
		}
		if l.initialEmpty() != tc.empty {
			t.Fatalf("%s: initialEmpty %v, want %v", name, !tc.empty, tc.empty)
		}
	}
}
