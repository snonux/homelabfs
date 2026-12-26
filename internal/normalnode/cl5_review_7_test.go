package normalnode

import (
	"fmt"
	"os"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/segment"
)

// Seventh review of cl5 (REVIEW-cl5-7.md), place 4: a cut end is what a kill leaves, wherever it is. Half of the first frame
// is one too: a start that was killed in its first write. Guard: every length of a cut frame, the first and a later one.
func TestRcl7EveryCutOfAnOwnJournalIsNoDamage(t *testing.T) {
	for _, whole := range []uint64{0, 1, 2} {
		stream := earlierJournal(id(60))
		raw := ownFrame(t, stream, whole+1)
		for size := range raw {
			disk := newSyncDisk(t)
			writeJournal(t, disk, stream, whole)
			name := fmt.Sprintf("%s/s%020d.hfsn", segment.OriginDirectory(stream), whole+1)
			f, err := disk.Open(t.Context(), name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
			if err == nil && size > 0 {
				_, err = f.WriteAt(t.Context(), raw[:size], 0)
			}
			if err != nil || f.Close() != nil {
				t.Fatal(err)
			}
			j := NewSharedJournals(disk, sharedLimits)
			if _, err := j.Earlier(t.Context(), testAuthorityValue(), id(2), id(50)); err == nil {
				t.Fatalf("%d whole frames and %d bytes: it opens", whole, size)
			}
			if err := j.Damaged(t.Context(), testAuthorityValue(), id(2), id(50)); err != nil {
				t.Errorf("%d whole frames and %d of %d bytes: %v", whole, size, len(raw), err)
			}
		}
	}
}

// S4, below the daemon: a healthy journal without a frame, beside a cut one.
func TestRcl7S4_AJournalWithoutAFrameIsNoDamage(t *testing.T) {
	disk := newSyncDisk(t)
	writeJournal(t, disk, earlierJournal(id(60)), 2)
	tear(t, disk, earlierJournal(id(60)), 3)
	writeJournal(t, disk, earlierJournal(id(61)), 0)
	j := NewSharedJournals(disk, sharedLimits)
	if _, err := j.Earlier(t.Context(), testAuthorityValue(), id(2), id(50)); err == nil {
		t.Fatal("the cut journal opens")
	}
	if err := j.Damaged(t.Context(), testAuthorityValue(), id(2), id(50)); err != nil {
		t.Error(err)
	}
}
