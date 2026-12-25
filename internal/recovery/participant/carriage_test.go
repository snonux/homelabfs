package participant

import (
	"bytes"
	"errors"
	"reflect"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/vfs"
)

// carried sends payload through the control codec under the header of r.
func carried(t *testing.T, r Request, payload any, back bool) any {
	t.Helper()
	h := record.ControlHeader{Authority: r.Closes[0].Predecessor, Closure: record.UUID{15: 1}, Sender: record.Launch{Node: record.UUID{15: 2}, Incarnation: record.UUID{15: 3}}, Receiver: r.To, Session: record.UUID{15: 4}}
	if back {
		h.Sender, h.Receiver = h.Receiver, h.Sender
	}
	b, err := record.EncodeControl(record.NormalControl{Header: h, Payload: payload})
	if err != nil {
		t.Fatal(err)
	}
	c, err := record.DecodeControl(b)
	if err != nil {
		t.Fatal(err)
	}
	return c.Payload
}

// The requests of all four steps and their stored answers pass kinds 49 and 50 unchanged.
func TestRequestAndAnswerFitTheirMessages(t *testing.T) {
	self := launch(nodeA, life1)
	d := start(t, newDisk(t, 1, vfs.Lose), self)
	for _, step := range []uint16{StepGate, StepPreserve, StepPromise, StepRights} {
		for _, trigger := range []transition.Trigger{transition.TriggerCold, transition.TriggerSequencer} {
			r := requestTo(t, step, self)
			r.Trigger = trigger
			ask := record.StepAsk{Ask: record.UUID{15: 9}, Attempt: r.Key.Attempt, Step: r.Key.Code, To: r.To, Trigger: uint8(r.Trigger)}
			for _, c := range r.Closes {
				ask.Closes = append(ask.Closes, record.StepClose{Predecessor: c.Predecessor, Promise: c.Promise})
			}
			got := carried(t, r, ask, false).(record.StepAsk)
			back := Request{Cluster: r.Cluster, Key: transition.Key{Attempt: got.Attempt, Code: got.Step, Instance: got.To.Node}, To: got.To, Trigger: transition.Trigger(got.Trigger)}
			for _, c := range got.Closes {
				back.Closes = append(back.Closes, Close{Predecessor: c.Predecessor, Promise: c.Promise})
			}
			if back.check() != nil || back.digest() != r.digest() {
				t.Fatalf("step %d: another request came out", step)
			}
		}
		r := requestTo(t, step, self)
		resp, err := d.node.Handle(t.Context(), r)
		if err != nil {
			t.Fatal(err)
		}
		if got := carried(t, r, record.StepAnswer{Ask: record.UUID{15: 9}, Answer: resp.Answer}, true); !bytes.Equal(got.(record.StepAnswer).Answer, resp.Answer) {
			t.Fatalf("step %d: another answer came out", step)
		}
	}
}

// The largest record that can be stored is the largest that kind 50 takes.
func TestLargestAnswerFitsItsMessage(t *testing.T) {
	b, err := seal(answerMagic, make([]byte, maxRecordBytes-headerBytes-4))
	if err != nil || len(b) != record.MaxStepAnswer {
		t.Fatalf("%d bytes, %v", len(b), err)
	}
	r := requestTo(t, StepGate, launch(nodeA, life1))
	carried(t, r, record.StepAnswer{Ask: record.UUID{15: 9}, Answer: b}, true)
	if _, err := seal(answerMagic, make([]byte, maxRecordBytes-headerBytes-3)); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("one byte more: %v", err)
	}
	if maxCloses != 32 {
		t.Fatal("kind 49 takes 32 predecessors")
	}
}

// The numbers of the message are those of this package.
func TestStepNumbersAreOne(t *testing.T) {
	mine := []Reason{ReasonRevision, ReasonExhausted, ReasonRetired, ReasonInvalid, ReasonSize, ReasonConflict, ReasonSharedVolume}
	theirs := []Reason{Reason(record.StepNeverRevision), Reason(record.StepNeverExhausted), Reason(record.StepNeverRetired), Reason(record.StepNeverInvalid), Reason(record.StepNeverSize), Reason(record.StepNeverConflict), Reason(record.StepNeverSharedVolume)}
	if !reflect.DeepEqual(mine, theirs) {
		t.Fatalf("%v, %v", mine, theirs)
	}
}
