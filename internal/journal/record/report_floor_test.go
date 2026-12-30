package record

import (
	"bytes"
	"encoding/binary"
	"testing"
)

// flooredReport is a report of launch1 about launch0, whose frames below 5 are behind a floor.
func flooredReport(f *lifetimeFixture) (NormalRecord, LifetimeReport) {
	at := func(n uint64, kind uint16, b byte) NormalRef {
		return NormalRef{Stream: f.g.Origin, Sequence: n, Creator: f.launch0, Kind: kind, SHA256: Hash{b}}
	}
	last, fragment := at(6, NormalResultKind, 6), at(5, NormalFragmentKind, 5)
	p := f.report(f.launch0, f.launch1, fixtureUUID(0xe1), 6, &last, []NormalRef{fragment})
	p.Results = []NormalRef{last}
	p.Floor = &ReportFloor{Slot: 2, Through: 4, Last: at(4, NormalResultKind, 4), Prefix: Hash{9}}
	return f.origin(7, f.launch1, p), p
}

func TestAReportWithAFloor(t *testing.T) {
	f := newLifetimeFixture(t)
	r, p := flooredReport(f)
	raw, err := EncodeNormal(r)
	if err != nil {
		t.Fatal(err)
	}
	if got := binary.BigEndian.Uint16(raw[10:]); got != normalFloorMinor {
		t.Fatalf("minor %d", got)
	}
	back, err := DecodeNormal(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got := back.Payload.(LifetimeReport); !got.Floor.Equal(p.Floor) || got.Floor.At() != 4 {
		t.Fatalf("floor %+v", got.Floor)
	}
	if again, err := EncodeNormal(back); err != nil || !bytes.Equal(again, raw) {
		t.Fatalf("other bytes the second time: %v", err)
	}
	// Without the floor the bytes are the old ones, but for the minor, the lengths and the sum.
	p.Floor = nil
	r.Payload = p
	plain, err := EncodeNormal(r)
	if err != nil || len(plain) >= len(raw) || !bytes.HasPrefix(raw[24:], plain[24:len(plain)-4]) {
		t.Fatalf("the floor is not behind the old fields: %v", err)
	}
	// An older program has only minor 1, so it says Unsupported. Here the content decides.
	for i, x := range [][]byte{withMinor(raw, 1), withMinor(plain, normalFloorMinor), withMinor(raw, 5)} {
		if _, err := DecodeNormal(x); err == nil {
			t.Fatal("a minor that does not fit was taken", i)
		}
	}
	for n := len(plain) - 4; n < len(raw)-4; n++ { // a floor that is cut off
		short, err := envelope("HFSNREC\x00", NormalLifetimeReportKind, normalFloorMinor, raw[24:n])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := DecodeNormal(short); err == nil {
			t.Fatalf("a floor of %d bytes was taken", n-len(plain)+4)
		}
	}
}

func TestAFloorIsCheckedInItsReport(t *testing.T) {
	f := newLifetimeFixture(t)
	for name, edit := range map[string]func(p *LifetimeReport){
		"slot 1":                func(p *LifetimeReport) { p.Floor.Slot = 1 },
		"nothing below":         func(p *LifetimeReport) { p.Floor.Through, p.Floor.Last.Sequence = 0, 0 },
		"nothing above":         func(p *LifetimeReport) { p.Floor.Through, p.Floor.Last.Sequence = 6, 6 },
		"last elsewhere":        func(p *LifetimeReport) { p.Floor.Last.Sequence = 3 },
		"last in another":       func(p *LifetimeReport) { p.Floor.Last.Stream.Journal = fixtureUUID(0xee) },
		"last by another node":  func(p *LifetimeReport) { p.Floor.Last.Creator.Node = fixtureUUID(0xee) },
		"a listed frame at it":  func(p *LifetimeReport) { p.Floor.Through, p.Floor.Last.Sequence = 5, 5 },
		"a listed frame under":  func(p *LifetimeReport) { p.Fragments[0].Sequence = 2 },
		"no end of the journal": func(p *LifetimeReport) { p.VerifiedThrough, p.Last = 0, nil },
	} {
		t.Run(name, func(t *testing.T) {
			r, p := flooredReport(f)
			edit(&p)
			r.Payload = p
			if _, err := EncodeNormal(r); err == nil {
				t.Fatal("taken")
			}
		})
	}
}

// A graph that starts at a base may name what lies below, and only that. Rules that need a
// frame still need it.
func TestAGraphAboveABase(t *testing.T) {
	f := newLifetimeFixture(t)
	w := f.workedExample(t)
	decline := f.add(t, w.decline)
	if err := f.verify(); err != nil {
		t.Fatal(err)
	}
	above := func(base GraphBase, gone ...NormalRef) error {
		frames := map[NormalRef][]byte{}
		for ref, raw := range f.frames {
			frames[ref] = raw
		}
		for _, ref := range gone {
			delete(frames, ref)
		}
		r := f.recovery()
		var nodes []RecoveryNode
		for _, n := range r.Graph {
			if _, held := frames[n.Frame]; !held {
				continue
			}
			deps, err := base.Dependencies(frames[n.Frame], frames)
			if err != nil {
				t.Fatal(err)
			}
			n.Dependencies = sortedRefs(deps)
			nodes = append(nodes, n)
		}
		r.Graph = nodes
		return VerifyNormalGraphAbove(r, frames, f.installed, base)
	}
	own := w.sigma1.Stream
	if err := above(nil); err != nil {
		t.Fatal(err)
	}
	if err := above(GraphBase{own: 2}, w.sigma1); err != nil { // nobody needs the first seal
		t.Fatal(err)
	}
	if err := above(nil, w.r1); err == nil {
		t.Fatal("a frame is missing, and there is no base")
	}
	if err := above(GraphBase{f.g.Origin: 1}, w.r1, w.sigma1); err == nil {
		t.Fatal("a frame above the base is missing")
	}
	if err := above(GraphBase{f.g.Origin: 2}, w.r1, w.sigma1); err != nil {
		t.Fatal(err)
	}
	if err := above(GraphBase{f.g.Origin: 1}, w.fragment); err == nil {
		t.Fatalf("choice %d without its fragment was taken", decline.Sequence)
	}
	if err := above(GraphBase{own: 1}, w.grant); err == nil {
		t.Fatal("a choice without its grant was taken")
	}
	if err := above(GraphBase{f.g.Origin: 3}, w.r2b); err == nil {
		t.Fatal("a seal without its report was taken")
	}
	// A frame that is at hand must still be named, wherever it lies.
	r := f.recovery()
	for i, n := range r.Graph {
		if n.Frame == w.r1 {
			r.Graph[i].Dependencies = []NormalRef{}
		}
	}
	if err := VerifyNormalGraphAbove(r, f.frames, f.installed, GraphBase{f.g.Origin: 9}); err == nil {
		t.Fatal("an omitted dependency was taken")
	}
}
