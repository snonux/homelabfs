package record

import "testing"

func TestDirectoryPageNeedsOptInAndOneKindPerEntry(t *testing.T) {
	f := newControlFixture(t)
	const page = uint64(1 << 63)
	q := f.read()
	q.Kind, q.Name, q.Cookie = 3, nil, page
	attr := fixtureMetadata(4, 2, 1000, 0755, 0, 2)
	gen := fixtureUUID(77)
	entry := ReadEntry{Name: "a", Object: fixtureObject(), EntryRevision: 1, Cookie: page + 1}
	p := ReadReply{Read: q.Read, Cut: f.selected, Generation: 1, Attr: &attr,
		Entries: []ReadEntry{entry}, Data: append(gen[:], 1), EOF: true}
	check := func() error { return CheckReadReply(NormalControl{f.oa, q}, NormalControl{f.ao, p}) }
	if err := check(); err != nil {
		t.Fatal(err)
	}
	q.Cookie = 0
	if check() == nil {
		t.Fatal("accepted additional fields on an ordinary READDIR")
	}
	q.Cookie = page
	for _, invalid := range [][]byte{nil, gen[:], append(gen[:], 0), append(gen[:], 4), append(gen[:], 1, 1), append(make([]byte, 16), 1)} {
		p.Data = invalid
		if check() == nil {
			t.Fatalf("accepted directory data %x", invalid)
		}
	}
	p.Data = append(gen[:], 1)
	p.Entries[0].Cookie++
	if check() == nil {
		t.Fatal("a page skipped a name")
	}
	p.Entries[0].Cookie = page + 1
	p.Attr = nil
	if check() == nil {
		t.Fatal("missing directory metadata")
	}
}
