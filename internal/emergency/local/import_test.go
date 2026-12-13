package local

import (
	"errors"
	"testing"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// v1Original is a v1 normal MUTATION of the predecessor history and the
// tagged reference to its exact bytes.
func v1Original(t *testing.T) ([]byte, em.RecordRef) {
	t.Helper()
	u := func(b byte) record.UUID { return record.UUID(id(b)) }
	rec := record.Record{Header: record.Header{Volume: u(0x11), Generation: u(0x22), Configuration: u(0x33),
		Epoch: 7, Sequence: 2, Operation: u(3), Incarnation: u(0x6f), Observed: record.Time{Seconds: 1699999999}},
		Payload: mutationBody(3)}
	b, err := record.Encode(rec)
	if err != nil {
		t.Fatal(err)
	}
	fr, err := record.ReferenceTo(rec, b)
	if err != nil {
		t.Fatal(err)
	}
	return b, em.RecordRef{Encoding: em.EncodingV1, Protection: em.ProtectionNormal, Frame: em.FrameRefV1{
		StreamKind: fr.StreamKind, SHA256: fr.SHA256, Position: em.Position{Volume: id(0x11), Generation: id(0x22),
			Configuration: id(0x33), Epoch: 7, Sequence: 2}}}
}

func (w *world) importFrame(original em.RecordRef, selection em.ObjectRef) []byte {
	return w.encode(em.Frame{Header: w.header(em.RecordEImport, 3), Mode: em.ModeEmergency, Authority: w.authRef(),
		Body: em.EImport{Original: original, Selection: selection}})
}

// TestImportNeedsItsEvidenceAndManifest: an E_IMPORT in the prefix keeps
// every later operation unprotected until the original normal frame is
// synced as evidence; the restart replays it with the evidence and refuses
// an import of a selection the Control does not cite.
func TestImportNeedsItsEvidenceAndManifest(t *testing.T) {
	w := newWorld(t)
	j := w.activate()
	original, ref := v1Original(t)
	if _, err := j.Append(bg, w.importFrame(ref, w.selRef)); err != nil {
		t.Fatal(err)
	}
	c, err := w.write(j, 4)
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Sync(bg); err != nil {
		t.Fatal(err)
	}
	if _, err := j.Protect(bg, w.proof(c)); !errors.Is(err, ErrUnprotected) || !errors.Is(err, em.ErrMissingDependency) {
		t.Fatalf("import without its original: %v", err)
	}
	if err := j.PutEvidence(bg, w.selection); !errors.Is(err, ErrFrame) {
		t.Fatalf("evidence that is not a normal frame: %v", err)
	}
	if err := j.PutEvidence(bg, original); err != nil {
		t.Fatal(err)
	}
	if _, err := j.Protect(bg, w.proof(c)); !errors.Is(err, ErrUnprotected) {
		t.Fatalf("original written but not synced: %v", err)
	}
	if err := j.Sync(bg); err != nil {
		t.Fatal(err)
	}
	done, err := j.Protect(bg, w.proof(c))
	if err != nil {
		t.Fatal(err)
	}
	j, r, err := w.restart()
	if err != nil || len(r.Outcomes) != 1 || r.Outcomes[0] != done || len(r.Uncertain) != 0 {
		t.Fatalf("restart with an import: %+v, %v", r, err)
	}
	if _, err := w.operation(j, 5); err != nil {
		t.Fatalf("operation over the replayed import: %v", err)
	}

	// An import of another selection than the Control's manifest.
	w = newWorld(t)
	j = w.activate()
	other, otherRef := mustObject(t, em.KindSelection, "another selection")
	if _, err := j.PutObject(bg, other); err != nil {
		t.Fatal(err)
	}
	if err := j.PutEvidence(bg, original); err != nil {
		t.Fatal(err)
	}
	if _, err := j.Append(bg, w.importFrame(ref, otherRef)); err != nil {
		t.Fatal(err)
	}
	if _, err := w.operation(j, 4); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.restart(); !errors.Is(err, ErrManifest) {
		t.Fatalf("restart over an import of an uncited selection: %v", err)
	}
}
