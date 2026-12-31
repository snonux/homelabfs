package record

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"strings"
	"testing"
)

func journalsFixture(t *testing.T) (at Launch, p SequencerJournals) {
	t.Helper()
	_, grant, keeper := keptFixture(t)
	ref, err := NormalReference(grant)
	if err != nil {
		t.Fatal(err)
	}
	later := ref
	later.Stream.Journal[0]++
	later.Sequence = 9
	return keeper, SequencerJournals{Authority: Hash(sha256.Sum256([]byte("authority"))), Ends: []NormalRef{ref, later}}
}

// A build that reads a journal of another one has to find the same.
func TestSequencerJournalsLayout(t *testing.T) {
	keeper, p := journalsFixture(t)
	r := NormalRecord{Stream: normalStream(keeper.Node), Sequence: 7, Operation: fixtureUUID(0xe7), Creator: keeper, Payload: p}
	raw, err := EncodeNormal(r)
	if err != nil {
		t.Fatal(err)
	}
	if head := "HFSNREC\x00\x00\x03\x00\x09\x00\x23"; !strings.HasPrefix(string(raw), head) || !bytes.Contains(raw, append(p.Authority[:], 0, 0, 0, 2)) {
		t.Fatalf("%x", raw)
	}
	got, err := DecodeNormal(raw)
	if again, err2 := EncodeNormal(got); err != nil || err2 != nil || !bytes.Equal(again, raw) {
		t.Fatal(err, err2)
	}
	for _, minor := range []uint16{0, 8} {
		b := bytes.Clone(raw)
		binary.BigEndian.PutUint16(b[10:], minor)
		requireError(t, decodeErr(fixedCRC(b)), Unsupported)
	}
}

func TestSequencerJournalsRefusals(t *testing.T) {
	keeper, _ := journalsFixture(t)
	for name, change := range map[string]func(*NormalRecord, *SequencerJournals){
		"no authority":    func(_ *NormalRecord, p *SequencerJournals) { p.Authority = Hash{} },
		"no journal":      func(_ *NormalRecord, p *SequencerJournals) { p.Ends = nil },
		"one twice":       func(_ *NormalRecord, p *SequencerJournals) { p.Ends[1] = p.Ends[0] },
		"another order":   func(_ *NormalRecord, p *SequencerJournals) { p.Ends[0], p.Ends[1] = p.Ends[1], p.Ends[0] },
		"of two launches": func(_ *NormalRecord, p *SequencerJournals) { p.Ends[1].Creator.Incarnation[0]++ },
		"of the own node": func(r *NormalRecord, p *SequencerJournals) {
			r.Creator, r.Stream.Origin = p.Ends[0].Creator, p.Ends[0].Creator.Node
		},
		"of another cluster":   func(r *NormalRecord, _ *SequencerJournals) { r.Stream.Cluster[0]++ },
		"of another creator":   func(_ *NormalRecord, p *SequencerJournals) { p.Ends[0].Creator.Node[0]++; p.Ends[1].Creator.Node[0]++ },
		"without a last frame": func(_ *NormalRecord, p *SequencerJournals) { p.Ends[0].Sequence = 0 },
	} {
		_, p := journalsFixture(t)
		r := NormalRecord{Stream: normalStream(keeper.Node), Sequence: 7, Operation: fixtureUUID(0xe7), Creator: keeper}
		change(&r, &p)
		r.Payload = p
		if _, err := EncodeNormal(r); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
}
