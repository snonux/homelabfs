package record

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"reflect"
	"testing"
)

// orderRow is n consecutive certificates of A, from slot first on, with their cuts.
func (f controlFixture) orderRow(t testing.TB, first uint64, n int) (raws [][]byte, cuts []SelectedRef) {
	t.Helper()
	a := f.g.Origin
	a.Origin, a.Journal = f.g.Authority.Sequencer.Node, fixtureUUID(0xb0)
	var before *SelectedRef
	if first > 1 {
		before = &SelectedRef{Slot: f.g.Slot, Certificate: f.selected.Certificate}
		before.Slot.Serial = first - 1
	}
	for i := range n {
		slot := f.g.Slot
		slot.Serial = first + uint64(i)
		s := SlotSelection{Grant: f.grant, Slot: slot, Predecessor: before, Outcome: 1, Acceptance: f.accepted, Volumes: []UUID{f.g.Origin.Volume},
			Choice: NormalRef{Stream: f.g.Origin, Sequence: 3, Creator: f.g.OriginLaunch, Kind: NormalChoiceKind, SHA256: sha256.Sum256([]byte("choice"))}}
		raw, err := EncodeNormal(NormalRecord{Stream: a, Sequence: 4 + uint64(i), Operation: f.g.Operation, Creator: f.g.Authority.Sequencer, Payload: s})
		if err != nil {
			t.Fatal(err)
		}
		ref, err := NormalReference(raw)
		if err != nil {
			t.Fatal(err)
		}
		cut := SelectedRef{Slot: slot, Certificate: ref}
		before = &cut
		raws, cuts = append(raws, raw), append(cuts, cut)
	}
	return raws, cuts
}

func TestOrderControlRoundTrip(t *testing.T) {
	f := newControlFixture(t)
	row, cuts := f.orderRow(t, 7, 3)
	for i, c := range []NormalControl{
		{f.oa, OrderKnown{Order: fixtureUUID(0xe7)}},
		{f.oa, OrderKnown{Order: fixtureUUID(0xe7), Last: &cuts[2]}},
		{f.oa, OrderKnown{Order: fixtureUUID(0xe7), Lost: true}},
		{f.ao, OrderCertificates{Certificates: row[:1]}},
		{f.ao, OrderCertificates{Certificates: row}},
		{f.ao, OrderStart{Serial: 1, Digest: Hash{7}}},
		{f.ao, OrderStart{Serial: 9, Base: &Hash{7}, Digest: Hash{8}}},
		{f.ao, OrderStart{Serial: 9, Base: &Hash{7}, Digest: Hash{8}, Agreed: &Hash{6}}},
		{f.oa, OrderStartProven{Serial: 9, Digest: Hash{8}, Below: 9, Agreed: &Hash{6}}},
		{f.oa, OrderStartProven{Serial: 9, Digest: Hash{8}, Below: 9}},
	} {
		b, err := EncodeControl(c)
		if err != nil {
			t.Fatalf("%d: %v", i, err)
		}
		if !OrderControl(c.Payload) || TransactionControl(c.Payload) || binary.BigEndian.Uint16(b[12:]) != orderControlKind(c.Payload) {
			t.Fatalf("%d: envelope %x", i, b[:16])
		}
		back, err := DecodeControl(b)
		if err != nil || !reflect.DeepEqual(back, c) {
			t.Fatalf("%d: %+v, %v", i, back, err)
		}
		for n := range b {
			short := bytes.Clone(b[:n])
			if n > 28 { // valid lengths and checksum, so that the schema refuses it
				binary.BigEndian.PutUint32(short[16:], uint32(n))
				binary.BigEndian.PutUint32(short[20:], uint32(n-28))
				fixCRC(short)
			}
			if _, err := DecodeControl(short); err == nil {
				t.Fatalf("%d: truncation to %d accepted", i, n)
			}
		}
	}
	for _, c := range append(f.all(), f.transactions()...) {
		if OrderControl(c.Payload) {
			t.Fatalf("%T counted as an order kind", c.Payload)
		}
	}
}

