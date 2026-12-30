package normalnode

import (
	"reflect"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/replication/verify"
	"git.buetow.org/homelabfs/internal/storage"
)

// A replica takes what A and C really wrote when C stopped at any message of a write and
// its new launch ended that. The world is that of TestOpenWriteAtEveryMessage.
func TestReplicaTakesTheOpenWriteAtEveryMessage(t *testing.T) {
	seen := map[string]int{}
	for i := range int64(28) {
		o := openSealOf(t, 9100+uint64(i/2+1), i/2+1, i%2 == 1)
		p := o.s.Reports[0].Payload
		o.a.stated = statedDurable{} // as if C's word had been lost, see there
		if !o.seal(o.tail) {
			t.Fatalf("message %d: no seal", i/2+1)
		}
		kind, behind := "none", [][]byte{o.s.Reports[0].Raw}
		open := len(o.tail) != 0 && len(p.Fragments) == 2 && len(p.Results) < 2
		var w record.OpenWrite
		if open {
			w, kind = o.write(), "decided"
		}
		next := p.VerifiedThrough + 2
		var added [][]byte
		switch {
		case o.ticket.Unstaged() != nil:
			kind, open = "unsaved", true
			w = o.stage(o.ticket.Unstaged(), next, o.x.successor)
			added = [][]byte{w.Fragment, o.choice(w, 2, next+1, o.x.successor)}
		case open && w.Choice == nil:
			kind, added = "saved", [][]byte{o.choice(w, 2, next, o.x.successor)}
		case len(p.Results) == 2:
			kind = "finished"
		}
		seen[kind]++
		if err := o.activateWith(added...); err != nil {
			t.Fatal(err)
		}
		behind = append(behind, added...)
		if open {
			choice := w.Choice
			if choice == nil {
				choice = added[len(added)-1]
			}
			raw := o.result(w, choice, next+uint64(len(added)), o.x.successor)
			if err := o.ticket.finish(t.Context(), raw); err != nil {
				t.Fatal(err)
			}
			behind = append(behind, raw)
		}
		o.replays(kind, behind)
	}
	t.Log(seen)
	for _, kind := range []string{"unsaved", "saved", "decided", "finished"} {
		if seen[kind] == 0 {
			t.Errorf("no message leaves %q", kind)
		}
	}
}

