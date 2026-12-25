package fsservice

import "git.buetow.org/homelabfs/internal/journal/record"

// What the index can take on the disk (task gl5; docs/spec/Durability/05-full-dataset.md, "The
// reserve"). Each frame of the journal counts by what it can leave there.
const (
	// indexPerFrame bounds what the index takes for a frame that makes something, at rest, and
	// so also what writing all of its pages anew takes, once. The most that was measured is 1168
	// bytes (files of 4 KiB with names of 250 bytes), 1185 on ZFS, and 1849 for
	// symlinks with a text of 4 KiB, which the index holds.
	indexPerFrame = 2 << 10
	// indexInPlace is for a frame that puts new records in the place of old ones. Its receipt
	// stays: 60 bytes, in pages that may be half empty, written anew once. About 130 were
	// measured.
	indexInPlace = 512
	// indexSums is the part of a write's data for the sums of new blocks: 32 bytes for each
	// 4 KiB, with the same air.
	indexSums = 32
)

// indexUse counts the frames of the journal by what they can leave in the index. The start
// counts them from the journal and the service as it appends, so both have one number.
type indexUse struct {
	saved   int64 // by which all frames so far stay below indexPerFrame each
	small   int64 // the frames in place
	inPlace bool  // the last mutation was in place and its commit is still to come
}

// see counts one frame. One that it does not know has the whole bound, and so have the
// frames that open and close a segment, which only a reader sees.
func (u *indexUse) see(payload any) {
	switch p := payload.(type) {
	case record.Mutation:
		if u.inPlace = changesInPlace(p.Redo); u.inPlace {
			data := 0
			if w, ok := p.Intent.Arguments.(record.Write); ok {
				data = len(w.Data)
			}
			u.small++
			u.saved += indexPerFrame - min(indexPerFrame, indexInPlace+int64(data)/indexSums)
		}
	case record.Commit:
		if u.inPlace {
			u.small++
			u.saved += indexPerFrame - indexInPlace
		}
		u.inPlace = false
	}
}

// changesInPlace: one object that is there gets new attributes or data, and no name, reference
// or parent changes.
func changesInPlace(r record.Redo) bool {
	return len(r.Objects) == 1 && r.Objects[0].ExpectedRevision != 0 && len(r.Entries)+len(r.Ledgers)+len(r.Parents) == 0
}

// disk is the bound for a journal of that many frames.
func (u *indexUse) disk(frames int64) int64 { return frames*indexPerFrame - u.saved }
