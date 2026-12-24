package sequencer_test

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// Review of r15 slice 4d-2 (the wire of the one order), attack 2: a certificate that is
// lost, late, doubled or for another slot, and a B that acts without it. Over the
// envelopes and Authorizers of the author's wired pair; the attacks are mine.

// lookCertificates sends raws as 48 from A to B; the error is that of the codec or of A's
// own Authorizer, which lets nothing out.
func (w *wired) lookCertificates(raws [][]byte) error {
	w.t.Helper()
	parts, err := record.SplitCertificates(raws)
	if err != nil {
		return err
	}
	for _, p := range parts {
		if err := (sender{w, launchA, launchB}).Control(w.t.Context(), p); err != nil {
			return err
		}
	}
	w.run()
	return nil
}

func (w *wired) lookLast() uint64 {
	if last := w.b.Known().Last; last != nil {
		return last.Slot.Serial
	}
	return 0
}

// Doubled, late and old certificates change nothing and end no session; a row with a gap,
// or one that begins behind what B knows, ends the session and B learns nothing from it.
func TestLook4d2CertificatesDoubledLateAndWithAGap(t *testing.T) {
	w := newWired(t)
	w.connectAll()
	w.writes(4)
	row := w.machine.Unseen()
	if len(row) != 4 || w.lookLast() != 0 {
		t.Fatalf("B lacks %d, knows %d", len(row), w.lookLast())
	}
	if err := w.lookCertificates(row[1:]); err != nil { // the first one was lost
		t.Fatal(err)
	}
	if len(w.errs) != 1 || w.lookLast() != 0 {
		t.Fatalf("a row without its first: sessions ended %v, B knows %d", w.errs, w.lookLast())
	}
	w.errs = nil
	if err := w.lookCertificates([][]byte{row[0], row[2]}); err == nil { // a gap in the middle
		t.Fatal("the codec lets a row with a gap out")
	}
	// the first two, doubled, late, what B knows and more, only the last one again
	for _, part := range [][][]byte{row[:2], row[:2], row[:1], row, row[3:]} {
		if err := w.lookCertificates(part); err != nil {
			t.Fatal(err)
		}
	}
	w.ok()
	if w.lookLast() != 4 {
		t.Fatalf("B knows %d", w.lookLast())
	}
	if err := w.lookCertificates([][]byte{row[3], row[2]}); err == nil || w.lookLast() != 4 { // backwards
		t.Fatalf("a row backwards: %v, B knows %d", err, w.lookLast())
	}
}

// B gets the fragment of A's write without the certificates that it lacks (48 was lost,
// or somebody sends past the End): it holds nothing and accepts nothing.
func TestLook4d2BDoesNotActWithoutTheCertificates(t *testing.T) {
	w := newWired(t)
	w.connectAll()
	w.writes(3)
	w.write(launchA)
	if e, err := w.advance(); err != nil || e.Kind != sequencer.Granted {
		t.Fatalf("%+v, %v", e, err)
	}
	o := w.origin(launchA)
	o.stage()
	w.log = nil
	if err := (sender{w, launchA, launchB}).Data(t.Context(), o.whole); err != nil {
		t.Fatal(err)
	}
	w.run()
	if _, held := w.b.Writes().Holding(o.grant); held || len(w.errs) != 1 {
		t.Fatalf("B holds the slot: %v; sessions ended %v; %q", held, w.errs, w.log)
	}
	for _, what := range w.log {
		if what == "acceptance" {
			t.Fatalf("B accepted: %q", w.log)
		}
	}
	// With them, on the same slot, it does; and certificates of the slot that is now open
	// at B, or behind it, B does not take beside it.
	w.errs = nil
	w.ends[launchA].Opened(o.grant)
	if err := w.ends[launchA].Data(t.Context(), launchB, o.whole, sender{w, launchA, launchB}); err != nil {
		t.Fatal(err)
	}
	w.run()
	w.ok()
	if _, held := w.b.Writes().Holding(o.grant); !held {
		t.Fatalf("B does not hold the slot: %q", w.log)
	}
	if w.b.Known().Last != nil {
		t.Fatal("B gives a word beside its open slot")
	}
}
