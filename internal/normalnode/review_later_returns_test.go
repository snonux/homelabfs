package normalnode

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

// reviewComplete ends o's return as C's launch would, and gives what C's disk has then.
func reviewComplete(t *testing.T, o *openSeal, scan recovery.Scan) (recovery.Scan, string) {
	t.Helper()
	kind, at := "nothing open", o.ticket.report.Sequence+1
	var added [][]byte
	var w record.OpenWrite
	p := o.s.Reports[0].Payload
	n := recovery.OpenTail(scan.Frames)
	var last []byte
	switch {
	case o.ticket.Unstaged() != nil:
		kind = "unsaved"
		w = o.stage(o.ticket.Unstaged(), at, o.x.successor)
		last = o.choice(w, 2, at+1, o.x.successor)
		added = [][]byte{w.Fragment, last}
	case n > 0:
		var raws [][]byte
		for _, f := range scan.Frames[len(scan.Frames)-n:] {
			raws = append(raws, f.Raw)
		}
		w, _ = record.OpenWriteOf(raws)
		if last = w.Choice; last == nil {
			kind, last = "saved", o.choice(w, 2, at, o.x.successor)
			added = [][]byte{last}
		} else {
			kind = "decided"
		}
	case len(p.Results) > 0 && o.a.returns.count() == 0:
		kind = "finished or none"
	}
	if err := o.ticket.applyPublished(t.Context(), o.x, o.s.Reports[0].Raw, added, false); err != nil {
		t.Fatalf("%s: %v", kind, err)
	}
	if (o.ticket.Certificate() != nil) != (last != nil) {
		t.Fatalf("%s: certificate %v", kind, o.ticket.Certificate() != nil)
	}
	out := slices.Clip(slices.Clone(scan.Frames))
	for _, raw := range append([][]byte{o.s.Reports[0].Raw}, added...) {
		out = append(out, frameOf(t, raw))
	}
	if last != nil {
		raw := o.result(w, last, at+uint64(len(added)), o.x.successor)
		if err := o.ticket.finish(t.Context(), raw); err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		out = append(out, frameOf(t, raw))
	}
	o.admitted()
	scan.Frames = out
	return scan, kind
}

// Whatever C's first launch left at each message, with and without a torn or cut end, C
// comes back again and again after the launch that ended it.
func TestReviewLaterReturnsAfterEveryMessage(t *testing.T) {
	seen := map[string]int{}
	for i := range int64(28) {
		k := i/2 + 1
		o := openSealOf(t, 9100+uint64(k), k, i%2 == 1)
		told := false
		for _, said := range o.a.stated.assertions() {
			told = told || said.Through > o.s.Reports[0].Payload.VerifiedThrough
		}
		if told {
			continue
		}
		scan := scanOfC(t, o.c)
		scan.Frames = scan.Frames[:o.s.Reports[0].Payload.VerifiedThrough]
		if !o.seal(o.tail) {
			t.Fatalf("message %d: no first seal", k)
		}
		scan, kind := reviewComplete(t, o, scan)
		seen[kind]++
		slots := o.c.slots()
		for r := range 3 {
			o = o.next(scan, 0x71+byte(r))
			if !o.seal(o.tail) {
				t.Fatalf("message %d, %s: no seal at return %d", k, kind, r+2)
			}
			scan, _ = reviewComplete(t, o, scan)
			if got := o.c.slots(); !slices.Equal(got, slots) || !o.c.quiescent() {
				t.Fatalf("message %d: slots %q, want %q", k, got, slots)
			}
		}
	}
	t.Log(seen)
}

// The disk of C lost, or never had, what A knows of the launch between: A seals none.
func TestReviewLaterReturnBelowASWord(t *testing.T) {
	o, scan := secondReturn(t, false)
	// C's journal ends at the report of the launch between, A knows its DECLINE and result.
	last := len(scan.Frames)
	for cut := 1; cut <= 3; cut++ {
		short := scan
		short.Frames = scan.Frames[:last-cut]
		d := *o
		if b := (&d).rebuild(short); b != nil && b.seal(b.tail) {
			t.Errorf("sealed with %d frames less", cut)
		}
	}
}

