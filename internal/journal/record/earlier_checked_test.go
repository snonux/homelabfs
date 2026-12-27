package record

import (
	"encoding/binary"
	"testing"
)

// 9d5, 6a: EarlierDataChecked is control kind 14 with one byte after the header.
// Rules 1 and 2 exist; a reader takes no other for them.
func TestEarlierDataCheckedKind(t *testing.T) {
	f := newControlFixture(t)
	raw, err := EncodeControl(NormalControl{f.oa, EarlierDataChecked{Rule: 1}})
	if err != nil {
		t.Fatal(err)
	}
	if kind := binary.BigEndian.Uint16(raw[12:]); kind != 14 || len(raw) != 24+controlHeaderBytes+1+4 || raw[len(raw)-5] != 1 {
		t.Fatalf("kind %d, %d bytes", kind, len(raw))
	}
	if back, err := DecodeControl(raw); err != nil || back.Payload != (EarlierDataChecked{Rule: 1}) || back.Header != f.oa {
		t.Fatalf("roundtrip: %+v %v", back, err)
	}
	if raw2, err := EncodeControl(NormalControl{f.oa, EarlierDataChecked{Rule: 2}}); err != nil || len(raw2) != len(raw) || raw2[len(raw2)-5] != 2 {
		t.Fatalf("rule 2: %x %v", raw2, err)
	}
	for _, rule := range []uint8{0, 3} {
		if _, err := EncodeControl(NormalControl{f.oa, EarlierDataChecked{Rule: rule}}); err == nil {
			t.Fatalf("rule %d encoded", rule)
		}
	}
}
