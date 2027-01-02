package record

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
)

func factsAuthority(t testing.TB, lineage int) []byte {
	t.Helper()
	nodes := []UUID{fixtureUUID(5), fixtureUUID(9), fixtureUUID(10)}
	a := NormalAuthority{Cluster: fixtureUUID(1), Registry: fixtureUUID(2), RegistryRevision: 1, RecoveryGeneration: fixtureUUID(3), Closure: fixtureUUID(11), ManifestVersion: 1, Admitted: nodes,
		Volumes:   []NormalVolume{{Volume: fixtureUUID(2), Generation: fixtureUUID(3), Configuration: fixtureUUID(4), Epoch: 1, Replicas: nodes}},
		Sequencer: Launch{fixtureUUID(5), fixtureUUID(8)}, OwnerPartner: Launch{fixtureUUID(9), fixtureUUID(10)}}
	for i := range lineage {
		a.FenceLineage = append(a.FenceLineage, Hash{byte(i >> 8), byte(i), 1})
	}
	b, err := EncodeNormalAuthority(a)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// factsOf is a whole answer; the launch that looked is the sender.
func factsOf(t testing.TB) TakeoverFacts {
	return TakeoverFacts{Ask: fixtureUUID(0xe7), State: FactsTold, By: Launch{fixtureUUID(9), fixtureUUID(10)}, Authority: factsAuthority(t, 1), Members: []UUID{fixtureUUID(2)},
		Blocks: []FactsBlock{{"TRANSACTION", "frame 3"}, {"DISK_HANGS", ""}}, Room: true, Gate: true, Etcd: 1 << 63, Registry: 1, Epoch: 2, Term: 3, Answered: []UUID{fixtureUUID(6), fixtureUUID(7)},
		Launches: []Launch{{fixtureUUID(5), fixtureUUID(8)}, {fixtureUUID(5), fixtureUUID(9)}, {fixtureUUID(9), fixtureUUID(8)}}, Work: []JournalWork{{reportStream(), 9}}}
}

func largestFacts(t testing.TB) TakeoverFacts {
	f := factsOf(t)
	f.Authority, f.Members, f.Blocks, f.Answered, f.Launches, f.Work = factsAuthority(t, 4096), nil, nil, nil, nil, nil
	id := func(i int) UUID { return UUID{1, byte(i >> 8), byte(i)} }
	f.Asks, f.Space = 255, &FactsSpace{Places: []FactsPlace{{PlaceJournals, 1, 1}, {PlaceControl, 1, 1}, {PlaceBeside, 1, 1}}}
	for i := range 64 {
		f.Members = append(f.Members, id(i))
	}
	for i := range MaxFactsAnswered {
		f.Answered = append(f.Answered, id(i))
	}
	for i := range MaxFactsLaunches {
		f.Launches = append(f.Launches, Launch{fixtureUUID(5), id(i)})
		f.Work = append(f.Work, JournalWork{reportStream(), uint64(i)})
		f.Space.Journals = append(f.Space.Journals, JournalWork{reportStream(), uint64(i)})
	}
	f.Starts = &FactsStarts{Agreed: &AgreedStart{Serial: 1, Digest: Hash{1}}}
	for i := range MaxFactsStarts {
		f.Starts.Kept = append(f.Starts.Kept, AgreedStart{Serial: uint64(i + 1), Digest: Hash{1}})
	}
	f.Ends = &FactsEnds{}
	for i := range MaxReportStarts {
		f.Ends.Starts = append(f.Ends.Starts, id(i))
	}
	for i := range MaxFactsJournals {
		f.Ends.Joined = append(f.Ends.Joined, Launch{fixtureUUID(5), id(i)})
		f.Ends.Own = append(f.Ends.Own, JournalEnd{reportStream(), uint64(i + 1)})
		f.Ends.Named = append(f.Ends.Named, JournalEnd{reportStream(), uint64(i + 1)})
	}
	for range MaxFactsBlocks {
		f.Blocks = append(f.Blocks, FactsBlock{strings.Repeat("N", 64), strings.Repeat("\x01", MaxFactsText)})
	}
	return f
}

func TestTakeoverFactsRoundTrip(t *testing.T) {
	there, back := stepHeader()
	none := TakeoverFacts{Ask: fixtureUUID(0xe7), By: back.Sender, Authority: []byte{}, Members: []UUID{}, Blocks: []FactsBlock{}, Answered: []UUID{}, Launches: []Launch{}, Work: []JournalWork{}}
	with := func(edit func(*TakeoverFacts)) TakeoverFacts { f := none; edit(&f); return f }
	for i, c := range []NormalControl{
		{there, TakeoverQuestion{fixtureUUID(0xe7)}}, {back, factsOf(t)}, {back, largestFacts(t)},
		{back, with(func(f *TakeoverFacts) { f.State, f.Registry = FactsTold, 1 })}, // a node without an authority
		{back, with(func(f *TakeoverFacts) { f.State, f.Detail = FactsBusy, "since noon" })},
		{back, with(func(f *TakeoverFacts) { f.State = FactsRefused })},
		{back, with(func(f *TakeoverFacts) { f.State, f.Detail = FactsNotSaid, strings.Repeat("d", MaxFactsText) })},
	} {
		b, err := EncodeControl(c)
		if err != nil {
			t.Fatalf("%d: %v", i, err)
		}
		got, err := DecodeControl(b)
		if err != nil || !reflect.DeepEqual(got, c) || !StepControl(c.Payload) {
			t.Fatalf("%d: %+v, %v", i, got, err)
		}
		if i == 0 {
			continue
		}
		if f, err := CheckFacts(NormalControl{there, TakeoverQuestion{fixtureUUID(0xe7)}}, got); err != nil || !reflect.DeepEqual(f, c.Payload) {
			t.Fatalf("%d: %v", i, err)
		}
	}
}

// The facts of a build from before Asks end without it, and those of this one add one byte. A zero there would be a second form.
func TestTakeoverFactsOfAnOlderBuild(t *testing.T) {
	_, back := stepHeader()
	f := factsOf(t)
	older := orderEnvelope(byte(ControlTakeoverFactsKind), back, plain(nil, reflect.ValueOf(f)))
	got, err := DecodeControl(older)
	if err != nil || !reflect.DeepEqual(got.Payload, f) {
		t.Fatalf("%+v %v", got, err)
	}
	if again, err := EncodeControl(got); err != nil || !bytes.Equal(again, older) {
		t.Fatal("not the bytes of the older build", err)
	}
	f.Asks = ReportLast
	now, err := EncodeControl(NormalControl{back, f})
	if err != nil || len(now) != len(older)+1 {
		t.Fatalf("%d bytes behind %d, %v", len(now), len(older), err)
	}
	if got, err = DecodeControl(now); err != nil || !reflect.DeepEqual(got.Payload, f) {
		t.Fatalf("%+v %v", got, err)
	}
	for what, last := range map[string][]byte{"zero": {0}, "two bytes": {ReportLast, 0}} {
		body := append(plain(nil, reflect.ValueOf(factsOf(t))), last...)
		if got, err := DecodeControl(orderEnvelope(byte(ControlTakeoverFactsKind), back, body)); err == nil || got.Payload != nil {
			t.Errorf("%s is taken: %+v", what, got)
		}
	}
}

// A kept activation comes behind Asks, and never without it or with less than all of it.
func TestTakeoverFactsOfAKeptActivation(t *testing.T) {
	_, back := stepHeader()
	f := factsOf(t)
	f.Asks, f.Activated = ReportLast, &SeenActivation{Attempt: fixtureUUID(1), Authority: Hash{1}, Manifest: Hash{2}, Revision: 7, Sequencer: Launch{fixtureUUID(2), fixtureUUID(3)},
		Partner: Launch{fixtureUUID(4), fixtureUUID(5)}, Lineage: []Hash{{3}}}
	raw, err := EncodeControl(NormalControl{back, f})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := DecodeControl(raw); err != nil || !reflect.DeepEqual(got.Payload, f) {
		t.Fatalf("%+v %v", got, err)
	}
	for name, edit := range map[string]func(*TakeoverFacts){
		"no asks":       func(f *TakeoverFacts) { f.Asks = 0 },
		"no revision":   func(f *TakeoverFacts) { f.Activated.Revision = 0 },
		"its own child": func(f *TakeoverFacts) { f.Activated.Lineage = []Hash{f.Activated.Authority} },
		"of a busy one": func(f *TakeoverFacts) {
			*f = TakeoverFacts{Ask: f.Ask, By: f.By, State: FactsBusy, Activated: f.Activated}
		},
	} {
		bad, x := f, *f.Activated
		bad.Activated = &x
		if edit(&bad); validateFacts(bad) == nil {
			t.Errorf("%s: taken", name)
		}
	}
}

// The room comes last, also of a node that keeps no activation. A build from before it ends its facts earlier, and those are read as
// before; the same message with an empty end would be a second form.
func TestTakeoverFactsOfTheRoom(t *testing.T) {
	_, back := stepHeader()
	older := factsOf(t)
	older.Asks = ReportLast
	short, err := EncodeControl(NormalControl{back, older})
	if err != nil {
		t.Fatal(err)
	}
	for what, end := range map[string][]byte{"no activation": {0}, "and no room": {0, 0}} {
		body := append(plain(nil, reflect.ValueOf(factsOf(t))), append([]byte{ReportLast}, end...)...)
		if got, err := DecodeControl(orderEnvelope(byte(ControlTakeoverFactsKind), back, body)); err == nil || got.Payload != nil {
			t.Errorf("%s is taken: %+v", what, got)
		}
	}
	activated := &SeenActivation{Attempt: fixtureUUID(1), Authority: Hash{1}, Manifest: Hash{2}, Revision: 7, Sequencer: Launch{fixtureUUID(2), fixtureUUID(3)}, Partner: Launch{fixtureUUID(4), fixtureUUID(5)}, Lineage: []Hash{{3}}}
	for _, a := range []*SeenActivation{nil, activated} {
		f := older
		f.Activated, f.Space = a, &FactsSpace{Places: []FactsPlace{{PlaceJournals, ^uint64(0), 7}, {PlaceBeside, 0, 1}}, Slots: 3, Report: 4, Journals: []JournalWork{{reportStream(), 9}}}
		raw, err := EncodeControl(NormalControl{back, f})
		if err != nil || len(raw) <= len(short) {
			t.Fatalf("%d bytes behind %d, %v", len(raw), len(short), err)
		}
		if got, err := DecodeControl(raw); err != nil || !reflect.DeepEqual(got.Payload, f) {
			t.Fatalf("%+v %v", got, err)
		}
		for name, edit := range map[string]func(*TakeoverFacts, *FactsSpace){
			"no asks": func(f *TakeoverFacts, _ *FactsSpace) { f.Asks, f.Activated = 0, nil },
			"twice a place": func(_ *TakeoverFacts, s *FactsSpace) {
				s.Places = []FactsPlace{{PlaceBeside, 1, 1}, {PlaceBeside, 1, 1}}
			},
			"wants too much": func(_ *TakeoverFacts, s *FactsSpace) { s.Places = []FactsPlace{{PlaceBeside, 1, maxPlaceBytes + 1}} },
			"a huge report":  func(_ *TakeoverFacts, s *FactsSpace) { s.Report = maxPlaceBytes + 1 },
			"many slots":     func(_ *TakeoverFacts, s *FactsSpace) { s.Slots = maxPlaceBytes },
			"a huge journal": func(_ *TakeoverFacts, s *FactsSpace) { s.Journals = []JournalWork{{reportStream(), maxPlaceBytes + 1}} },
			"of a busy one": func(f *TakeoverFacts, s *FactsSpace) {
				*f = TakeoverFacts{Ask: f.Ask, By: f.By, State: FactsBusy, Space: s}
			},
		} {
			bad, s := f, *f.Space
			bad.Space = &s
			if edit(&bad, &s); validateFacts(bad) == nil {
				t.Errorf("%s: taken", name)
			}
		}
	}
}

// One more than each limit, and what a state does not have, is refused on both sides by the field's name.
func TestTakeoverFactsLimits(t *testing.T) {
	_, back := stepHeader()
	for _, c := range []struct {
		field string
		edit  func(*TakeoverFacts)
	}{
		{"Ask", func(f *TakeoverFacts) { f.Ask = UUID{} }},
		{"State", func(f *TakeoverFacts) { f.State = 0 }},
		{"State", func(f *TakeoverFacts) { f.State = 5 }},
		{"State", func(f *TakeoverFacts) { *f = TakeoverFacts{Ask: f.Ask, By: f.By, State: FactsBusy, Asks: 1} }},
		{"State", func(f *TakeoverFacts) { f.State = FactsBusy }},
		{"State", func(f *TakeoverFacts) { *f = TakeoverFacts{Ask: f.Ask, By: f.By, State: FactsNotSaid, Room: true} }},
		{"State", func(f *TakeoverFacts) { *f = TakeoverFacts{Ask: f.Ask, By: f.By, State: FactsRefused, Term: 1} }},
		{"State", func(f *TakeoverFacts) { *f = TakeoverFacts{Ask: f.Ask, By: f.By, State: FactsRefused, Gate: true} }},
		{"State", func(f *TakeoverFacts) { *f = TakeoverFacts{Ask: f.Ask, By: f.By, State: FactsBusy, Etcd: 1} }},
		{"Etcd", func(f *TakeoverFacts) { f.Gate = false }},
		{"By", func(f *TakeoverFacts) { f.By.Incarnation = UUID{} }},
		{"Authority", func(f *TakeoverFacts) { f.Authority = make([]byte, MaxFactsAuthority+1) }},
		{"Authority", func(f *TakeoverFacts) { f.Authority = f.Authority[:len(f.Authority)-1] }},
		{"Members", func(f *TakeoverFacts) { f.Members = append(largestFacts(t).Members, UUID{2}) }},
		{"Members", func(f *TakeoverFacts) { f.Members = []UUID{{2}, {1}} }},
		{"Blocks", func(f *TakeoverFacts) { f.Blocks = append(largestFacts(t).Blocks, FactsBlock{Name: "N"}) }},
		{"Name", func(f *TakeoverFacts) { f.Blocks[1].Name = "" }},
		{"Name", func(f *TakeoverFacts) { f.Blocks[1].Name = strings.Repeat("N", 65) }},
		{"Reason", func(f *TakeoverFacts) { f.Blocks[1].Reason = strings.Repeat("r", 129) }},
		{"Registry", func(f *TakeoverFacts) { f.Registry = 0 }},
		{"Answered", func(f *TakeoverFacts) { f.Answered = append(largestFacts(t).Answered, UUID{2}) }},
		{"Answered", func(f *TakeoverFacts) { f.Answered = []UUID{{1}, {1}} }},
		{"Launches", func(f *TakeoverFacts) { f.Launches = append(largestFacts(t).Launches, Launch{UUID{9}, UUID{2}}) }},
		{"Launches", func(f *TakeoverFacts) { f.Launches[0], f.Launches[1] = f.Launches[1], f.Launches[0] }},
		{"Launches", func(f *TakeoverFacts) { f.Launches[1] = f.Launches[0] }},
		{"Launches", func(f *TakeoverFacts) { f.Launches[1].Incarnation = UUID{} }},
		{"Work", func(f *TakeoverFacts) { f.Work = append(largestFacts(t).Work, f.Work...) }},
		{"State", func(f *TakeoverFacts) { *f = TakeoverFacts{Ask: f.Ask, By: f.By, State: FactsBusy, Work: f.Work} }},
		{"State", func(f *TakeoverFacts) {
			*f = TakeoverFacts{Ask: f.Ask, By: f.By, State: FactsNotSaid, Launches: f.Launches}
		}},
		{"Detail", func(f *TakeoverFacts) { f.Detail = "beside facts" }},
		{"Detail", func(f *TakeoverFacts) { *f = TakeoverFacts{Ask: f.Ask, By: f.By, State: FactsRefused, Detail: "why"} }},
		{"Detail", func(f *TakeoverFacts) {
			*f = TakeoverFacts{Ask: f.Ask, By: f.By, State: FactsBusy, Detail: strings.Repeat("d", 129)}
		}},
	} {
		f := factsOf(t)
		c.edit(&f)
		want := "." + c.field + ": "
		if _, err := EncodeControl(NormalControl{back, f}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s out: %v", c.field, err)
		}
		if got, err := DecodeControl(orderEnvelope(byte(ControlTakeoverFactsKind), back, plain(nil, reflect.ValueOf(f)))); err == nil || !strings.Contains(err.Error(), want) || got.Payload != nil {
			t.Errorf("%s in: %v", c.field, err)
		}
	}
	// A body that lies about a count gets no memory for it.
	whole := plain(nil, reflect.ValueOf(factsOf(t)))
	if at := bytes.Index(whole, []byte("\x00\x00\x00\x02\x00\x00\x00\x0bTRANSACTION")); at < 0 {
		t.Fatal("no blocks")
	} else {
		whole[at+3] = 32
	}
	if cost, err := decodeCost(t, orderEnvelope(53, back, whole)); err == nil || cost > 16<<10 {
		t.Errorf("%d bytes for a count that lies, %v", cost, err)
	}
	if cost, err := decodeCost(t, orderEnvelope(53, back, make([]byte, MaxStepControl+1))); err == nil || !strings.Contains(err.Error(), "size") || cost > 4096 {
		t.Errorf("too large: %d, %v", cost, err)
	}
}

// Only the launch that was asked on this session, about this question, answers it.
func TestCheckFacts(t *testing.T) {
	there, back := stepHeader()
	q := NormalControl{there, TakeoverQuestion{fixtureUUID(0xe7)}}
	for what, edit := range map[string]func(*ControlHeader, *TakeoverFacts){
		"another question":   func(_ *ControlHeader, f *TakeoverFacts) { f.Ask = fixtureUUID(0xe8) },
		"another launch":     func(_ *ControlHeader, f *TakeoverFacts) { f.By.Incarnation = fixtureUUID(0x77) },
		"another sender":     func(h *ControlHeader, f *TakeoverFacts) { h.Sender.Incarnation = fixtureUUID(0x77); f.By = h.Sender },
		"another receiver":   func(h *ControlHeader, _ *TakeoverFacts) { h.Receiver.Incarnation = fixtureUUID(0x77) },
		"another session":    func(h *ControlHeader, _ *TakeoverFacts) { h.Session = fixtureUUID(0x77) },
		"another closure":    func(h *ControlHeader, _ *TakeoverFacts) { h.Closure = fixtureUUID(0x77) },
		"another authority":  func(h *ControlHeader, _ *TakeoverFacts) { h.Authority[0]++ },
		"nothing is changed": nil,
	} {
		h, f := back, factsOf(t)
		if edit != nil {
			edit(&h, &f)
		}
		if _, err := CheckFacts(q, NormalControl{h, f}); (err == nil) != (edit == nil) {
			t.Errorf("%s: %v", what, err)
		}
	}
	if _, err := CheckFacts(q, NormalControl{back, stepRefusal(StepBusy, 0)}); err == nil {
		t.Error("a refusal of a step is no answer")
	}
}

func FuzzTakeoverFacts(f *testing.F) { fuzzStep(f, ControlTakeoverFactsKind) }

// The ends of the journals come last.
func TestTakeoverFactsWithEnds(t *testing.T) {
	_, back := stepHeader()
	for name, x := range map[string]struct {
		edit func(*TakeoverFacts)
		good bool
	}{
		"nothing":        {func(*TakeoverFacts) {}, true},
		"all":            {func(f *TakeoverFacts) { f.Ends = largestFacts(t).Ends }, true},
		"no asks":        {func(f *TakeoverFacts) { f.Asks = 0 }, false},
		"told by nobody": {func(f *TakeoverFacts) { *f = TakeoverFacts{Ask: f.Ask, By: f.By, State: FactsBusy, Ends: f.Ends} }, false},
		"an end at 0":    {func(f *TakeoverFacts) { f.Ends.Own = []JournalEnd{{Stream: reportStream()}} }, false},
		"a start twice":  {func(f *TakeoverFacts) { f.Ends.Starts = []UUID{{1}, {1}} }, false},
		"one too many": {func(f *TakeoverFacts) {
			f.Ends.Named = append(largestFacts(t).Ends.Named, JournalEnd{reportStream(), 1})
		}, false},
	} {
		f := factsOf(t)
		f.Asks, f.Ends = AsksLast, &FactsEnds{Starts: []UUID{}, Joined: []Launch{}, Own: []JournalEnd{}, Named: []JournalEnd{}}
		x.edit(&f)
		want := NormalControl{back, f}
		raw, err := EncodeControl(want)
		if (err == nil) != x.good {
			t.Errorf("%s: %v", name, err)
		}
		if err != nil {
			continue
		}
		if got, err := DecodeControl(raw); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
}

// What a node says of its starts comes behind the rest, and takes no other form than its own.
func TestTakeoverFactsWithStarts(t *testing.T) {
	_, back := stepHeader()
	of := func(starts *FactsStarts) NormalControl {
		f := factsOf(t)
		f.Asks, f.Starts = AsksLast, starts
		return NormalControl{back, f}
	}
	short, err := EncodeControl(of(nil))
	if err != nil {
		t.Fatal(err)
	}
	for name, starts := range map[string]*FactsStarts{"none": {Kept: []AgreedStart{}}, "not agreed": {Kept: []AgreedStart{{3, Hash{3}}}},
		"agreed": {Agreed: &AgreedStart{2, Hash{2}}, Kept: []AgreedStart{{2, Hash{2}}, {3, Hash{3}}}}} {
		raw, err := EncodeControl(of(starts))
		if err != nil || len(raw) <= len(short) {
			t.Fatalf("%s: %d bytes behind %d, %v", name, len(raw), len(short), err)
		}
		if got, err := DecodeControl(raw); err != nil || !reflect.DeepEqual(got, of(starts)) {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
	for name, edit := range map[string]func(*TakeoverFacts){
		"told by nobody": func(f *TakeoverFacts) { *f = TakeoverFacts{Ask: f.Ask, By: f.By, State: FactsBusy, Starts: f.Starts} },
		"no asks":        func(f *TakeoverFacts) { f.Asks = 0 },
		"twice a slot":   func(f *TakeoverFacts) { f.Starts.Kept = []AgreedStart{{2, Hash{1}}, {2, Hash{2}}} },
		"one too many": func(f *TakeoverFacts) {
			f.Starts.Kept = append(largestFacts(t).Starts.Kept, AgreedStart{MaxFactsStarts + 1, Hash{1}})
		},
		"no slot": func(f *TakeoverFacts) { f.Starts.Agreed = &AgreedStart{Digest: Hash{1}} },
	} {
		c := of(&FactsStarts{})
		f := c.Payload.(TakeoverFacts)
		edit(&f)
		if _, err := EncodeControl(NormalControl{back, f}); err == nil {
			t.Errorf("%s is sent", name)
		}
		if got, err := DecodeControl(orderEnvelope(byte(ControlTakeoverFactsKind), back, plain(nil, reflect.ValueOf(f)))); err == nil || got.Payload != nil {
			t.Errorf("%s is taken: %+v", name, got)
		}
	}
}

// The node that has a place comes behind all others, and a node that has none says what it always said.
func TestTakeoverFactsWithASpare(t *testing.T) {
	_, back := stepHeader()
	spare := fixtureUUID(0x77)
	var with, without int
	for name, x := range map[string]struct {
		edit func(*TakeoverFacts)
		good bool
	}{
		"none":           {func(f *TakeoverFacts) { f.Spare = nil }, true},
		"one":            {func(*TakeoverFacts) {}, true},
		"no asks":        {func(f *TakeoverFacts) { f.Asks = 0 }, false},
		"no node":        {func(f *TakeoverFacts) { f.Spare = &UUID{} }, false},
		"told by nobody": {func(f *TakeoverFacts) { *f = TakeoverFacts{Ask: f.Ask, By: f.By, State: FactsBusy, Spare: f.Spare} }, false},
	} {
		f := factsOf(t)
		f.Asks, f.Spare = AsksLast, &spare
		x.edit(&f)
		want := NormalControl{back, f}
		raw, err := EncodeControl(want)
		if (err == nil) != x.good {
			t.Errorf("%s: %v", name, err)
		}
		if err != nil {
			continue
		}
		if f.Spare == nil {
			without = len(raw)
		} else {
			with = len(raw)
		}
		if got, err := DecodeControl(raw); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
	if with <= without {
		t.Errorf("%d bytes with it, and %d without", with, without)
	}
}
