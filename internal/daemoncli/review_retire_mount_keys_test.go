package daemoncli

import "testing"

// The commands that build the lab's first authority take the keys of a volume that goes on.
func TestReviewFirstAuthorityTakesTheRetirementKeys(t *testing.T) {
	c := newServeCluster(t).configs[0]
	withLabMount(&c, "127.0.0.1:20490")
	if err := checkFirstKeys(c); err != nil {
		t.Fatal("without the keys: ", err)
	}
	withLabRetirement(&c)
	if err := checkW1Keys(c, false); err != nil {
		t.Fatal(err)
	}
	if err := checkFirstKeys(c); err != nil {
		t.Error(err)
	}
}
