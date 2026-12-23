package normalnode

import (
	"testing"
)

// A write that arrives after the link ended and before the close hook ran: its
// REQUEST never left the node.
func TestR1d5Window(t *testing.T) {
	m := opened(t, 9)
	m.wrote(roleC, "x")
	o := m.originOf(roleC)
	m.kill(roleC) // the sockets are gone, CloseSession has not run yet
	sent := len(m.n.sent)
	m.submit(roleC, "y")
	op := m.ops[1]
	st, _ := o.Status(op.id)
	t.Log("state", st.State, "messages recorded", len(m.n.sent)-sent)
	for range 3 {
		if err := m.open(roleC); err != nil {
			t.Fatal(err)
		}
		m.drain(roleC)
		t.Log("gate:", o.Blocked())
	}
}
