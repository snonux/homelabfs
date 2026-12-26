package metrics

import (
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSupervisorExposition(t *testing.T) {
	at := time.UnixMilli(1_700_000_000_500)
	for i, state := range SupervisorStates {
		body, err := Supervisor(nodeA, nodeB, state, i%2 == 1, at)
		if err != nil {
			t.Fatal(err)
		}
		fams, err := Parse(body)
		if err != nil {
			t.Fatal(err)
		}
		labels := []Label{{"node", nodeA.String()}, {"volume", nodeB.String()}}
		if v, ok := sampleOf(fams, famSupervisorUpdate, labels); !ok || v != 1_700_000_000.5 {
			t.Errorf("last update %v %v", v, ok)
		}
		if v, ok := sampleOf(fams, famSupervisorSpent, labels); !ok || v != float64(i%2) {
			t.Errorf("in %s: spent %v %v, want %d", state, v, ok, i%2)
		}
		for _, s := range SupervisorStates {
			want := 0.0
			if s == state {
				want = 1
			}
			if v, ok := sampleOf(fams, famSupervisorState, append(labels, Label{"state", s})); !ok || v != want {
				t.Errorf("in %s: %s = %v %v", state, s, v, ok)
			}
		}
	}
	if _, err := Supervisor(nodeA, nodeB, "happy", false, at); err == nil {
		t.Error("an unknown state, which no alert knows")
	}
	if a, b := SupervisorFileName(nodeB), SupervisorFileName(nodeC); a == b || a == BridgeFileName(nodeB) || !strings.HasSuffix(a, ".prom") {
		t.Errorf("file names %s %s: each volume has its own, apart from the bridge's", a, b)
	}
}

// TestSupervisorRulesCoverStates: every state but serving and stopped has an alert, and a
// rule names no state that the supervisor does not have.
func TestSupervisorRulesCoverStates(t *testing.T) {
	named := map[string]bool{}
	for _, m := range regexp.MustCompile(famSupervisorState+`\{state=~?"([a-z|]+)"`).FindAllStringSubmatch(readRules(t), -1) {
		for _, s := range strings.Split(m[1], "|") {
			named[s] = true
			if !slices.Contains(SupervisorStates, s) {
				t.Errorf("a rule names the state %q", s)
			}
		}
	}
	for _, s := range SupervisorStates {
		if !named[s] && s != "serving" {
			t.Errorf("no rule names the state %q", s)
		}
	}
}
