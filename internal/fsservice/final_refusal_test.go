package fsservice

import (
	"context"
	"testing"

	"git.buetow.org/homelabfs/internal/apply"
	"git.buetow.org/homelabfs/internal/fsapi"
)

// Task 565: a blocked service reports that its refusal is final, so a front
// end does not ask clients to retry a state that cannot end by itself.

func TestFinalRefusalAfterSpaceBlock(t *testing.T) {
	f := setup(t, "sim")
	armed := false
	f.c.Apply.Hook = func(_ context.Context, b apply.Boundary) error {
		if armed && b == apply.BeforeApply {
			armed = false
			return fsapi.NoSpace // as the exhausted progress allowance answers
		}
		return nil
	}
	f.start()
	if _, final := f.service.FinalRefusal(); final {
		t.Fatal("a serving service reports a final refusal")
	}
	a := f.create(f.c.Storage.Root, "file")
	armed = true
	f.request(fsapi.Command{Operation: fsapi.Write, Handle: a.Handle, Data: []byte("x")})
	if f.service.State() != Blocked {
		t.Fatal("the allowance failure did not block the service")
	}
	cause, final := f.service.FinalRefusal()
	if !final || cause != fsapi.NoSpace {
		t.Fatalf("FinalRefusal() = %v, %v; want NoSpace, true", cause, final)
	}
}

func TestFinalRefusalAfterBlockAdmission(t *testing.T) {
	f := setup(t, "sim")
	f.start()
	f.service.BlockAdmission("test")
	cause, final := f.service.FinalRefusal()
	if !final || cause != fsapi.IO {
		t.Fatalf("FinalRefusal() = %v, %v; want IO, true", cause, final)
	}
}
