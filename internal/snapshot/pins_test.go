package snapshot

import (
	"reflect"
	"testing"

	"git.buetow.org/homelabfs/internal/retention"
)

func TestPinRule(t *testing.T) {
	c := cutRecord()
	set := c.Set
	snap := []retention.Pin{
		{Category: retention.CategorySnapshot, Stream: stream(0x0a), From: 1, ID: PinID(set)},
		{Category: retention.CategorySnapshot, Stream: stream(0x0c), From: 1, ID: PinID(set)},
	}
	backup := []retention.Pin{{Category: retention.CategoryBackup, Stream: stream(0x0a), From: 1, ID: PinID(set)}}
	cases := []struct {
		name   string
		cut    *Barrier
		latest *BackupRelease
		want   []retention.Pin
	}{
		{"no cut", nil, nil, nil},
		{"cut, no release", &c, nil, snap},
		{"replace", &c, ptr(replace()), backup},
		{"discard", &c, ptr(discard()), nil},
		{"retire", &c, ptr(retire()), nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Pins(tc.cut, tc.latest)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("pins\nwant %+v\ngot  %+v", tc.want, got)
			}
		})
	}
}

func TestPinRuleIgnoresANonCutRecord(t *testing.T) {
	r := requested()
	if got := Pins(&r, nil); got != nil {
		t.Fatalf("a REQUESTED record produced pins: %+v", got)
	}
}
