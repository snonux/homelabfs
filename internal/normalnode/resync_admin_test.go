package normalnode

import (
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// The hook asks nobody about a volume or replica that is no UUID, and names each fact of the
// order by its own field.
func TestAdminRequestResync(t *testing.T) {
	good := id(7).String()
	for _, bad := range [][2]string{{"", good}, {"x", good}, {good, ""}, {good, strings.ToUpper(id(0xab).String())}} {
		if got, err := new(CatchUp).AdminRequestResync(t.Context(), bad[0], bad[1]); err == nil || !strings.Contains(err.Error(), "UUID") || got != (admin.ReplicaResync{}) {
			t.Errorf("%q: %+v, %v", bad, got, err)
		}
	}
	got := resyncAnswer(ResyncRequested{Replica: id(7), Checkpoint: record.Hash{0xab}, Serial: 3, Policy: record.NormalRef{Sequence: 21}, Already: true})
	want := admin.ReplicaResync{Replica: good, Checkpoint: "ab" + strings.Repeat("0", 62), PolicySerial: 3, PolicySequence: 21, Already: true}
	if got != want {
		t.Fatalf("%+v", got)
	}
}