// A torn frame behind the last whole one: A's seal takes it at each return, but never
// where A knows that C had more.
func TestReviewLaterReturnsWithATornEnd(t *testing.T) {
	o, scan := secondReturn(t, true)
	for r := range 4 {
		next := uint64(len(scan.Frames)) + 1
		torn := record.TornTail{Stream: scan.Stream, Sequence: next, Length: 100, SHA256: record.Hash{byte(r + 1)}}
		scan.Inspection.Torn = &torn
		last := &scan.Frames[len(scan.Frames)-1].Ref
		scan.Inspection.VerifiedThrough, scan.Inspection.Last = next-1, last
		reports, err := recovery.BuildReports(scan, recovery.ReportInput{Authority: o.ticket.prior.hash, Previous: o.x.old, Successor: o.x.successor, Attempt: o.s.Attempt, Exclusion: o.s.Exclusion})
		if err != nil || len(reports) != 1 {
			t.Fatalf("return %d: %d reports, %v", r+2, len(reports), err)
		}
		o.s.Reports = reports
		o.ticket.report, o.ticket.proposal = reports[0].Ref, reports[0].Raw
		o.tail = recovery.LastFrames(scan.Frames)
		if !o.seal(o.tail) {
			t.Fatalf("return %d: no seal", r+2)
		}
		scan, _ = reviewComplete(t, o, scan)
		scan.Inspection.Torn = nil
		o = o.next(scan, 0x72+byte(r))
	}
}

func (o *openSeal) reviewNegotiate(launch record.Launch, n byte) error {
	sessions := RestartSessions{Node: o.c.hosts[roleA]}
	desc, err := sessions.Advertise()
	if err != nil {
		o.c.t.Fatal(err)
	}
	return sessions.Negotiate(cluster.Identity{Node: launch.Node, Incarnation: launch.Incarnation, Cluster: o.c.authority.Cluster}, id(n), desc)
}

// A greeting of a launch that A had before must not take the latch: nobody could come
// back after that.
func TestReviewOldLaunchTakesTheLatch(t *testing.T) {
	o := openSealWith(t, 0, 0)
	scan := scanOfC(t, o.c)
	scan.Frames = scan.Frames[:o.s.Reports[0].Payload.VerifiedThrough]
	first := o.x.old
	if !o.seal(o.tail) {
		t.Fatal("no seal")
	}
	reviewComplete(t, o, scan)
	if err := o.reviewNegotiate(first, 197); err == nil {
		t.Errorf("A takes C's first launch again after its second one")
	}
	if err := o.reviewNegotiate(record.Launch{Node: first.Node, Incarnation: record.UUID{0x71}}, 198); err != nil {
		t.Errorf("C's third launch cannot come any more: %v", err)
	}
}

// Two launches in a row of which only one can come.
func TestReviewTwoNextLaunches(t *testing.T) {
	o, _ := secondReturn(t, false) // the third launch has greeted
	if err := o.reviewNegotiate(record.Launch{Node: o.x.old.Node, Incarnation: record.UUID{0x79}}, 197); err == nil {
		t.Fatal("two launches")
	}
	if err := o.reviewNegotiate(o.x.old, 197); err == nil {
		t.Fatal("the launch before")
	}
}

// A repeated end of a return changes nothing, and a ticket of an earlier return is dead.
func TestReviewOldTicketIsDead(t *testing.T) {
	o := openSealWith(t, 0, 0)
	scan := scanOfC(t, o.c)
	scan.Frames = scan.Frames[:o.s.Reports[0].Payload.VerifiedThrough]
	if !o.seal(o.tail) {
		t.Fatal("no seal")
	}
	scan, _ = reviewComplete(t, o, scan)
	old := o
	if err := old.activateWith(); err == nil {
		t.Fatal("activated twice")
	}
	n := o.next(scan, 0x71)
	if !n.seal(n.tail) {
		t.Fatal("no second seal")
	}
	if err := old.activateWith(); err == nil {
		t.Fatal("the old ticket activates")
	}
	if err := old.ticket.finish(t.Context(), scan.Frames[len(scan.Frames)-1].Raw); err == nil {
		t.Fatal("the old ticket finishes")
	}
	if err := n.activateWith(); err != nil || o.a.returns.count() != 2 {
		t.Fatalf("%d returns: %v", o.a.returns.count(), err)
	}
}

// As many returns as there may be, each with the exact parts that go over the wire.
func TestReviewAllReturns(t *testing.T) {
	o, scan := secondReturn(t, false)
	size := 0
	for r := 2; r <= 64; r++ {
		if !o.seal(o.tail) {
			t.Fatalf("return %d", r)
		}
		size = len(o.s.Attestation) + len(o.s.Reports[0].Raw)
		for _, raw := range o.tail {
			size += len(raw)
		}
		scan, _ = reviewComplete(t, o, scan)
		o = o.next(scan, 0x72+byte(r))
	}
	t.Logf("%d bytes in the last return, %d parts", size, len(o.tail)+1)
}
