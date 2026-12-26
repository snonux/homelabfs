package sequencer_test

import (
	"bytes"
	"math"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Interleaving page-aware and legacy callers on the same session must
// never change legacy bytes. The exact end still has the serving UUID.
func TestConfirm9d5CookieModesDoNotLeak(t *testing.T) {
	f := newFixture(t)
	f.published()
	s := f.readServer()
	legacy := f.readRequest(record.ReadRequest{Kind: readReaddir, Object: root})
	wire := func() []byte {
		t.Helper()
		reply, err := s.Serve(t.Context(), legacy)
		if err != nil {
			t.Fatal(err)
		}
		p := reply.Payload.(record.ReadReply)
		if p.Code != 0 || p.Attr != nil || len(p.Data) != 0 || len(p.Entries) != 2 || p.Entries[1].Cookie != 2 {
			t.Fatal(p)
		}
		raw, err := record.EncodeControl(reply)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	before := wire()
	ask := func(cookie uint64) record.ReadReply {
		return serve(t, s, f.readRequest(record.ReadRequest{Kind: readReaddir, Object: root, Cookie: cookie}))
	}
	gen := f.view.Generation()
	if p := ask(record.DirectoryPageFlag + 2); p.Code != 0 || !p.EOF || len(p.Entries) != 0 || !bytes.Equal(p.Data, gen[:]) {
		t.Fatal(p)
	}
	if p := ask(math.MaxUint64); p.Code != uint16(fsapi.Invalid) {
		t.Fatal(p)
	}
	if p := ask(record.DirectoryPageFlag - 1); p.Code != uint16(fsapi.Unsupported) {
		t.Fatal(p)
	}
	if !bytes.Equal(before, wire()) {
		t.Fatal("legacy reply changed after a flagged READDIR")
	}
}
