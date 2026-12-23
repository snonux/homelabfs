package normalnode

import (
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

// The same REQUEST reaches A a second time, after it was published. It must have
// no second effect, and it must not stop the other writers.
func TestR9d5SameRequestAgain(t *testing.T) {
	for _, kind := range []fsapi.Operation{fsapi.Create, fsapi.Write} {
		c := newClientWorld(t, 910+uint64(kind), time.Second)
		r, err := c.create(roleC, "file")
		if err != nil {
			t.Fatal(err)
		}
		out, err := r.Completion().Wait(t.Context())
		if err != nil || out.Code != fsapi.OK {
			t.Fatal(out.Code, err)
		}
		write := fsapi.Command{Operation: fsapi.Write, Object: out.Attr.Object, Data: []byte("data")}
		if kind == fsapi.Write {
			if r, err = c.dispatch(roleC, write); err != nil || c.code(r) != fsapi.OK {
				t.Fatal(err)
			}
		}
		c.net.settle()
		before := c.published()
		c.net.mu.Lock()
		sent := slices.Clone(c.net.sent)
		c.net.mu.Unlock()
		var last transport.Frame
		for _, f := range sent {
			if m, err := record.DecodeControl(f.Body); err == nil {
				if _, ok := m.Payload.(record.Request); ok {
					last = f
				}
			}
		}
		if err := c.deliver(last); err != nil {
			t.Fatal(err)
		}
		c.net.settle()
		t.Logf("operation %d again: published %d, before %d; A: %v; the session lives: %v", kind, c.published(), before, c.net.carriers[roleA].LastError(), c.nodes[roleA].r.SessionReady(c.ac))
		if c.published() != before {
			t.Error("applied twice")
		}
		other, err := c.dispatch(roleB, write)
		if err != nil {
			t.Fatalf("B is not admitted: %v", err)
		}
		if code, done := r9Result(other, 3*time.Second); !done || code != fsapi.OK {
			t.Errorf("then B's write: %v, done %v; A: %v", code, done, c.net.carriers[roleA].LastError())
		}
	}
}
