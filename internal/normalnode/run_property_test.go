package normalnode

import "testing"

// A launch says that it builds the one order exactly if its roles would: with runs, before
// an install and after it. One without runs, and one without roles, say no.
func TestALaunchSaysWhetherItBuildsTheOneOrder(t *testing.T) {
	r := newRunWorldUninstalled(t, 211, func(role int, c *RoleConfig) {
		if role == roleC {
			c.runs = nil
		}
	})
	says := func() [3]bool {
		return [3]bool{r.nodes[roleA].r.BuildsOneOrder(), r.nodes[roleB].r.BuildsOneOrder(), r.nodes[roleC].r.BuildsOneOrder()}
	}
	if got := says(); got != [3]bool{true, true, false} {
		t.Fatalf("before the install: %v", got)
	}
	r.install()
	if got := says(); got != [3]bool{true, true, false} {
		t.Fatalf("after the install: %v", got)
	}
	bare, err := NewReplication(r.nodes[roleB].launch, nil)
	if err != nil {
		t.Fatal(err)
	}
	if bare.BuildsOneOrder() {
		t.Fatal("a launch without roles says that it builds the one order")
	}
}
