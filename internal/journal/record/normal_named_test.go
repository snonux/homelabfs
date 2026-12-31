package record

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"os"
	"reflect"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/workstats"
)

// The short ways to the name of a frame give what NormalReference gives (task ad5): of each kind that has golden bytes, and of a
// fragment with its grant, which is decoded once.
func TestTheNameOfAFrameByEachWay(t *testing.T) {
	files, err := os.ReadDir("testdata")
	if err != nil {
		t.Fatal(err)
	}
	g := normalFixture(t)
	grant, err := EncodeNormal(normalRecord(g, false, 7, g))
	if err != nil {
		t.Fatal(err)
	}
	fragment, err := EncodeNormal(normalRecord(g, true, 8, OriginFragment{GrantBytes: grant}))
	if err != nil {
		t.Fatal(err)
	}
	all := map[string][]byte{"grant": grant, "fragment": fragment}
	for _, f := range files {
		name, ok := strings.CutSuffix(f.Name(), ".hex")
		if !ok {
			continue
		}
		if raw := golden(t, name); len(raw) > 8 && string(raw[:8]) == "HFSNREC\x00" {
			all[name] = raw
		}
	}
	if len(all) < 10 {
		t.Fatalf("%d frames", len(all))
	}
	for name, raw := range all {
		r, err := DecodeNormal(raw)
		ref, also := NormalReference(raw)
		if err != nil || also != nil {
			t.Fatal(name, err, also)
		}
		named, err := DecodeNamed(raw)
		if err != nil || named.Ref != ref || !reflect.DeepEqual(named.NormalRecord, r) || (named.Grant != nil) != (name == "fragment") {
			t.Errorf("%s: decoded with its name it is %+v, %v", name, named, err)
		}
		if at, err := PlaceOf(raw); err != nil || at.Ref(raw) != ref {
			t.Errorf("%s: by its header it is %+v, %v", name, at, err)
		}
		raw[len(raw)/2] ^= 1 // the checksum has every byte
		if _, err := PlaceOf(raw); err == nil {
			t.Errorf("%s: a damaged frame has a place", name)
		}
		raw[len(raw)/2] ^= 1
	}
	before := workstats.Read()
	named, err := DecodeNamed(fragment)
	if did := workstats.Read().Sub(before).FramesDecoded; err != nil || did != 2 {
		t.Fatalf("a fragment and its grant were decoded %d times in all: %v", did, err)
	}
	ref, err := NormalReference(grant)
	want, also := DecodeNormal(grant)
	if err != nil || also != nil || named.Grant.Ref != ref || !reflect.DeepEqual(named.Grant.NormalRecord, want) {
		t.Fatalf("the grant in the fragment is %+v, %v", named.Grant, err)
	}
}

// The name of a decoded frame has the kind of its envelope.
func TestEachKindHasAPayloadOfItsOwn(t *testing.T) {
	for _, kind := range normalKinds() {
		if got := normalKind(normalPayload(kind)); got != kind {
			t.Errorf("the payload of kind %d is that of kind %d", kind, got)
		}
	}
}

// A fragment is held against its header before the grant in it is decoded, as every other frame, by the encoder too.
func TestAFragmentOfAnotherCreator(t *testing.T) {
	g := normalFixture(t)
	r := normalRecord(g, true, 8, OriginFragment{GrantBytes: []byte("no grant")})
	if _, err := EncodeNormal(r); err == nil || !strings.Contains(err.Error(), "requires a grant frame") {
		t.Fatal(err)
	}
	r.Creator = g.Authority.Sequencer
	if _, err := EncodeNormal(r); err == nil || !strings.Contains(err.Error(), "creator is not stream origin") {
		t.Fatal(err)
	}
	grant, err := EncodeNormal(normalRecord(g, false, 7, g))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := EncodeNormal(normalRecord(g, true, 8, OriginFragment{GrantBytes: grant}))
	if err != nil {
		t.Fatal(err)
	}
	at := bytes.Index(raw, g.OriginLaunch.Node[:]) // the origin in the stream of the header
	raw[at] ^= 1
	raw[len(raw)-40] ^= 1 // and the grant is damaged
	binary.BigEndian.PutUint32(raw[len(raw)-4:], crc32.Checksum(raw[:len(raw)-4], crc32.MakeTable(crc32.Castagnoli)))
	if _, err := DecodeNormal(raw); err == nil || !strings.Contains(err.Error(), "creator is not stream origin") {
		t.Fatal(err)
	}
}
