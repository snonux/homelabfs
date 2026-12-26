package allorigin_test

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// A change while the adapter assembles one fsapi result must discard even
// the good first part. The caller never received an intermediate revision.
func TestReview9d5RevisionChangedBetweenReplies(t *testing.T) {
	a, h := newAdapter(t)
	h.reads.answer = func(q record.ReadRequest, p *record.ReadReply) {
		p.Attr = dirMeta()
		p.Data = directoryData(1)
		if q.Cookie == record.DirectoryPageFlag {
			p.Entries = []record.ReadEntry{{Name: "first", Object: file, EntryRevision: 1, Cookie: record.DirectoryPageFlag + 1}}
			return
		}
		p.Attr.Revision++
		p.Entries = []record.ReadEntry{{Name: "second", Object: file, EntryRevision: 1, Cookie: record.DirectoryPageFlag + 2}}
		p.EOF = true
	}
	got, err := a.Dispatch(t.Context(), reader, fsapi.Command{Operation: fsapi.Readdir, Mount: volume, Object: file, Limit: 2})
	if len(h.reads.requests) != 2 || !errors.Is(err, fsapi.Stale) || len(got.Entries) != 0 || got.Attr != nil || got.DirectoryRevision != 0 {
		t.Fatalf("mixed listing %+v, %v in %d calls", got, err, len(h.reads.requests))
	}
}
