package daemoncli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/snapshot/book"
)

// F1 of the hb5 review, with real daemons: the owner partner lost its book after a trim
// took its records from its stream. The healthy sequencer gives them back, its service
// opens, and with it admission.
func TestSnapshotLostBookOfThePartner(t *testing.T) {
	s := newSnapshotCluster(t, withFixedCapture)
	set := uuidN(0x51)
	s.hold(set, s.auth)
	records := s.serves[0].snapshot.book
	entries, err := records.Entries(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var refs []record.NormalRef
	for _, e := range entries {
		refs = append(refs, e.Ref)
	}
	// No daemon passes the book to a trim yet, so the test does what a trim would.
	if n := records.Durable(t.Context(), refs); n != len(refs) || n == 0 {
		t.Fatalf("%d of %d may go", n, len(refs))
	}
	s.stop()
	control := s.configs[0].ControlDir
	if err := errors.Join(os.RemoveAll(filepath.Join(control, "normal-journal", segment.OriginDirectory(refs[0].Stream))),
		os.Remove(filepath.Join(control, snapshotBookName))); err != nil {
		t.Fatal(err)
	}
	s.restarted(1, 0, withFixedCapture) // waits for the service of daemon 1
	if holds := s.serves[1].node.Replication().SnapshotHolds(); len(holds) != 0 {
		t.Fatalf("admission stays closed: %v", holds)
	}
	r, err := s.status(1, set)
	if err != nil || r.Status.Phase != "ABORTED" || !r.Status.Pinned {
		t.Fatalf("the set after the restart: %+v %v", r.Status, err)
	}
	if e, err := s.serves[0].snapshot.book.Entries(t.Context()); err != nil || len(e) < len(refs) {
		t.Fatalf("the partner has %d of %d records again: %v", len(e), len(refs), err)
	}
	if !strings.Contains(s.logs[0].String(), book.ErrMissing.Error()) {
		t.Fatalf("the partner does not say that its book was lost:\n%s", s.logs[0])
	}
}
