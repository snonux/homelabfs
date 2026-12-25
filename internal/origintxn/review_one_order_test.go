package origintxn

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Review of "One order for ordinary and phase grants", F1. If A gives one serial
// twice, M is the only other party that could refuse the second grant. The
// ordinary memory role does (memory.checkOrder). The phase engine's one, through
// which every run goes, must do so as well before "not below its own last slot"
// can mean anything: here two grants of serial 1 both get all their acceptances.
func TestReviewPhaseMemoryRefusesASecondGrantOfOneSerial(t *testing.T) {
	r := newRig(t, BugNone)
	open := func(seq *Sequencer) {
		op := r.op()
		r.org[r.la].Own(op)
		if err := seq.OpenSession(r.la, op, r.session, record.Credentials{UID: 1000, GID: 1000}); err != nil {
			t.Fatal(err)
		}
	}
	open(r.seq)
	r.run()
	r.clean()
	first := r.seq
	cfg := first.cfg // the same A, which forgot its order
	r.alone(&cfg, 0)
	second, err := NewSequencer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	r.seq = second
	open(second)
	r.run()
	if first.serial != 1 || second.serial != 1 {
		t.Fatalf("serials %d and %d, want 1 twice", first.serial, second.serial)
	}
	if first.prev != nil && second.prev != nil {
		t.Fatalf("one M protected two different slots at serial 1: %x and %x", first.prev.Certificate.SHA256[:4], second.prev.Certificate.SHA256[:4])
	}
}