// orderEnvelope is a frame around body, written down without the codec.
func orderEnvelope(kind byte, header ControlHeader, body ...[]byte) []byte {
	n := func(v int) []byte { return binary.BigEndian.AppendUint32(nil, uint32(v)) }
	h := bytes.Join([][]byte{header.Authority[:], header.Closure[:], header.Sender.Node[:], header.Sender.Incarnation[:], header.Receiver.Node[:], header.Receiver.Incarnation[:], header.Session[:]}, nil)
	all := append(h, bytes.Join(body, nil)...)
	b := append([]byte("HFSNCTL\x00\x00\x03\x00\x00\x00"), kind, 0, 0)
	b = append(append(append(append(b, n(28+len(all))...), n(len(all))...), all...), 0, 0, 0, 0)
	fixCRC(b)
	return b
}

// The vectors of the four kinds: their bytes, built from the format's text.
func TestOrderControlVectors(t *testing.T) {
	u := func(b byte) []byte { return bytes.Repeat([]byte{b}, 16) }
	h := ControlHeader{Closure: fixtureUUID(11), Sender: Launch{fixtureUUID(5), fixtureUUID(8)}, Receiver: Launch{fixtureUUID(9), fixtureUUID(10)}, Session: fixtureUUID(12)}
	for i := range h.Authority {
		h.Authority[i] = 0xa1
	}
	stream := OriginStream{Cluster: fixtureUUID(1), Volume: fixtureUUID(2), Generation: fixtureUUID(3), Configuration: fixtureUUID(4), Epoch: 7, Origin: fixtureUUID(9), Journal: fixtureUUID(6)}
	last := SelectedRef{Slot: OrderedSlot{Authority: h.Authority, Sequencer: h.Receiver, Serial: 3}, Certificate: NormalRef{Stream: stream, Sequence: 5, Creator: h.Receiver, Kind: NormalSelectionKind}}
	for i := range last.Certificate.SHA256 {
		last.Certificate.SHA256[i] = 0xf1
	}
	slot := bytes.Join([][]byte{bytes.Repeat([]byte{0xa1}, 32), u(9), u(10), {0, 0, 0, 0, 0, 0, 0, 3}}, nil)
	certificate := bytes.Join([][]byte{u(1), u(2), u(3), u(4), {0, 0, 0, 0, 0, 0, 0, 7}, u(9), u(6), {0, 0, 0, 0, 0, 0, 0, 5}, u(9), u(10), {0, byte(NormalSelectionKind)}, bytes.Repeat([]byte{0xf1}, 32)}, nil)
	serial, digest, base := []byte{0, 0, 0, 0, 0, 0, 0, 3}, bytes.Repeat([]byte{0xd1}, 32), Hash(bytes.Repeat([]byte{0xb1}, 32))
	agreed := Hash(bytes.Repeat([]byte{0xc1}, 32))
	f := newControlFixture(t)
	row, _ := f.orderRow(t, 7, 2)
	length := func(b []byte) []byte { return binary.BigEndian.AppendUint32(nil, uint32(len(b))) }
	for _, c := range []struct {
		name    string
		control NormalControl
		wire    []byte
		sum     string
	}{
		{"word", NormalControl{h, OrderKnown{Order: fixtureUUID(0xe7)}}, orderEnvelope(47, h, u(0xe7), []byte{0, 0}), "e44114418af4aa47aeda4ee3ae3646051253c8e79eff10e6575d52aa01ced9cf"},
		{"answer", NormalControl{h, OrderKnown{Order: fixtureUUID(0xe7), Last: &last}}, orderEnvelope(47, h, u(0xe7), []byte{1}, slot, certificate, []byte{0}), "0b61366afd1bf943b32a743f86cdf04caf49e73971beef5fa0af9677cdb84ba9"},
		{"lost", NormalControl{h, OrderKnown{Order: fixtureUUID(0xe7), Lost: true}}, orderEnvelope(47, h, u(0xe7), []byte{0, 1}), "63f40a9ffbd49145f48c05f551bbeea77b607b093b5ddf27fcf5f0b478ac0590"},
		{"certificates", NormalControl{f.ao, OrderCertificates{Certificates: row}}, orderEnvelope(48, f.ao, []byte{0, 0, 0, 2}, length(row[0]), row[0], length(row[1]), row[1]), "fc4a8cb7b1553376bb4758885aa838bbabaa97785e5d714d5a17a1264eaa9307"},
		{"first start", NormalControl{h, OrderStart{Serial: 3, Digest: Hash(digest)}}, orderEnvelope(58, h, serial, []byte{0}, digest, []byte{0}), "cd24d7864d299b5d6048bb29775c3e7691de42f07f98d2cc19836363be43f2c3"},
		{"next start", NormalControl{h, OrderStart{Serial: 3, Base: &base, Digest: Hash(digest)}}, orderEnvelope(58, h, serial, []byte{1}, base[:], digest, []byte{0}), "192f4e8848ef1aacaf08fa4f33a9de56058fd4fd78bfac797412488baa6ca9f5"},
		{"proven", NormalControl{h, OrderStartProven{Serial: 3, Digest: Hash(digest), Below: 2}}, orderEnvelope(59, h, serial, digest, []byte{0, 0, 0, 0, 0, 0, 0, 2}, []byte{0}), "ade7d3e82feb63e3e7f00fc9a795889c6229dcf03529ce7273b07df7e1ec47b4"},
		{"next start, all agree on another", NormalControl{h, OrderStart{Serial: 3, Base: &base, Digest: Hash(digest), Agreed: &agreed}}, orderEnvelope(58, h, serial, []byte{1}, base[:], digest, []byte{1}, agreed[:]), "35f3be0a88e86d65e0fef93b2ece0af98d18c7430fc25e3690faafadad325fb0"},
		{"proven, all agree on another", NormalControl{h, OrderStartProven{Serial: 3, Digest: Hash(digest), Below: 2, Agreed: &agreed}}, orderEnvelope(59, h, serial, digest, []byte{0, 0, 0, 0, 0, 0, 0, 2}, []byte{1}, agreed[:]), "63570312ded01c952959e47b378b3cd96d0597096a551e1807e98957e1c0c339"},
	} {
		sum := sha256.Sum256(c.wire)
		if got := hex.EncodeToString(sum[:]); got != c.sum {
			t.Errorf("%s: the vector changed: %d bytes, %s", c.name, len(c.wire), got)
		}
		if got, err := EncodeControl(c.control); err != nil || !bytes.Equal(got, c.wire) {
			t.Errorf("%s: the encoder disagrees: %v\n%x\n%x", c.name, err, got, c.wire)
		}
		if got, err := DecodeControl(c.wire); err != nil || !reflect.DeepEqual(got, c.control) {
			t.Errorf("%s: the decoder disagrees: %v\n%+v", c.name, err, got)
		}
	}
}

