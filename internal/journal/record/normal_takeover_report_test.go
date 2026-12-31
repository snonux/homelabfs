package record

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
)

func reportStream() OriginStream {
	return OriginStream{Cluster: fixtureUUID(1), Volume: fixtureUUID(2), Generation: fixtureUUID(3), Configuration: fixtureUUID(4), Epoch: 7, Origin: fixtureUUID(9), Journal: fixtureUUID(6)}
}

func reportAsk(what uint8) ReportAsk {
	there, _ := stepHeader()
	q := ReportAsk{Ask: fixtureUUID(0xe7), Attempt: fixtureUUID(0xe0), Promise: stepHash(0xc1), To: there.Receiver, What: what, Bytes: []byte{}}
	s := reportStream()
	switch what {
	case ReportRead:
		q.Stream, q.Through = &s, 9
		q.After = &NormalRef{Stream: s, Sequence: 3, Kind: NormalGrantKind, SHA256: stepHash(0xf1), Creator: Launch{fixtureUUID(9), fixtureUUID(10)}}
	case ReportStore:
		q.Stream = &s
	}
	if q.Gives() {
		q.Digest, q.Total, q.Offset, q.Bytes = stepHash(0xd1), 10, 4, []byte("bytes!")
	}
	return q
}

func reportPart(state uint8) ReportPart {
	_, back := stepHeader()
	a := ReportPart{Ask: fixtureUUID(0xe7), State: state, By: back.Sender, Bytes: []byte{}}
	switch state {
	case ReportTold:
		a.Digest, a.Total, a.Bytes = stepHash(0xd2), 9, []byte("the whole")
	case ReportMore:
		a.Digest, a.Total, a.Offset = stepHash(0xd1), 10, 4
	case ReportRefused:
	default:
		a.Detail = "why"
	}
	return a
}

func TestTakeoverReportRoundTrip(t *testing.T) {
	there, back := stepHeader()
	var all []NormalControl
	for what := ReportSeal; what <= ReportLast; what++ {
		all = append(all, NormalControl{there, reportAsk(what)})
	}
	for state := ReportTold; state <= ReportPerson; state++ {
		all = append(all, NormalControl{back, reportPart(state)})
	}
	ask, part := reportAsk(ReportStore), reportPart(ReportTold)
	ask.Total, ask.Offset, ask.Bytes = MaxReportWhole, MaxReportWhole-MaxReportPart, make([]byte, MaxReportPart)
	part.Total, part.Offset, part.Bytes = ask.Total, ask.Offset, ask.Bytes
	for i, c := range append(all, NormalControl{there, ask}, NormalControl{back, part}) {
		b, err := EncodeControl(c)
		if err != nil {
			t.Fatalf("%d: %v", i, err)
		}
		if got, err := DecodeControl(b); err != nil || !reflect.DeepEqual(got, c) || !StepControl(c.Payload) || len(b) > 1<<20-8<<10 {
			t.Fatalf("%d: %d bytes, %+v, %v", i, len(b), got, err)
		}
	}
}

