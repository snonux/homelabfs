package normalnode

import (
	"bytes"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
)

// secondReturn is A after C's completed return, and what C's launch after that one gives
// it. The launch between wrote nothing but what ended the open write.
func secondReturn(t *testing.T, cut bool) (*openSeal, recovery.Scan) {
	t.Helper()
	var o *openSeal
	var frames [][]byte
	if cut {
		o = unsaved(t)
	} else {
		o = openSealWith(t, 0, 0)
	}
	scan := scanOfC(t, o.c)
	scan.Frames = scan.Frames[:o.s.Reports[0].Payload.VerifiedThrough]
	if !o.seal(o.tail) {
		t.Fatal("no first seal")
	}
	at, w := o.ticket.report.Sequence+1, record.OpenWrite{}
	if cut {
		w = o.stage(o.ticket.Unstaged(), at, o.x.successor)
		frames, at = append(frames, w.Fragment), at+1
	} else {
		w = o.write()
	}
	frames = append(frames, o.choice(w, 2, at, o.x.successor))
	if err := o.ticket.applyPublished(t.Context(), o.x, o.s.Reports[0].Raw, frames, false); err != nil {
		t.Fatal(err)
	}
	result := o.result(w, frames[len(frames)-1], at+1, o.x.successor)
	if o.a.returns.count() != 0 {
		t.Fatal("the return is complete without the result")
	}
	if err := o.ticket.finish(t.Context(), result); err != nil {
		t.Fatal(err)
	}
	o.admitted()
	if o.a.returns.count() != 1 {
		t.Fatalf("%d returns", o.a.returns.count())
	}
	for _, raw := range append([][]byte{o.s.Reports[0].Raw}, append(frames, result)...) {
		scan.Frames = append(scan.Frames, frameOf(t, raw))
	}
	return o.next(scan, 0x71), scan
}

// admitted is the end of admitSuccessor: this world has no endpoint to pin.
func (o *openSeal) admitted() {
	o.latched()
	r := o.c.nodes[roleA].r
	r.mu.Lock()
	defer r.mu.Unlock()
	r.unlatchLocked(o.ticket.prior, o.x.old.Node)
}

func frameOf(t *testing.T, raw []byte) recovery.Frame {
	t.Helper()
	ref, err := record.NormalReference(raw)
	if err != nil {
		t.Fatal(err)
	}
	f, err := record.DecodeNormal(raw)
	if err != nil {
		t.Fatal(err)
	}
	return recovery.Frame{Ref: ref, Record: f, Raw: raw}
}

// next is the return of the launch after o's, from a disk with scan.
func (o *openSeal) next(scan recovery.Scan, n byte) *openSeal {
	t := o.c.t
	t.Helper()
	last := &scan.Frames[len(scan.Frames)-1].Ref
	scan.Inspection.VerifiedThrough, scan.Inspection.Last = uint64(len(scan.Frames)), last
	old, next := o.x.successor, record.Launch{Node: o.x.old.Node, Incarnation: record.UUID{n}}
	att := segment.ExclusionAttestation{Cluster: o.c.authority.Cluster, Old: old, Successor: next, Boot: record.UUID{n, 1},
		LocalCache: segment.CacheBootChanged, Clients: segment.ClientsNone, Revocations: []record.Launch{o.c.authority.Sequencer}}
	raw, err := segment.EncodeExclusionAttestation(att)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := segment.ExclusionAttestationHash(att)
	if err != nil {
		t.Fatal(err)
	}
	s := recovery.Submission{Old: old, Successor: next, Attempt: record.UUID{n, 2}, Attestation: raw, Exclusion: digest}
	s.Reports, err = recovery.BuildReports(scan, recovery.ReportInput{Authority: o.ticket.prior.hash, Previous: old, Successor: next, Attempt: s.Attempt, Exclusion: digest})
	if err != nil || len(s.Reports) != 1 {
		t.Fatalf("%d reports: %v", len(s.Reports), err)
	}
	out := &openSeal{c: o.c, a: o.a, s: s, tail: recovery.LastFrames(scan.Frames)}
	sessions := RestartSessions{Node: o.c.hosts[roleA]}
	desc, err := sessions.Advertise()
	if err != nil {
		t.Fatal(err)
	}
	if err := sessions.Negotiate(cluster.Identity{Node: next.Node, Incarnation: next.Incarnation, Cluster: o.c.authority.Cluster}, id(199), desc); err != nil {
		t.Fatal(err)
	}
	out.x = serialExclusion{authority: o.c.authority, old: old, successor: next, attempt: s.Attempt, exclusion: digest, continuous: true}
	out.ticket = &RestartSeal{sessions: sessions, prior: o.c.nodes[roleA].r.exclusion(next.Node), report: s.Reports[0].Ref, attestation: raw, exclusion: &out.x, proposal: s.Reports[0].Raw}
	return out
}

// C comes back a second time, and a third time, after it wrote nothing in between.
func TestReturnsAgain(t *testing.T) {
	for _, cut := range []bool{false, true} {
		o, scan := secondReturn(t, cut)
		for i := range 3 {
			if !o.seal(o.tail) || o.ticket.Unstaged() != nil {
				t.Fatalf("cut %v: A does not seal return %d", cut, i+2)
			}
			if err := o.ticket.applyPublished(t.Context(), o.x, o.s.Reports[0].Raw, nil, false); err != nil {
				t.Fatalf("cut %v, return %d: %v", cut, i+2, err)
			}
			o.admitted()
			if o.a.returns.count() != i+2 || !o.c.quiescent() {
				t.Fatalf("cut %v: %d returns", cut, o.a.returns.count())
			}
			scan.Frames = append(slices.Clip(scan.Frames), frameOf(t, o.s.Reports[0].Raw))
			o = o.next(scan, 0x72+byte(i))
		}
	}
}

