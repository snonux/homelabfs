package transition

import (
	"bytes"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func fill[T record.UUID | record.Hash](b byte) (v T) {
	switch p := any(&v).(type) {
	case *record.UUID:
		copy(p[:], bytes.Repeat([]byte{b}, 16))
	case *record.Hash:
		copy(p[:], bytes.Repeat([]byte{b}, 32))
	}
	return v
}

func rep(h string, n int) string { return strings.Repeat(h, n) }

// goldenAttempt is hand-assembled field by field from the RC02 layout.
var goldenAttempt = "" +
	"4846534e54525800" + "0001" + "0000" + "00000000" + "000000b0" + "00000094" + // magic, major, minor, reserved, total 176, body 148
	rep("11", 16) + rep("22", 16) + "0000000000000001" + // cluster, attempt, ordinal 1
	"00" + // previous absent
	rep("33", 16) + rep("44", 16) + // controller launch
	"01" + "0000" + "00" + // type ATTEMPT, step 0, instance absent
	"00" + "00000000" + // hold none, reason ""
	"01" + "01" + "00000001" + rep("55", 16) + "00000001" + rep("66", 32) + "00000000" + // header: SEQUENCER, members, predecessors, supersedes
	"00000000" + // evidence
	"69b70833" // CRC32C

var goldenComplete = "" +
	"4846534e54525800" + "0001" + "0000" + "00000000" + "000000e8" + "000000cc" +
	rep("11", 16) + rep("22", 16) + "0000000000000002" +
	"01" + rep("aa", 32) + // previous
	rep("33", 16) + rep("44", 16) +
	"03" + "0021" + "01" + rep("77", 16) + // COMPLETE, C1, instance
	"00" + "00000000" + "00" + // hold, reason, header absent
	"00000001" + "06" + rep("88", 32) + "00000020" + rep("99", 32) + // one acknowledgement
	"f40e3936"

func goldenRecords() (Record, Record) {
	prev, inst := fill[record.Hash](0xaa), fill[record.UUID](0x77)
	ctrl := record.Launch{Node: fill[record.UUID](0x33), Incarnation: fill[record.UUID](0x44)}
	a := Record{Cluster: fill[record.UUID](0x11), Attempt: fill[record.UUID](0x22), Ordinal: 1, Controller: ctrl, Type: TypeAttempt,
		Header: &AttemptHeader{Trigger: TriggerSequencer, Members: []record.UUID{fill[record.UUID](0x55)}, Predecessors: []record.Hash{fill[record.Hash](0x66)}}}
	c := Record{Cluster: a.Cluster, Attempt: a.Attempt, Ordinal: 2, Previous: &prev, Controller: ctrl, Type: TypeComplete, Step: 33, Instance: &inst,
		Evidence: []Evidence{{Class: ClassAcknowledge, Digest: fill[record.Hash](0x88), Locator: bytes.Repeat([]byte{0x99}, 32)}}}
	return a, c
}

func TestCodecGoldenVectors(t *testing.T) {
	a, c := goldenRecords()
	for _, tc := range []struct {
		r   Record
		hex string
	}{{a, goldenAttempt}, {c, goldenComplete}} {
		got, err := Encode(tc.r)
		if err != nil {
			t.Fatal(err)
		}
		if hex.EncodeToString(got) != tc.hex {
			t.Fatalf("encode:\n got %x\nwant %s", got, tc.hex)
		}
		want, _ := hex.DecodeString(tc.hex)
		back, err := Decode(want)
		if err != nil {
			t.Fatal(err)
		}
		again, _ := Encode(back)
		if !bytes.Equal(again, want) {
			t.Fatal("decode/encode round trip changed bytes")
		}
	}
}

func TestCodecRejects(t *testing.T) {
	a, c := goldenRecords()
	raw, _ := hex.DecodeString(goldenComplete)
	flip := bytes.Clone(raw)
	flip[30] ^= 1
	if _, err := Decode(flip); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("crc flip accepted: %v", err)
	}
	if _, err := Decode(append(bytes.Clone(raw), 0)); !errors.Is(err, ErrCorrupt) {
		t.Fatal("trailing byte accepted")
	}
	cases := map[string]func(r *Record){
		"previous at ordinal 1":   func(r *Record) { h := record.Hash{}; r.Ordinal, r.Previous = 1, &h },
		"missing instance":        func(r *Record) { r.Instance = nil },
		"instance on central":     func(r *Record) { r.Step = 17 },
		"unknown step":            func(r *Record) { r.Step = 22 },
		"hold on COMPLETE":        func(r *Record) { r.Hold = Waiting },
		"empty hold reason":       func(r *Record) { r.Type, r.Hold = TypeHold, Waiting },
		"nonprintable reason":     func(r *Record) { r.Type, r.Hold, r.Reason = TypeHold, Waiting, "a\nb" },
		"unsorted evidence":       func(r *Record) { r.Evidence = append(r.Evidence, Evidence{Class: ClassFrame}) },
		"duplicate evidence":      func(r *Record) { r.Evidence = append(r.Evidence, r.Evidence[0]) },
		"bad evidence class":      func(r *Record) { r.Evidence[0].Class = 7 },
		"header on COMPLETE":      func(r *Record) { r.Header = a.Header },
		"zero controller":         func(r *Record) { r.Controller.Incarnation = record.UUID{} },
		"step on SUPERSEDED":      func(r *Record) { r.Type = TypeSuperseded },
		"volumes intent instance": func(r *Record) { r.Type, r.Step = TypeIntent, 0 },
	}
	for name, mutate := range cases {
		r := c
		r.Evidence = append([]Evidence(nil), c.Evidence...)
		mutate(&r)
		if _, err := Encode(r); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: accepted (%v)", name, err)
		}
	}
	h := *a.Header
	h.Members = []record.UUID{fill[record.UUID](2), fill[record.UUID](1)}
	bad := a
	bad.Header = &h
	if _, err := Encode(bad); !errors.Is(err, ErrCorrupt) {
		t.Error("unsorted members accepted")
	}
}

// Review round 1: per-class locator shapes of the RC02 evidence table.
func TestCodecRejectsBadLocators(t *testing.T) {
	_, c := goldenRecords()
	for _, e := range []Evidence{
		{Class: ClassFrame},
		{Class: ClassAuthority, Locator: []byte{1}},
		{Class: ClassExclusion, Locator: []byte{1}},
		{Class: ClassFence, Locator: make([]byte, 16)}, // as before 2026-12-24
		{Class: ClassEtcd, Locator: make([]byte, 8)},
		{Class: ClassAcknowledge, Locator: make([]byte, 31)},
	} {
		r := c
		r.Evidence = []Evidence{e}
		if _, err := Encode(r); !errors.Is(err, ErrCorrupt) {
			t.Errorf("class %d locator of %d bytes accepted", e.Class, len(e.Locator))
		}
	}
}