func TestOrderControlRefusals(t *testing.T) {
	f := newControlFixture(t)
	row, cuts := f.orderRow(t, 7, 4)
	other, _ := f.orderRow(t, 20, 1)
	last := func(edit func(*SelectedRef)) any {
		cut := cuts[0]
		edit(&cut)
		return OrderKnown{Order: fixtureUUID(0xe7), Last: &cut}
	}
	grant, err := EncodeNormal(NormalRecord{Stream: f.grant.Stream, Sequence: 1, Operation: f.g.Operation, Creator: f.g.Authority.Sequencer, Payload: f.g})
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]NormalControl{
		"no order":               {f.oa, OrderKnown{}},
		"lost with a slot":       {f.oa, OrderKnown{Order: fixtureUUID(0xe7), Last: &cuts[0], Lost: true}},
		"a slot of the sender":   {f.ao, OrderKnown{Order: fixtureUUID(0xe7), Last: &cuts[0]}},
		"another authority":      {f.oa, last(func(c *SelectedRef) { c.Slot.Authority[0]++ })},
		"slot zero":              {f.oa, last(func(c *SelectedRef) { c.Slot.Serial = 0 })},
		"no certificate":         {f.ao, OrderCertificates{}},
		"a start at no slot":     {f.ao, OrderStart{Digest: Hash{1}}},
		"a proof of no slot":     {f.oa, OrderStartProven{Digest: Hash{1}}},
		"an empty certificate":   {f.ao, OrderCertificates{Certificates: [][]byte{{}}}},
		"a gap":                  {f.ao, OrderCertificates{Certificates: [][]byte{row[0], row[2]}}},
		"newest first":           {f.ao, OrderCertificates{Certificates: [][]byte{row[1], row[0]}}},
		"one twice":              {f.ao, OrderCertificates{Certificates: [][]byte{row[0], row[0]}}},
		"of another chain":       {f.ao, OrderCertificates{Certificates: [][]byte{row[0], other[0]}}},
		"a grant":                {f.ao, OrderCertificates{Certificates: [][]byte{grant}}},
		"a torn certificate":     {f.ao, OrderCertificates{Certificates: [][]byte{row[0][:len(row[0])-1]}}},
		"not of the sender":      {f.oa, OrderCertificates{Certificates: row}},
		"certificates elsewhere": {f.otherAuthority(), OrderCertificates{Certificates: row}},
	} {
		if _, err := EncodeControl(c); err == nil {
			t.Errorf("%s encoded", name)
		}
	}
	// The same on the way in, past the encoder.
	length := func(b []byte) []byte { return binary.BigEndian.AppendUint32(nil, uint32(len(b))) }
	if _, err := DecodeControl(orderEnvelope(48, f.ao, []byte{0, 0, 0, 2}, length(row[0]), row[0], length(row[2]), row[2])); err == nil {
		t.Error("a gap decoded")
	}
	if _, err := DecodeControl(orderEnvelope(48, f.ao, bytes.Repeat([]byte{1}, MaxOrderControl+1))); err == nil {
		t.Error("a body over the limit decoded")
	}
}

