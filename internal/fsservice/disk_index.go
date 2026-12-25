package fsservice

import (
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/storage"
)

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
	// measured. Two such frames leave more, which counts besides: the first write in a group of
	// blocks, and one that writes the text of a symlink anew (review of gl5, J1 and J2).
	indexInPlace = 512
	// indexSums is the part of a write's data for the sums of new blocks: 32 bytes for each
	// 4 KiB, with the same air.
	indexSums = 32
	// indexGroup is for the sums of one group of 64 blocks, 256 KiB: a record of 2 KiB, however few
	// of the blocks have data. Two of them do not fit in a page of 4 KiB, and it is written anew
	// once. The first group of a file is in what its create counts.
	indexGroup = 8 << 10
)

// indexUse counts the frames of the journal by what they can leave in the index. The start
// counts them from the journal and the service as it appends, so both have one number.
type indexUse struct {
	saved   int64 // by which all frames so far stay below indexPerFrame each
	small   int64 // the frames in place
	inPlace bool  // the last mutation was in place and its commit is still to come
	// groups has a bit for each group of blocks that a write ever reached, by object and by the
	// number of 64 groups. One stays when the file is cut, as its page does.
	groups map[record.ObjectID]map[uint64]uint64
}

// see counts one frame. One that it does not know has the whole bound, and so have the
// frames that open and close a segment, which only a reader sees.
func (u *indexUse) see(payload any) {
	switch p := payload.(type) {
	case record.Mutation:
		u.saved -= textAnew(p.Redo)
		if u.inPlace = changesInPlace(p.Redo); u.inPlace {
			sums := int64(0)
			if w, ok := p.Intent.Arguments.(record.Write); ok {
				sums = max(min(int64(len(w.Data))/indexSums, indexPerFrame-indexInPlace), u.newGroups(w)*indexGroup)
			}
			u.small++
			u.saved += indexPerFrame - indexInPlace - sums
		}
	case record.Commit:
		if u.inPlace {
			u.small++
			u.saved += indexPerFrame - indexInPlace
		}
		u.inPlace = false
	case record.Reclaim:
		delete(u.groups, p.Object)
	}
}

// newGroups counts the groups of blocks, but for the first of a file, that no write reached before.
func (u *indexUse) newGroups(w record.Write) (n int64) {
	const size = storage.BlockSize * storage.GroupBlocks
	if len(w.Data) == 0 {
		return 0
	}
	for g := w.Offset / size; g <= (w.Offset+uint64(len(w.Data))-1)/size; g++ {
		at, bit := g/64, uint64(1)<<(g%64)
		if g == 0 || u.groups[w.Object][at]&bit != 0 {
			continue
		}
		if u.groups == nil {
			u.groups = map[record.ObjectID]map[uint64]uint64{}
		}
		if u.groups[w.Object] == nil {
			u.groups[w.Object] = map[uint64]uint64{}
		}
		u.groups[w.Object][at] |= bit
		n++
	}
	return n
}

// oneText is the longest text of a symlink. What is held for one remove has room for it once.
const oneText = 4 << 10

// textAnew is for the texts of symlinks that a mutation writes anew, as they are in the record of
// the object: twice, since the pages of before stay in the file. When a name goes, the part for that
// remove has one text, so an unlink counts none. A rename of a symlink over another writes both, and
// counts them if they are longer together than one can be (review of gl5, K2); lineOf then does
// not take it for a remove, because nothing is held for it.
func textAnew(r record.Redo) (n int64) {
	names := 0
	for _, e := range r.Entries {
		if e.Before.Target != nil {
			names--
		}
		if e.After.Target != nil {
			names++
		}
	}
	for _, o := range r.Objects {
		if o.ExpectedRevision != 0 {
			n += int64(len(o.After.SymlinkText))
		}
	}
	if names < 0 && n <= oneText {
		return 0
	}
	return 2 * n
}

// changesInPlace: one object that is there gets new attributes or data, and no name, reference
// or parent changes.
func changesInPlace(r record.Redo) bool {
	return len(r.Objects) == 1 && r.Objects[0].ExpectedRevision != 0 && len(r.Entries)+len(r.Ledgers)+len(r.Parents) == 0
}

// disk is the bound for a journal of that many frames.
func (u *indexUse) disk(frames int64) int64 { return frames*indexPerFrame - u.saved }
