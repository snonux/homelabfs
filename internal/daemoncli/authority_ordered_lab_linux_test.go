package daemoncli

import (
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/testport"
)

// The restart of node C (docs/design/Lab-mount.md) begins with an ordered formation
// too: authority-first --ordered takes the keys of its daemons, and the plain form,
// whose daemons have no readiness, does not.
func TestOrderedFirstTakesTheLabRestart(t *testing.T) {
	s := newServeCluster(t)
	for m := range s.configs {
		c := &s.configs[m]
		withLabRestart(c, "127.0.0.1:"+itoa(testport.Reserve(t)))
		c.AllOriginEtcdEndpoints = []string{"https://127.0.0.1:2379"}
	}
	for m, c := range s.configs {
		if err := checkFirstMode(c, true); err != nil {
			t.Errorf("node %d: %v", m, err)
		}
		if err := checkFirstMode(c, false); err == nil || !strings.Contains(err.Error(), "readiness") {
			t.Errorf("node %d without --ordered: %v", m, err)
		}
		if err := firstTermsOf(c).agree(firstTermsOf(s.configs[0])); err != nil {
			t.Errorf("node %d: %v", m, err)
		}
	}
}
