package daemoncli

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/recovery"
)

// Leave A's registration in place for one real handshake. Release it
// synchronously when C logs that the handshake closed, never on a timer.
func TestOrderedRestartWhileDraining(t *testing.T) {
	for _, drain := range []bool{false, true} {
		t.Run(fmt.Sprintf("drain=%t", drain), func(t *testing.T) { restartWhileDraining(t, drain) })
	}
}

func restartWhileDraining(t *testing.T, drain bool) {
	t.Helper()
	s, o, a := orderedThree(t, true)
	old := s.serves[2].node.Identity()
	desc, err := s.serves[2].node.Replication().Authorizer().Advertise()
	if err != nil {
		t.Fatal(err)
	}
	s.stopOne(2)
	r := s.serves[0].node.Replication()
	s.await("C disconnected", func() bool { _, ok := r.SessionWith(old.Node); return !ok })
	id := uuidN(221)
	if err := r.Open(old, id, desc); err != nil {
		t.Fatal(err)
	}
	defer r.CloseSession(id)
	var closed atomic.Bool
	w := writerFunc(func(raw []byte) (int, error) {
		var line struct{ Error, Peer string }
		if json.Unmarshal(raw, &line) == nil && line.Peer == a.Sequencer.Node.String() &&
			(strings.HasPrefix(line.Error, "restart handshake:") || strings.HasPrefix(line.Error, "restart confirmation:")) && closed.CompareAndSwap(false, true) {
			if drain {
				r.CloseSession(id)
			}
		}
		return len(raw), nil
	})
	o.restart, o.activations = true, &passPeer{a: a}
	o.replicaBoot = func() string { return fmt.Sprintf("%032x", 8) }
	s.startOneLogging(2, o, w)
	next := s.serves[2].node
	st, known := next.Readiness().Status(a.Closure)
	if !known || !closed.Load() || st.Readiness().ServingReady != drain {
		t.Fatalf("drain %v, closed %t, status %+v: %s", drain, closed.Load(), st, s.logs[2].String())
	}
	if drain {
		s.await("C rejoined", s.allReady)
	} else if st.Phase != recovery.Excluding {
		t.Fatalf("moved beyond exclusion: %+v", st)
	}
	pin, ok := r.Authorizer().Expected(old.Node)
	want := old.Incarnation
	if drain {
		want = next.Identity().Incarnation
	}
	if !ok || pin.Incarnation != want {
		t.Fatalf("expected C pin %s, got %+v", want, pin)
	}
}
