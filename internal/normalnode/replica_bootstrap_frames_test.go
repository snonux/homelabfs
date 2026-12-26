package normalnode

import (
	"crypto/sha256"
	"encoding/json"
	"testing"
)

// A different afterimage can be internally consistent with its own
// recomputed stage digest. Only the original grant distinguishes it.
func TestBootstrapChecksGrantedOperation(t *testing.T) {
	_, r, in := bootstrapFixture(t, 6486)
	c := &in.Published.Claims[1]
	changed := false
	for i, o := range c.Stage.Operations[0].Objects {
		if o.Before == 0 {
			c.Stage.Operations[0].Objects[i].After.Attr.Mode ^= 0001
			changed = true
			break
		}
	}
	if !changed {
		t.Fatal("no created object")
	}
	data, err := json.Marshal(c.Stage)
	if err != nil {
		t.Fatal(err)
	}
	c.Digest = sha256.Sum256(data)
	c.Evidence.Digest = c.Digest
	if err := c.CheckResolved(); err != nil {
		t.Fatal(err)
	}
	rejectBootstrap(t, r, in)
}
