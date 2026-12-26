package normalnode

import (
	"crypto/sha256"
	"encoding/json"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/verify"
)

type missingPublication struct {
	verify.Frames
	missing record.NormalRef
	read    bool
}

func (m *missingPublication) Frame(ref record.NormalRef) ([]byte, bool) {
	if ref == m.missing {
		m.read = true
		return nil, false
	}
	return m.Frames.Frame(ref)
}

func TestBootstrapNeedsRetainedFrames(t *testing.T) {
	_, r, in := bootstrapFixture(t, 6485)
	e := in.Published.Claims[1].Evidence
	sel, err := record.DecodeNormal(e.Proof)
	if err != nil {
		t.Fatal(err)
	}
	p := sel.Payload.(record.SlotSelection)
	for _, ref := range []record.NormalRef{p.Grant, p.Choice, e.Selected.Certificate, p.Acceptance, e.Acceptances[1]} {
		skip := &missingPublication{Frames: in.Frames, missing: ref}
		bad := in
		bad.Frames = skip
		rejectBootstrap(t, r, bad)
		if !skip.read {
			t.Fatal("did not ask for retained frame", ref.Kind)
		}
	}
}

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
