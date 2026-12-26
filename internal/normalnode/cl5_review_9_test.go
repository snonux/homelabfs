package normalnode

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/segment"
)

// Ninth review of cl5 (REVIEW-cl5-9.md), W1 for an own journal. The seal of a full instance is gone, 80 synced bytes. The
// read runs over the limit of an instance, so the loss passes for a limit, which since U4 is no damage. 0b449276 noted it.
func TestRcl9W1_ALostSealOfAnOwnJournalIsCalledALimit(t *testing.T) {
	disk := newSyncDisk(t)
	stream, limits := earlierJournal(id(60)), segment.OriginLimits{Instance: segment.Limits{Segments: 4096, Bytes: 64 << 20}} // those of the daemon
	if err := makeOriginDirectory(t.Context(), disk, stream); err != nil {
		t.Fatal(err)
	}
	src, err := segment.OpenRollingOriginSource(t.Context(), disk, stream, limits)
	for n := uint64(1); err == nil && n <= 4098; n++ {
		_, err = src.Append(t.Context(), ownFrame(t, stream, n))
	}
	if err != nil {
		t.Fatal(err)
	}
	j := NewSharedJournals(disk, limits)
	if err := j.Damaged(t.Context(), testAuthorityValue(), id(2), id(50)); err != nil {
		t.Fatal("whole:", err)
	}
	dir := segment.OriginDirectory(stream)
	seal := dir + "/x00000000000000000000.seal"
	if err := errors.Join(disk.Unlink(t.Context(), seal), disk.SyncDir(t.Context(), dir)); err != nil {
		t.Fatal(err)
	}
	_, opens := j.Earlier(t.Context(), testAuthorityValue(), id(2), id(50))
	if err := j.Damaged(t.Context(), testAuthorityValue(), id(2), id(50)); err == nil {
		t.Errorf("a synced file of an own journal is gone, and this is no damage; the open says: %v", opens)
	}
}