// A seals a later return only with the reports of all earlier ones, each byte as A has it.
func TestReturnsAgainRefuses(t *testing.T) {
	first := func(o *openSeal) []byte { return o.tail[0] }
	for what, change := range map[string]func(o *openSeal) [][]byte{
		"no earlier report":     func(o *openSeal) [][]byte { return o.tail[1:] },
		"the report twice":      func(o *openSeal) [][]byte { return slices.Insert(slices.Clone(o.tail), 0, first(o)) },
		"the report of now too": func(o *openSeal) [][]byte { return slices.Insert(slices.Clone(o.tail), 1, o.s.Reports[0].Raw) },
		"another report": func(o *openSeal) [][]byte {
			return slices.Replace(slices.Clone(o.tail), 0, 1, retimed(t, first(o)))
		},
	} {
		o, _ := secondReturn(t, false)
		if ref, err := record.NormalReference(first(o)); err != nil || ref.Kind != record.NormalLifetimeReportKind {
			t.Fatal("no report before the last frames")
		}
		if o.seal(change(o)) {
			t.Errorf("%s: sealed", what)
		}
		o.latched()
	}
}

// What an earlier launch wrote is fixed: C's disk may neither lack a frame of it nor have
// another one there.
func TestReturnsAgainWithADamagedPast(t *testing.T) {
	alone := 0
	for what, change := range map[string]func(o *openSeal, frames []recovery.Frame) []recovery.Frame{
		"the end is lost": func(_ *openSeal, f []recovery.Frame) []recovery.Frame { return f[:len(f)-1] },
		"the DECLINE too": func(_ *openSeal, f []recovery.Frame) []recovery.Frame { return f[:len(f)-2] },
		"one frame more": func(_ *openSeal, f []recovery.Frame) []recovery.Frame {
			last := f[len(f)-1]
			r := last.Record
			r.Sequence++
			raw, err := record.EncodeNormal(r)
			if err != nil {
				t.Fatal(err)
			}
			return append(f, frameOf(t, raw))
		},
	} {
		o, scan := secondReturn(t, false)
		before := slices.Clone(scan.Frames)
		scan.Frames = change(o, slices.Clone(scan.Frames))
		damaged := *o
		damaged.x.successor = o.x.old // next takes the launch before
		damaged.ticket = o.ticket
		d := damaged.rebuild(scan)
		if d == nil { // C itself sees a write of the launch before without an end, and stops
			alone++
			continue
		}
		if d.seal(d.tail) {
			t.Errorf("%s: sealed", what)
		}
		d.latched()
		if !bytes.Equal(before[0].Raw, scan.Frames[0].Raw) {
			t.Fatal("the test changed the wrong frame")
		}
	}
	if alone != 2 {
		t.Fatalf("C stops by itself %d times", alone)
	}
}

// rebuild is o with a report about scan instead, or nil if that needs more than one.
func (o *openSeal) rebuild(scan recovery.Scan) *openSeal {
	t := o.c.t
	t.Helper()
	last := &scan.Frames[len(scan.Frames)-1].Ref
	scan.Inspection.VerifiedThrough, scan.Inspection.Last = uint64(len(scan.Frames)), last
	reports, err := recovery.BuildReports(scan, recovery.ReportInput{Authority: o.ticket.prior.hash, Previous: o.x.old, Successor: o.s.Successor, Attempt: o.s.Attempt, Exclusion: o.s.Exclusion})
	if err != nil {
		t.Fatal(err)
	}
	if len(reports) != 1 {
		return nil
	}
	out := *o
	out.x.successor = o.s.Successor
	out.s.Reports, out.tail = reports, recovery.LastFrames(scan.Frames)
	ticket := *o.ticket
	ticket.exclusion, ticket.report, ticket.proposal = &out.x, reports[0].Ref, reports[0].Raw
	out.ticket = &ticket
	return &out
}

// A return that A did not complete is C's last one.
func TestReturnThatFailedIsTheLast(t *testing.T) {
	o := openSealWith(t, 0, 0)
	if !o.seal(o.tail) {
		t.Fatal("no first seal")
	}
	w := o.write()
	decline := o.choice(w, 2, o.ticket.report.Sequence+1, o.x.successor)
	if err := o.ticket.applyPublished(t.Context(), o.x, o.s.Reports[0].Raw, [][]byte{decline}, false); err != nil {
		t.Fatal(err)
	}
	if o.ticket.Certificate() == nil || o.a.returns.count() != 0 {
		t.Fatal("the return ended without a result")
	}
	o.latched()
	sessions := RestartSessions{Node: o.c.hosts[roleA]}
	desc, err := sessions.Advertise()
	if err != nil {
		t.Fatal(err)
	}
	next := cluster.Identity{Node: o.x.old.Node, Incarnation: record.UUID{0x71}, Cluster: o.c.authority.Cluster}
	if err := sessions.Negotiate(next, id(199), desc); err == nil {
		t.Fatal("A talks to a launch after a return that failed")
	}
}
