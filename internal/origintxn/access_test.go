package origintxn

import (
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// publishCut records the cut the sequencer reports while Publish runs.
type publishCut struct {
	*fakePlanner
	seq  *Sequencer
	cuts []*record.SelectedRef
}

func (p *publishCut) Publish(id record.TxnID, generation uint64) {
	p.cuts = append(p.cuts, p.seq.Cut())
	p.fakePlanner.Publish(id, generation)
}

// Inside Publish the cut is COMPLETE's own selection, and its frames resolve.
func TestCutInsidePublishIsTheProtectedComplete(t *testing.T) {
	r := newRig(t, BugNone)
	if r.seq.Cut() != nil {
		t.Fatal("a cut before the first slot")
	}
	planner := &publishCut{fakePlanner: r.planner, seq: r.seq}
	r.seq.cfg.Planner = planner
	r.setup(r.lw)
	id := r.execute(r.lw, 1, "b")
	r.run()
	r.clean()
	if len(planner.cuts) != 1 || planner.cuts[0] == nil {
		t.Fatalf("cuts %v", planner.cuts)
	}
	selection, ok := r.seq.Frame(planner.cuts[0].Certificate)
	if !ok {
		t.Fatal("no selection frame")
	}
	rec, err := record.DecodeNormal(selection)
	if err != nil {
		t.Fatal(err)
	}
	raw, ok := r.seq.Frame(rec.Payload.(record.SlotSelection).Grant)
	if !ok {
		t.Fatal("no grant frame")
	}
	if rec, err = record.DecodeNormal(raw); err != nil {
		t.Fatal(err)
	}
	if c, ok := rec.Payload.(record.TxnComplete); !ok || c.ID.Request != id {
		t.Fatalf("the publish cut selects %T", rec.Payload)
	}
	// Returned values are copies.
	raw[0] ^= 1
	again, _ := r.seq.Frame(rec.Payload.(record.TxnComplete).Barrier)
	if again == nil || r.seq.Verify() != nil {
		t.Fatal("a caller changed a retained frame")
	}
	planner.cuts[0].Slot.Serial = 0
	if r.seq.Cut().Slot.Serial == 0 {
		t.Fatal("a caller changed the cut")
	}
}

func TestProgressFollowsTheProtectedPhases(t *testing.T) {
	r := newRig(t, BugNone)
	if r.seq.SessionOpen(r.session) {
		t.Fatal("session open before its grant")
	}
	r.setup(r.lw)
	if !r.seq.SessionOpen(r.session) {
		t.Fatal("session not open")
	}
	if _, ok := r.seq.Progress(record.RequestID{Session: r.session, Number: 9}); ok {
		t.Fatal("progress of an unknown request")
	}
	want := []Progress{
		{},
		{Claimed: true, Stage: fsapi.Claimed},
		{Claimed: true, Stage: fsapi.Bound},
		{Claimed: true, Stage: fsapi.Preparing},
		{Claimed: true, Stage: fsapi.Deciding},
		{Claimed: true, Stage: fsapi.Installing, Commit: true},
		{Claimed: true}, // terminal
	}
	var seen []Progress
	var id record.RequestID
	r.hold = func(Message) bool {
		p, ok := r.seq.Progress(id)
		if !ok {
			t.Fatal("no progress for a running request")
		}
		p.Reply = Reply{}
		if len(seen) == 0 || seen[len(seen)-1] != p {
			seen = append(seen, p)
		}
		return false
	}
	id = r.execute(r.lw, 1, "b")
	r.run()
	r.clean()
	if len(seen) != len(want) {
		t.Fatalf("stages %+v", seen)
	}
	for i := range want {
		if seen[i] != want[i] {
			t.Fatalf("stage %d: %+v, want %+v", i, seen[i], want[i])
		}
	}
	if p, _ := r.seq.Progress(id); p.Reply.State != Committed || p.Reply.Outcome == nil {
		t.Fatalf("terminal progress %+v", p)
	}
}
