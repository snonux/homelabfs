package registry

import (
	"errors"
	"testing"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

// CurrentObject returns the exact stored Control bytes that CURRENT names,
// Object the stored bytes of a referenced object; both write nothing and
// both refuse while a publish is pending.
func TestCurrentObjectReturnsExactStoredBytes(t *testing.T) {
	w := newMemWorld(t)
	r := w.enroll()
	cur, ref := current(t, r)
	st := w.intent(cur, ref, 0x31, 0x23)
	intentRef := w.cas(r, st.proposal)
	host := w.host.(*MemStore)
	before := host.Len()
	b, got, err := r.CurrentObject(t.Context())
	if err != nil || got != intentRef || mustRef(t, b) != intentRef {
		t.Fatalf("current object %v %v", got, err)
	}
	c, err := em.DecodeControlObject(b, em.Minor20)
	if err != nil || c.Revision != 2 || c.Plan == nil {
		t.Fatalf("decoded %+v %v", c, err)
	}
	plan, err := r.Object(t.Context(), *c.Plan)
	if err != nil || mustRef(t, plan) != st.planRef {
		t.Fatalf("plan object: %v", err)
	}
	if _, err := r.Object(t.Context(), em.ObjectRef{Kind: em.KindPlan, Length: 9}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown object: %v", err)
	}
	if host.Len() != before {
		t.Fatal("a read wrote to the host store")
	}
	// Pending: CURRENT back at the genesis while the frontier is at 2.
	ptr, err := em.EncodePointer(ref)
	if err != nil {
		t.Fatal(err)
	}
	host.SetPointer(CurrentName, ptr)
	p, err := w.open()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := p.CurrentObject(t.Context()); !errors.Is(err, ErrPending) {
		t.Fatalf("current object of a pending registry: %v", err)
	}
	if _, err := p.Object(t.Context(), intentRef); !errors.Is(err, ErrPending) {
		t.Fatalf("object of a pending registry: %v", err)
	}
}