// What is above a limit or does not belong to what is asked or said is refused by the field's name, at both ends.
func TestTakeoverReportLimits(t *testing.T) {
	there, back := stepHeader()
	refused := func(kind uint16, h ControlHeader, want string, v any) {
		t.Helper()
		if _, err := EncodeControl(NormalControl{h, v}); err == nil || !strings.Contains(err.Error(), want+": ") {
			t.Errorf("%s out: %v", want, err)
		}
		if got, err := DecodeControl(orderEnvelope(byte(kind), h, plain(nil, reflect.ValueOf(v)))); err == nil || !strings.Contains(err.Error(), want+": ") || got.Payload != nil {
			t.Errorf("%s in: %v", want, err)
		}
	}
	for _, c := range []struct {
		field string
		what  uint8
		edit  func(*ReportAsk)
	}{
		{"What", ReportSeal, func(q *ReportAsk) { q.What = 0 }},
		{"What", ReportSeal, func(q *ReportAsk) { q.What = ReportLast + 1 }},
		{"Ask", ReportSeal, func(q *ReportAsk) { q.Ask = UUID{} }},
		{"Attempt", ReportSeal, func(q *ReportAsk) { q.Attempt = UUID{} }},
		{"Promise", ReportSeal, func(q *ReportAsk) { q.Promise = Hash{} }},
		{"To", ReportSeal, func(q *ReportAsk) { q.To.Node = fixtureUUID(0x77) }},
		{"Stream", ReportSeal, func(q *ReportAsk) { s := reportStream(); q.Stream = &s }},
		{"Stream", ReportStore, func(q *ReportAsk) { q.Stream = nil }},
		{"Through", ReportRead, func(q *ReportAsk) { q.Through, q.After = 0, nil }},
		{"Through", ReportStore, func(q *ReportAsk) { q.Through = 1 }},
		{"After", ReportStore, func(q *ReportAsk) { q.After = reportAsk(ReportRead).After }},
		{"After", ReportRead, func(q *ReportAsk) { q.Through = 3 }},
		{"After", ReportRead, func(q *ReportAsk) { q.After.Stream.Epoch++ }},
		{"Total", ReportSeal, func(q *ReportAsk) { q.Total = 1 }},
		{"Total", ReportSeal, func(q *ReportAsk) { q.Digest = stepHash(1) }},
		{"Total", ReportKeep, func(q *ReportAsk) { q.Total = MaxReportWhole + 1 }},
		{"Offset", ReportKeep, func(q *ReportAsk) { q.Offset++ }},
		{"Offset", ReportKeep, func(q *ReportAsk) { q.Offset = ^uint64(0) - 1 }},
		{"Bytes", ReportKeep, func(q *ReportAsk) { q.Bytes = nil }},
		{"Bytes", ReportSelect, func(q *ReportAsk) { q.Bytes = nil }},
		{"Stream", ReportRecover, func(q *ReportAsk) { s := reportStream(); q.Stream = &s }},
		{"Bytes", ReportHolds, func(q *ReportAsk) { q.Digest, q.Total, q.Bytes = stepHash(1), 9, []byte("x") }},
		{"Bytes", ReportKeep, func(q *ReportAsk) { q.Offset, q.Total, q.Bytes = 0, 1<<20, make([]byte, MaxReportPart+1) }},
	} {
		q := reportAsk(c.what)
		c.edit(&q)
		refused(ControlReportAskKind, there, "ReportAsk."+c.field, q)
	}
	for _, c := range []struct {
		field string
		state uint8
		edit  func(*ReportPart)
	}{
		{"State", ReportTold, func(a *ReportPart) { a.State = 0 }},
		{"State", ReportPerson, func(a *ReportPart) { a.State = 8 }},
		{"State", ReportTold, func(a *ReportPart) { a.State = ReportBusy }},
		{"State", ReportNotSaid, func(a *ReportPart) { a.Offset = 1 }},
		{"State", ReportMore, func(a *ReportPart) { a.Offset = a.Total }},
		{"State", ReportMore, func(a *ReportPart) { a.Bytes = []byte("x") }},
		{"By", ReportTold, func(a *ReportPart) { a.By.Incarnation = UUID{} }},
		{"Digest", ReportTold, func(a *ReportPart) { a.Digest = Hash{} }},
		{"Offset", ReportTold, func(a *ReportPart) { a.Offset = 1 }},
		{"Offset", ReportTold, func(a *ReportPart) { a.Offset = ^uint64(0) - 1 }},
		{"Offset", ReportTold, func(a *ReportPart) { a.Total = MaxReportWhole + 1 }},
		{"Bytes", ReportTold, func(a *ReportPart) { a.Bytes = nil }},
		{"Bytes", ReportTold, func(a *ReportPart) { a.Total, a.Bytes = 1<<20, make([]byte, MaxReportPart+1) }},
		{"Detail", ReportTold, func(a *ReportPart) { a.Detail = "why" }},
		{"Detail", ReportRefused, func(a *ReportPart) { a.Detail = "why" }},
		{"Detail", ReportNotSaid, func(a *ReportPart) { a.Detail = "a\nb" }},
		{"Detail", ReportNotSaid, func(a *ReportPart) { a.Detail = strings.Repeat("d", MaxReportText+1) }},
	} {
		a := reportPart(c.state)
		c.edit(&a)
		refused(ControlReportPartKind, back, "ReportPart."+c.field, a)
	}
	whole := plain(nil, reflect.ValueOf(reportPart(ReportTold)))
	at := bytes.Index(whole, []byte("\x00\x00\x00\x09the whole"))
	whole[at+1] = 7 // 458,761 bytes, which are not there
	if cost, err := decodeCost(t, orderEnvelope(byte(ControlReportPartKind), back, whole)); err == nil || cost > 16<<10 {
		t.Errorf("%d bytes for a count that lies, %v", cost, err)
	}
}

