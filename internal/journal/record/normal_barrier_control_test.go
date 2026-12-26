package record

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func (f controlFixture) syncCut() BarrierCut {
	body := NormalBarrier{Authority: f.g.Authority, Origin: f.g.Origin, Recipient: f.g.Recipient,
		Cuts:    []NormalCut{{Volume: f.g.Origin.Volume, Selected: f.selected}},
		Sources: []SourceCoverage{{Stream: f.result.Stream, Holder: f.result.Creator, Through: f.result.Sequence, Last: f.result}}}
	return BarrierCut{Operation: f.g.Operation, Body: body}
}

func TestClientBarrierControls(t *testing.T) {
	f := newControlFixture(t)
	ref := f.result
	ref.Kind = NormalBarrierKind
	for i, c := range []NormalControl{
		{f.oa, BarrierRequest{Operation: f.g.Operation, Origin: f.g.Origin, Scope: 4}},
		{f.ao, f.syncCut()},
		{f.ao, BarrierDone{Operation: f.g.Operation, Barrier: &ref}},
		{f.ao, BarrierDone{Operation: f.g.Operation}},
		{f.ao, BarrierDone{Operation: f.g.Operation, Code: 17}},
	} {
		raw, err := EncodeControl(c)
		if err != nil {
			t.Fatalf("case %d: %v", i, err)
		}
		if kind := binary.BigEndian.Uint16(raw[12:]); kind != uint16(15+min(i, 2)) {
			t.Fatalf("case %d: kind %d", i, kind)
		}
		back, err := DecodeControl(raw)
		if err != nil {
			t.Fatal(err)
		}
		again, err := EncodeControl(back)
		if err != nil || !bytes.Equal(again, raw) {
			t.Fatalf("case %d: re-encoding differed: %v", i, err)
		}
	}
}

func TestClientBarrierControlBindings(t *testing.T) {
	f := newControlFixture(t)
	ref := f.result
	ref.Kind = NormalBarrierKind
	old := ref
	old.Creator.Incarnation = fixtureUUID(0x82)
	cut := f.syncCut()
	cut.Body.Cuts[0].Selected.Slot.Authority = f.otherAuthority().Authority
	extra := f.syncCut()
	extra.Body.Result.Code = 2
	for name, c := range map[string]NormalControl{
		"wrong origin":           {f.ao, BarrierRequest{Operation: f.g.Operation, Origin: f.g.Origin, Scope: 1}},
		"no scope":               {f.oa, BarrierRequest{Operation: f.g.Operation, Origin: f.g.Origin}},
		"other scope":            {f.oa, BarrierRequest{Operation: f.g.Operation, Origin: f.g.Origin, Scope: 5}},
		"wrong sequencer":        {f.oa, f.syncCut()},
		"wrong authority":        {f.otherAuthority(), f.syncCut()},
		"other cut":              {f.ao, cut},
		"result in body":         {f.ao, extra},
		"not a barrier":          {f.ao, BarrierDone{Operation: f.g.Operation, Barrier: &f.result}},
		"failed but names frame": {f.ao, BarrierDone{Operation: f.g.Operation, Barrier: &ref, Code: 1}},
		"unknown code":           {f.ao, BarrierDone{Operation: f.g.Operation, Code: 21}},
		"code truncated to OK":   {f.ao, BarrierDone{Operation: f.g.Operation, Code: 256}},
		"old launch":             {f.ao, BarrierDone{Operation: f.g.Operation, Barrier: &old}},
	} {
		if _, err := EncodeControl(c); err == nil {
			t.Errorf("%s encoded", name)
		}
	}
}