// A long row goes out in few messages, none over a limit, and nothing is lost or moved.
func TestSplitCertificates(t *testing.T) {
	f := newControlFixture(t)
	row, _ := f.orderRow(t, 1, 2*MaxOrderCertificates+3)
	parts, err := SplitCertificates(row)
	if err != nil || len(parts) != 3 || len(parts[0].Certificates) != MaxOrderCertificates || len(parts[2].Certificates) != 3 {
		t.Fatalf("%d parts: %v", len(parts), err)
	}
	var all [][]byte
	for _, p := range parts {
		if _, err := EncodeControl(NormalControl{f.ao, p}); err != nil {
			t.Fatal(err)
		}
		all = append(all, p.Certificates...)
	}
	if !reflect.DeepEqual(all, row) {
		t.Fatal("the parts are not the row")
	}
	if _, err := EncodeControl(NormalControl{f.ao, OrderCertificates{Certificates: row[:MaxOrderCertificates+1]}}); err == nil {
		t.Fatal("257 certificates in one message")
	}
	if parts, err := SplitCertificates(nil); err != nil || parts != nil {
		t.Fatalf("nothing: %v, %v", parts, err)
	}
	// By bytes: exactly full, one more, and one that never fits.
	half := make([]byte, MaxOrderControl/2-4)
	for _, c := range []struct {
		second, parts int
	}{{MaxOrderControl - 4 - 4 - len(half) - 4, 1}, {MaxOrderControl - 4 - 4 - len(half) - 3, 2}} {
		if parts, err := SplitCertificates([][]byte{half, make([]byte, c.second)}); err != nil || len(parts) != c.parts {
			t.Fatalf("%+v: %d parts, %v", c, len(parts), err)
		}
	}
	if _, err := SplitCertificates([][]byte{make([]byte, MaxOrderControl-7)}); err == nil {
		t.Fatal("a certificate that fits in no message")
	}
}
