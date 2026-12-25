package record

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
)

// controlsBefore is at least one body of every control kind that existed before the
// messages to a takeover participant (kinds 49 to 51).
func controlsBefore(t testing.TB) []NormalControl {
	f := newControlFixture(t)
	row, cuts := f.orderRow(t, 7, 2)
	return append(append(f.all(), f.transactions()...),
		NormalControl{f.oa, FormationVote{Formation: fixtureUUID(0xf0), Manifest: Hash{1}, Phase: FormationPrepared}},
		NormalControl{f.oa, EarlierDataChecked{Rule: 1}},
		NormalControl{f.oa, PlacementSummary("summary")},
		NormalControl{f.ao, PlacementAck{Summary: Hash{2}}},
		NormalControl{f.oa, OrderKnown{Order: fixtureUUID(0xe7), Last: &cuts[0]}},
		NormalControl{f.ao, OrderCertificates{Certificates: row}})
}

// testdata/controls_before_takeover.txt was written by the code of bfc46988, the last
// commit without kinds 49 to 51: one body in hex per line. Never write it anew.
func TestControlsAreTheBytesOfBefore(t *testing.T) {
	recorded, err := os.ReadFile("testdata/controls_before_takeover.txt")
	if err != nil {
		t.Fatal(err)
	}
	lines, all := strings.Fields(string(recorded)), controlsBefore(t)
	if len(lines) != len(all) || len(all) < 30 {
		t.Fatalf("%d recorded, %d bodies", len(lines), len(all))
	}
	for i, c := range all {
		want, err := hex.DecodeString(lines[i])
		if err != nil {
			t.Fatal(err)
		}
		if got, err := EncodeControl(c); err != nil || !bytes.Equal(got, want) {
			t.Errorf("%d %T: other bytes than before: %v", i, c.Payload, err)
		}
		if got, err := DecodeControl(want); err != nil || fmt.Sprintf("%T", got.Payload) != fmt.Sprintf("%T", c.Payload) || !reflect.DeepEqual(got.Header, c.Header) {
			t.Errorf("%d %T: read otherwise than before: %v", i, c.Payload, err)
		}
	}
}
