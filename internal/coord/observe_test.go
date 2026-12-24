package coord

import (
	"errors"
	"testing"
)

// One read sees the allocation and the activation, and neither where none is.
func testObserve(t *testing.T, f fixture) {
	ctx := t.Context()
	if o, err := f.daemon.Observe(ctx, id(5)); err != nil || o != (Observation{Store: o.Store}) {
		t.Fatalf("an empty store: %+v %v", o, err)
	}
	s, err := f.operator.PutPolicy(ctx, 0, closurePolicy(f.operator.cluster))
	if err != nil {
		t.Fatal(err)
	}
	r, err := f.controller.Reserve(ctx, reserveRequest(40, s.Revision, id(5)))
	if err != nil {
		t.Fatal(err)
	}
	if o, err := f.daemon.Observe(ctx, id(5)); err != nil || o != (Observation{Store: o.Store}) {
		t.Fatalf("a reservation alone: %+v %v", o, err)
	}
	done, err := f.controller.Activate(ctx, activateRequest(r))
	if err != nil {
		t.Fatal(err)
	}
	o, err := f.daemon.Observe(ctx, id(5))
	if err != nil || o.Grant == nil || o.Activation == nil {
		t.Fatalf("after the activation: %+v %v", o, err)
	}
	if *o.Grant != done.Grants[0] || o.Activation.Activation.Authority != hash(0xb2) || o.Activation.Revision != done.Revision {
		t.Fatalf("observed %+v %+v, want %+v", o.Grant, o.Activation, done)
	}
	if err := f.daemon.AnswersLocally(ctx, id(5)); err != nil {
		t.Fatalf("local read: %v", err)
	}
}

// Without a quorum a member still answers a local read, and only that.
func TestMemoryObserveWithoutQuorum(t *testing.T) {
	m, err := NewMemory(id(1))
	if err != nil {
		t.Fatal(err)
	}
	c, err := m.Connect(Daemon)
	if err != nil {
		t.Fatal(err)
	}
	m.SetQuorum(false)
	if _, err := c.Observe(t.Context(), id(5)); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("observed without a quorum: %v", err)
	}
	if err := c.AnswersLocally(t.Context(), id(5)); err != nil {
		t.Fatalf("local read without a quorum: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if err := c.AnswersLocally(t.Context(), id(5)); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("a closed client answered: %v", err)
	}
}
