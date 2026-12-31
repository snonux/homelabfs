package record

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"math"
	"strings"
	"testing"
)

// keptFixture is the choice of a slot whose origin is another node than keeper.
func keptFixture(t *testing.T) (choice, grant []byte, keeper Launch) {
	t.Helper()
	g := normalFixture(t)
	encode := func(r NormalRecord) ([]byte, NormalRef) {
		b, err := EncodeNormal(r)
		if err != nil {
			t.Fatal(err)
		}
		ref, err := NormalReference(b)
		if err != nil {
			t.Fatal(err)
		}
		return b, ref
	}
	grant, ref := encode(normalRecord(g, false, 1, g))
	_, fragment := encode(normalRecord(g, true, 1, OriginFragment{grant}))
	choice, _ = encode(normalRecord(g, true, 2, OriginChoice{Grant: ref, Slot: g.Slot, Choice: 2, Fragment: []NormalRef{fragment}}))
	keeper = g.Authority.OwnerPartner
	if g.OriginLaunch.Node == keeper.Node {
		keeper = Launch{fixtureUUID(0x88), fixtureUUID(0x89)}
	}
	return choice, grant, keeper
}

func keptRecord(keeper Launch, p PartnerKept) NormalRecord {
	s := normalStream(keeper.Node)
	return NormalRecord{Stream: s, Sequence: 7, Operation: fixtureUUID(0xe7), Creator: keeper, Payload: p}
}

func normalStream(origin UUID) OriginStream {
	return OriginStream{Cluster: fixtureUUID(1), Volume: fixtureUUID(0x11), Generation: fixtureUUID(0x22), Configuration: fixtureUUID(0x33), Epoch: 7, Origin: origin, Journal: fixtureUUID(0xb7)}
}

// The bytes of a record of kind 34, field by field: a build that reads a journal of another one has to find the same.
func TestPartnerKeptLayout(t *testing.T) {
	choice, _, keeper := keptFixture(t)
	hash := Hash(sha256.Sum256([]byte("authority")))
	p := PartnerKept{Authority: hash, Set: PartnerSet(hash, [][]byte{choice}), Of: 1, Place: 1, Frame: choice}
	raw, err := EncodeNormal(keptRecord(keeper, p))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(choice)
	set := sha256.Sum256(append(append([]byte("HOMELABFS-PARTNER-KEPT/1\x00"), hash[:]...), sum[:]...))
	tail := append(append([]byte{}, hash[:]...), set[:]...)
	tail = binary.BigEndian.AppendUint32(tail, 1)
	tail = binary.BigEndian.AppendUint32(tail, 1)
	tail = binary.BigEndian.AppendUint32(tail, uint32(len(choice)))
	tail = append(tail, choice...)
	if head := "HFSNREC\x00\x00\x03\x00\x08\x00\x22"; !strings.HasPrefix(string(raw), head) || !bytes.HasSuffix(raw[:len(raw)-4], tail) {
		t.Fatalf("%x", raw)
	}
	if fixed := len(raw) - len(choice); fixed != 276 || MaxKeptFrame+512 != MaxFrame {
		t.Fatalf("the fixed part has %d bytes", fixed)
	}
	r, err := DecodeNormal(raw)
	if again, err2 := EncodeNormal(r); err != nil || err2 != nil || !bytes.Equal(again, raw) {
		t.Fatal(err, err2)
	}
	for _, minor := range []uint16{0, 3, 7} {
		b := bytes.Clone(raw)
		binary.BigEndian.PutUint16(b[10:], minor)
		requireError(t, decodeErr(fixedCRC(b)), Unsupported)
	}
}

func TestPartnerKeptRefusals(t *testing.T) {
	choice, grant, keeper := keptFixture(t)
	good := PartnerKept{Authority: Hash{1}, Set: Hash{2}, Of: 3, Place: 2, Frame: choice}
	encode := func(p PartnerKept, at Launch) error {
		_, err := EncodeNormal(keptRecord(at, p))
		return err
	}
	for name, p := range map[string]PartnerKept{
		"one of three": good,
		"the last one": {Authority: Hash{1}, Set: Hash{2}, Of: 3, Place: 4},
		"none kept":    {Authority: Hash{1}, Set: Hash{2}, Of: 0, Place: 1},
	} {
		if err := encode(p, keeper); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	nested, err := EncodeNormal(keptRecord(keeper, good))
	if err != nil {
		t.Fatal(err)
	}
	inner, err := DecodeNormal(choice)
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*PartnerKept){
		"no place":               func(p *PartnerKept) { p.Place = 0 },
		"behind the last one":    func(p *PartnerKept) { p.Place, p.Frame = 5, nil },
		"the most of all places": func(p *PartnerKept) { p.Of, p.Place, p.Frame = 0, math.MaxUint32, nil },
		"the last with a frame":  func(p *PartnerKept) { p.Place = 4 },
		"one without its frame":  func(p *PartnerKept) { p.Frame = nil },
		"no authority":           func(p *PartnerKept) { p.Authority = Hash{} },
		"no set":                 func(p *PartnerKept) { p.Set = Hash{} },
		"a grant":                func(p *PartnerKept) { p.Frame = grant },
		"one in another":         func(p *PartnerKept) { p.Frame = nested },
		"a cut frame":            func(p *PartnerKept) { p.Frame = choice[:len(choice)-1] },
		"a few bytes":            func(p *PartnerKept) { p.Frame = choice[:10] },
	} {
		p := good
		p.Frame = bytes.Clone(good.Frame)
		if change(&p); encode(p, keeper) == nil {
			t.Errorf("%s: taken", name)
		}
	}
	if encode(good, inner.Creator) == nil {
		t.Error("a frame of the keeper itself: taken")
	}
	r := keptRecord(keeper, good)
	r.Stream.Cluster = fixtureUUID(9)
	if _, err := EncodeNormal(r); err == nil {
		t.Error("a frame of another cluster: taken")
	}
}
