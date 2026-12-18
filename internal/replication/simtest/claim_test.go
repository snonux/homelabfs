package simtest

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/origin"
)

func grantOf(args any) record.NormalGrant {
	return record.NormalGrant{Mutation: record.Mutation{Intent: record.Intent{Arguments: args}}}
}

// claim.matches is the G-09 guard on A's granted intent: every
// client-visible field must be the client's own. Each case changes one.
func TestClaimMatchesRefusesForeignIntent(t *testing.T) {
	t.Parallel()
	mode, other := uint16(0o600), uint16(0o644)
	alloc, wrong := record.ObjectID{Allocation: record.UUID{7}}, record.ObjectID{Allocation: record.UUID{8}}
	cases := []struct {
		name  string
		in    Intent
		args  any
		match bool
	}{
		{"write", write("f", 2, "xy"), record.Write{Offset: 2, Data: []byte("xy")}, true},
		{"write offset", write("f", 2, "xy"), record.Write{Offset: 3, Data: []byte("xy")}, false},
		{"write data", write("f", 2, "xy"), record.Write{Offset: 2, Data: []byte("xz")}, false},
		{"append offset is A's", Intent{Kind: "append", Data: []byte("xy")}, record.Write{Offset: 9, Data: []byte("xy")}, true},
		{"append data", Intent{Kind: "append", Data: []byte("xy")}, record.Write{Offset: 9, Data: []byte("x")}, false},
		{"write as truncate", write("f", 2, "xy"), record.Truncate{Size: 2}, false},
		{"truncate size", Intent{Kind: "truncate", Size: 2}, record.Truncate{Size: 1}, false},
		{"chmod mode", Intent{Kind: "chmod", Mode: mode}, record.Setattr{Mask: 1, Mode: &other}, false},
		{"chmod mask", Intent{Kind: "chmod", Mode: mode}, record.Setattr{Mask: 3, Mode: &mode}, false},
		{"create name", Intent{Kind: "create", Name: "g", Mode: mode}, record.Create{Name: "h", Object: alloc, RequestedMode: mode}, false},
		{"create allocation", Intent{Kind: "create", Name: "g", Mode: mode}, record.Create{Name: "g", Object: wrong, RequestedMode: mode}, false},
		{"create", Intent{Kind: "create", Name: "g", Mode: mode}, record.Create{Name: "g", Object: alloc, RequestedMode: mode}, true},
		{"rename target", Intent{Kind: "rename", Name: "f", NewName: "g"}, record.Rename{SourceName: "f", DestinationName: "h"}, false},
		{"unlink name", Intent{Kind: "unlink", Name: "f"}, record.Unlink{Name: "g"}, false},
	}
	for _, tc := range cases {
		c := &claim{intent: tc.in, allocation: alloc}
		if err := c.matches(grantOf(tc.args)); (err == nil) != tc.match {
			t.Errorf("%s: matches = %v, want match %v", tc.name, err, tc.match)
		}
	}
}

// A grant whose intent does not carry the client's call is refused before
// O binds or submits anything: O holds no operation for it afterwards.
func TestForeignGrantIsNotBound(t *testing.T) {
	t.Parallel()
	w := New(t, 1)
	w.Bus.Fault(hold(to("grant", NodeC)))
	c := w.Submit(NodeC, "c", write("f", 0, "CC"))
	w.Run()
	w.O[NodeC].claims[c.ID].intent.Data = []byte("XX") // the client asked for something else
	if err := w.O[NodeC].grant(w.grantFrame(c)); err == nil {
		t.Fatal("a grant for another intent was bound")
	}
	if _, known := w.O[NodeC].Origin.Status(c.ID); known || state(w, c) == origin.Staged {
		t.Fatal("O submitted a claim for a foreign grant")
	}
}
