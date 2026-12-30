package record

import (
	"bytes"
	"encoding/binary"
	"reflect"
	"strings"
	"testing"
)

// closeWithCuts is the report of a launch with frames up to 4 in one journal and a cut end behind them.
func closeWithCuts(t *testing.T) (NormalRecord, OriginCloseReport) {
	t.Helper()
	g := normalFixture(t)
	b, err := EncodeNormal(normalRecord(g, false, 1, g))
	if err != nil {
		t.Fatal(err)
	}
	ref, err := NormalReference(b)
	if err != nil {
		t.Fatal(err)
	}
	p := OriginCloseReport{Origin: g.OriginLaunch, Reporter: g.OriginLaunch, State: 3,
		Promise:   TransitionPromise{Transition: fixtureUUID(0xe0), PredecessorAuthority: g.Slot.Authority, RegistryRevision: 2, Epoch: 8, Term: 2, Exclusions: []NormalRef{ref}},
		Frontiers: []NormalFrontier{{Stream: g.Origin, Received: 4, Durable: 4}},
		Cuts:      []TornTail{{Stream: g.Origin, Sequence: 5, Length: 70, SHA256: Hash{1}}}}
	return normalRecord(g, true, 5, p), p
}

// A report with cut ends has a version of its own, and one without them has the bytes that it always had.
func TestACloseReportWithCutEnds(t *testing.T) {
	r, p := closeWithCuts(t)
	raw, err := EncodeNormal(r)
	if err != nil {
		t.Fatal(err)
	}
	if minor := binary.BigEndian.Uint16(raw[10:]); minor != normalCutsMinor {
		t.Fatalf("minor %d", minor)
	}
	back, err := DecodeNormal(raw)
	if err != nil || !reflect.DeepEqual(back.Payload.(OriginCloseReport).Cuts, p.Cuts) {
		t.Fatalf("%+v %v", back.Payload, err)
	}
	if again, err := EncodeNormal(back); err != nil || !bytes.Equal(again, raw) {
		t.Fatal("not the same bytes again", err)
	}
	p.Cuts = nil
	r.Payload = p
	if raw, err = EncodeNormal(r); err != nil || binary.BigEndian.Uint16(raw[10:]) != 0 {
		t.Fatal("a report without them", err)
	}
	if back, err = DecodeNormal(raw); err != nil || back.Payload.(OriginCloseReport).Cuts != nil {
		t.Fatal(back, err)
	}
	// The same bytes under the other version say nothing.
	binary.BigEndian.PutUint16(raw[10:], normalCutsMinor)
	kind, body := binary.BigEndian.Uint16(raw[12:]), raw[24:len(raw)-4]
	if raw, err = envelope("HFSNREC\x00", kind, normalCutsMinor, body); err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeNormal(raw); err == nil {
		t.Fatal("the version of cut ends without one")
	}
}

func TestCutEndsThatAreRefused(t *testing.T) {
	for name, ruin := range map[string]func(*OriginCloseReport){
		"of a disk with a mark":          func(p *OriginCloseReport) { p.State = 1 },
		"of an earlier launch":           func(p *OriginCloseReport) { p.Origin.Incarnation = fixtureUUID(0x77) },
		"not behind the last frame":      func(p *OriginCloseReport) { p.Cuts[0].Sequence = 6 },
		"in the place of the last frame": func(p *OriginCloseReport) { p.Cuts[0].Sequence = 4 },
		"of another node":                func(p *OriginCloseReport) { p.Cuts[0].Stream.Origin = fixtureUUID(0x78) },
		"twice in one journal": func(p *OriginCloseReport) {
			c := p.Cuts[0]
			c.Length++
			p.Cuts = append(p.Cuts, c)
		},
		"of a journal that it does not name": func(p *OriginCloseReport) { p.Cuts[0].Stream.Journal = fixtureUUID(0x79) },
	} {
		r, p := closeWithCuts(t)
		ruin(&p)
		r.Payload = p
		if _, err := EncodeNormal(r); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
	_, p := closeWithCuts(t)
	g := normalFixture(t)
	_, err := marshal(NormalRecovery{Authority: g.Authority, Predecessors: []NormalAuthority{g.Authority}, Reports: []OriginCloseReport{p}})
	if err == nil || !strings.Contains(err.Error(), "cut ends") {
		t.Fatalf("a recovery would lose them: %v", err)
	}
}