// replays checks all slots from the frames on both disks and those behind the report, and
// compares the evidence with that in A's view.
func (o *openSeal) replays(kind string, behind [][]byte) {
	t := o.c.t
	t.Helper()
	h := &finishedSlot{t: t, frames: verify.FrameMap{}, streams: map[record.OriginStream][]record.NormalRef{}}
	a := o.c.nodes[roleA]
	scan, err := recovery.ScanStream(t.Context(), o.c.disks[roleA], originStream(o.c.authority, a.launch.Node, a.r.roles.cfg.Journal), segment.OriginLimits{})
	if err != nil {
		t.Fatal(err)
	}
	var through record.SelectedRef
	for _, f := range scan.Frames {
		h.hold(f.Raw)
		if s, ok := f.Record.Payload.(record.SlotSelection); ok {
			through = record.SelectedRef{Slot: s.Slot, Certificate: f.Ref}
		}
	}
	for _, f := range scanOfC(t, o.c).Frames {
		if f.Ref.Sequence <= o.s.Reports[0].Payload.VerifiedThrough { // without what a cut took
			h.hold(f.Raw)
		}
	}
	for _, raw := range behind {
		h.hold(raw)
	}
	h.a = scan.Frames[0].Ref.Stream
	hash := h.first().Baseline
	snapshot, _, err := EmptyBaseline{Limits: storeLimits, MaxBytes: 1 << 20, Shared: true}.BaselineFor(t.Context(), o.c.authority)
	if err != nil {
		t.Fatal(err)
	}
	suffix, err := fsservice.GenesisSuffix(hash, through, 8, h)
	if err != nil {
		t.Fatalf("%s: %v", kind, err)
	}
	check, err := fsservice.CheckGenesisPublications(o.c.authority, hash, h)
	if err != nil {
		t.Fatal(err)
	}
	theirs := map[uint64]logicalview.Claim{}
	for _, c := range o.a.view.Claims() {
		theirs[c.Stage.Slot.Serial] = c
	}
	for i := range int(through.Slot.Serial) {
		c, err := suffix.Next(t.Context(), i, snapshot.Image)
		if err != nil {
			t.Fatalf("%s, slot %d: %v", kind, i+1, err)
		}
		if err := check(t.Context(), storage.CopyImage(snapshot.Image), c); err != nil {
			t.Fatalf("%s, slot %d: %v", kind, i+1, err)
		}
		if a, ok := theirs[uint64(i+1)]; ok && (!reflect.DeepEqual(a.Evidence.Sources, c.Evidence.Sources) || !reflect.DeepEqual(a.Evidence.Acceptances, c.Evidence.Acceptances)) {
			t.Errorf("%s, slot %d: A has %+v, the replay %+v", kind, i+1, a.Evidence.Sources, c.Evidence.Sources)
		}
		if !c.Evidence.NoEffect {
			if snapshot, err = storage.Project(t.Context(), snapshot, c.Stage.Operations, storage.Limits{}, 1<<20); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// stages is the fragment of by for the grant that C's first launch never saved.
func (h *finishedSlot) stages(by record.Launch) {
	h.part = h.appends(h.c, by, h.g.Operation, record.OriginFragment{GrantBytes: h.frames[h.grant]})
}

// unsavedSlot is openWrite of a slot whose fragment never came to C's disk.
func unsavedSlot(t *testing.T, v *viewWorld, slot uint64) *finishedSlot {
	h := openWrite(t, v, slot, false)
	delete(h.frames, h.part)
	h.streams[h.c] = h.streams[h.c][:len(h.streams[h.c])-1]
	h.ledger = func(l *recovery.Ledger) { l.FirstReturn = true }
	return h
}

// C's new launch saves the grant itself behind its report, and declines it.
func TestReplicaTakesStageThenDecline(t *testing.T) {
	v := successorWorld(t, 7691)
	next := record.Launch{Node: v.nodes[roleC].launch.Node, Incarnation: id(201)}
	other := record.Launch{Node: next.Node, Incarnation: id(211)}
	ends := func(h *finishedSlot, by record.Launch, outcome uint8) {
		h.chooses(by, outcome)
		h.selects()
		h.results(by)
	}
	h := unsavedSlot(t, v, 2)
	h.succeeds(next)
	h.stages(next)
	ends(h, next, 2)
	s, err := h.replays(v)
	if err != nil || !noEffect(s, 2) {
		t.Fatal(err)
	}
	closeReplicaView(t, s)
	for name, tc := range map[string]struct {
		saved bool
		build func(h *finishedSlot)
		why   string
	}{
		"no seal": {false, func(h *finishedSlot) {
			h.stages(next)
			ends(h, next, 2)
		}, "without a lifetime seal"},
		"COMMIT": {false, func(h *finishedSlot) {
			h.succeeds(next)
			h.stages(next)
			ends(h, next, 1)
		}, "choice not made by the origin"},
		"seal does not call it unresolved": {false, func(h *finishedSlot) {
			h.forges(next, func(_ *record.LifetimeReport, s *record.LifetimeSeal) { s.Unresolved = nil })
			h.stages(next)
			ends(h, next, 2)
		}, "says otherwise about this grant"},
		"the first launch had saved it": {true, func(h *finishedSlot) {
			h.succeeds(next)
			h.stages(next)
			ends(h, next, 2)
		}, "who staged the grant"},
		"before the report": {false, func(h *finishedSlot) {
			h.forges(next, func(r *record.LifetimeReport, _ *record.LifetimeSeal) {
				h.stages(next)
				r.VerifiedThrough, r.Last = h.part.Sequence, &h.part
			})
			ends(h, next, 2)
		}, "who staged the grant"},
		"by a third launch": {false, func(h *finishedSlot) {
			h.succeeds(next)
			h.stages(other)
			ends(h, next, 2)
		}, "without a complete origin-local grant fragment"},
	} {
		h := unsavedSlot(t, v, 2)
		if tc.saved {
			h = openWrite(t, v, 2, false)
		}
		tc.build(h)
		h.refused(v, name, fsapi.Invalid, tc.why)
	}
}