// Only the launch that was asked answers, on this session, about this ask and the same whole.
func TestCheckReport(t *testing.T) {
	there, back := stepHeader()
	type edit func(q *ReportAsk, h *ControlHeader, a *ReportPart)
	later := func(q *ReportAsk, a *ReportPart) {
		q.Digest, q.Total, q.Offset = a.Digest, a.Total, 4
		a.Offset, a.Bytes = 4, a.Bytes[4:]
	}
	for what, c := range map[string]struct {
		what, state uint8
		edit        edit
		ok          bool
	}{
		"the first part":     {ReportSeal, ReportTold, nil, true},
		"a later part":       {ReportSeal, ReportTold, func(q *ReportAsk, _ *ControlHeader, a *ReportPart) { later(q, a) }, true},
		"another part":       {ReportSeal, ReportTold, func(q *ReportAsk, _ *ControlHeader, a *ReportPart) { later(q, a); a.Offset, a.Bytes = 5, a.Bytes[1:] }, false},
		"of another whole":   {ReportSeal, ReportTold, func(q *ReportAsk, _ *ControlHeader, a *ReportPart) { later(q, a); a.Digest[0]++ }, false},
		"of another size":    {ReportSeal, ReportTold, func(q *ReportAsk, _ *ControlHeader, a *ReportPart) { later(q, a); a.Total++ }, false},
		"what was left":      {ReportKeep, ReportTold, nil, true},
		"a part of it":       {ReportKeep, ReportTold, func(_ *ReportAsk, _ *ControlHeader, a *ReportPart) { a.Total++ }, false},
		"more":               {ReportKeep, ReportMore, nil, true},
		"more of another":    {ReportKeep, ReportMore, func(_ *ReportAsk, _ *ControlHeader, a *ReportPart) { a.Digest[0]++ }, false},
		"more of what it is": {ReportSeal, ReportMore, nil, false},
		"busy":               {ReportSeal, ReportBusy, nil, true},
		"another ask":        {ReportSeal, ReportTold, func(_ *ReportAsk, _ *ControlHeader, a *ReportPart) { a.Ask = fixtureUUID(0xe8) }, false},
		"another sender":     {ReportSeal, ReportTold, func(_ *ReportAsk, _ *ControlHeader, a *ReportPart) { a.By.Incarnation = fixtureUUID(0x77) }, false},
		"another session":    {ReportSeal, ReportTold, func(_ *ReportAsk, h *ControlHeader, _ *ReportPart) { h.Session = fixtureUUID(0x77) }, false},
		"another authority":  {ReportSeal, ReportTold, func(_ *ReportAsk, h *ControlHeader, _ *ReportPart) { h.Authority[0]++ }, false},
		"another closure":    {ReportSeal, ReportTold, func(_ *ReportAsk, h *ControlHeader, _ *ReportPart) { h.Closure = fixtureUUID(0x77) }, false},
		"a later launch":     {ReportSeal, ReportNotSaid, func(q *ReportAsk, _ *ControlHeader, _ *ReportPart) { q.To.Incarnation = fixtureUUID(0x77) }, true},
		"and it has a part":  {ReportSeal, ReportTold, func(q *ReportAsk, _ *ControlHeader, _ *ReportPart) { q.To.Incarnation = fixtureUUID(0x77) }, false},
	} {
		q, h, a := reportAsk(c.what), back, reportPart(c.state)
		if c.edit != nil {
			c.edit(&q, &h, &a)
		}
		if _, err := CheckReport(NormalControl{there, q}, NormalControl{h, a}); (err == nil) != c.ok {
			t.Errorf("%s: %v", what, err)
		}
	}
	if _, err := CheckReport(NormalControl{there, reportAsk(ReportSeal)}, NormalControl{back, factsOf(t)}); err == nil {
		t.Error("facts are no part of a report")
	}
}

// What a node keeps of the other one's checkpoint has one form, and what it has of journals comes back as it was.
func TestReportSaidAndHoldings(t *testing.T) {
	last := *reportAsk(ReportRead).After
	cuts := []SourceCut{{Stream: reportStream(), Anchor: 1, Through: 3, Last: &last}}
	said := ReportSaid{Look: fixtureUUID(1), Selected: 4, Checkpoint: cuts, Copies: []NormalRef{*cuts[0].Last}, GivenUp: []Launch{{Node: fixtureUUID(2), Incarnation: fixtureUUID(3)}}, Own: 2}
	raw, err := EncodeReportSaid(said)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := DecodeReportSaid(raw); err != nil || !reflect.DeepEqual(got, said) {
		t.Fatalf("%+v, %v", got, err)
	}
	behind := said
	behind.Start = &AgreedStart{Serial: 9, Digest: Hash{1}}
	long, err := EncodeReportSaid(behind)
	if err != nil || !bytes.Equal(long[:len(raw)], raw) { // so what an older build kept is read
		t.Fatal(err)
	}
	if got, err := DecodeReportSaid(long); err != nil || !reflect.DeepEqual(got, behind) {
		t.Fatalf("%+v, %v", got, err)
	}
	for n := range long {
		if _, err := DecodeReportSaid(long[:n]); err == nil && n != len(raw) {
			t.Fatalf("%d of %d bytes are taken", n, len(long))
		}
	}
	behind.Start.Serial = 0
	if _, err := EncodeReportSaid(behind); err == nil {
		t.Fatal("a start at no slot")
	}
	holds := ReportHoldings{Copies: []NormalRef{last}, Selected: 4, Checkpoint: cuts, Work: []JournalWork{{reportStream(), 7}}, Most: 9, WorkEnds: []NormalRef{last},
		Began: []BegunFrame{{reportStream(), 5, NormalChoiceKind}, {reportStream(), 6, 0}}, Start: &AgreedStart{Serial: 9, Digest: Hash{1}}}
	if raw, err = EncodeReportHoldings(holds); err != nil {
		t.Fatal(err)
	}
	if got, err := DecodeReportHoldings(raw); err != nil || !reflect.DeepEqual(got, holds) {
		t.Fatalf("%+v, %v", got, err)
	}
}
