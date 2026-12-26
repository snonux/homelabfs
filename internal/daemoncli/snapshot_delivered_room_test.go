package daemoncli

import (
	"testing"

	"git.buetow.org/homelabfs/internal/normalnode"
)

// The sequencer has to count the entire set before the barrier can
// depend on it. The two releases remain outstanding after capture.
func TestSnapshotReserveWithDelivery(t *testing.T) {
	e := deliveredCluster(t)
	j, err := e.serves[0].roles.Journals.(*normalnode.SharedJournals).Journal(t.Context(), e.streamOf(0))
	if err != nil {
		t.Fatal(err)
	}
	if r := j.Reserve(); r.Withheld == 0 || r.Peers != 2 || r.Sets != 0 || r.Short {
		t.Fatalf("before: %+v", r)
	}
	e.mutate()
	deliveredEnd(t, e, 1)
	deliveredEnd(t, e, 2)
	set := uuidN(0x71)
	e.hold(set, e.auth)
	if r := j.Reserve(); r.Sets != 1 || r.Owed < 258 || r.Short {
		t.Fatalf("held: %+v", r)
	}
	for _, entry := range e.allow.Entries {
		if _, err := e.ack(set, entry); err != nil {
			t.Fatal(err)
		}
	}
	if st := e.awaitPhase(set, "RELEASED"); st.Outcome == nil || *st.Outcome != "CAPTURED" || !st.Pinned {
		t.Fatalf("capture %+v", st)
	}
	if r := j.Reserve(); r.Sets != 1 || r.Owed != 2 || r.Short {
		t.Fatalf("after: %+v", r)
	}
}
