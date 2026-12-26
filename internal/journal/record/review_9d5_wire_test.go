package record

import "testing"

// The existing 3.0 tag 10 is used on already negotiated normal sessions.
// A nonempty reply built by the earlier peer still has a defined shape
// there (Normal-format part 02, "tags 1–10 and their bytes are unchanged").
func TestReview9d5OriginalReadReplyWithAnEntry(t *testing.T) {
	f := newControlFixture(t)
	h, err := marshal(f.ao)
	if err != nil {
		t.Fatal(err)
	}
	type originalEntry struct {
		Name          string
		Object        ObjectID
		EntryRevision uint64
		Cookie        uint64
	}
	payload, err := marshal(struct {
		Read       UUID
		Cut        SelectedRef
		Generation uint64
		Code       uint16
		Object     *ObjectID
		Attr       *Metadata
		Entries    []originalEntry
		Data       []byte
		EOF        bool
	}{Read: fixtureUUID(0xd0), Cut: f.selected, Generation: 1, Entries: []originalEntry{{Name: "a", Object: fixtureObject(), EntryRevision: 1, Cookie: 1}}, EOF: true})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := normalEnvelope("HFSNCTL\x00", 10, append(h, payload...))
	if err != nil {
		t.Fatal(err)
	}
	reply, err := DecodeControl(raw)
	if err != nil {
		t.Fatalf("HFSNCTL 3.0 tag 10 with one original entry: %v", err)
	}
	q := f.read()
	q.Kind, q.Name = 3, nil
	if err := CheckReadReply(NormalControl{f.oa, q}, reply); err != nil {
		t.Fatal(err)
	}
}
