package normalnode

import (
	"context"
	"io/fs"
	"strings"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Eighth review of cl5 (REVIEW-cl5-8.md): what else is called damage on a disk that lost nothing.

type rcl8Refusing struct {
	segment.Backend
	dir   string
	wrong error
}

func (d rcl8Refusing) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	if strings.HasPrefix(name, d.dir) {
		return nil, d.wrong
	}
	return d.Backend.Open(ctx, name, flag, mode)
}

// U3, own journals. The process has no file left, or may not read: this says nothing about the disk.
func TestRcl8U3_AnOwnJournalAndAnErrorThatIsNotTheDisks(t *testing.T) {
	for _, wrong := range []syscall.Errno{syscall.EMFILE, syscall.ENOMEM, syscall.EACCES} {
		disk := newSyncDisk(t)
		stream := earlierJournal(id(60))
		writeJournal(t, disk, stream, 2)
		j := NewSharedJournals(rcl8Refusing{disk, segment.OriginDirectory(stream), wrong}, sharedLimits)
		if _, err := j.Earlier(t.Context(), testAuthorityValue(), id(2), id(50)); err == nil {
			t.Fatal("it opens")
		}
		if err := j.Damaged(t.Context(), testAuthorityValue(), id(2), id(50)); err != nil {
			t.Errorf("a whole journal is called damaged: %v", err)
		}
	}
}

// U4. "A limit is no damage", says the spec, and noteDamaged holds to it for a copy. Damaged does not: with a smaller limit
// than the start that wrote it, a whole own journal is called damaged.
func TestRcl8U4_ALimitIsNoDamageOfAnOwnJournal(t *testing.T) {
	disk := newSyncDisk(t)
	writeJournal(t, disk, earlierJournal(id(60)), 5)
	j := NewSharedJournals(disk, segment.OriginLimits{Instance: segment.Limits{Segments: 2, Bytes: 1 << 20}, Instances: 2})
	if _, err := j.Earlier(t.Context(), testAuthorityValue(), id(2), id(50)); err == nil {
		t.Fatal("it opens")
	}
	if err := j.Damaged(t.Context(), testAuthorityValue(), id(2), id(50)); err != nil {
		t.Errorf("a whole journal is called damaged: %v", err)
	}
}

// U6, with a real trim. B's copy of C's journal was trimmed, so its first frames are gone for good and on purpose. Holds
// says of such a frame that it "is an error"; since S7 it is also a loss.
func TestRcl8U6_HoldsIsAskedForATrimmedFrame(t *testing.T) {
	w := newTrimWorld(t, 980)
	s := w.kind(kindCopy)
	rcv := w.svc[roleB].current().receiver
	src, err := rcv.Copy(s)
	if err != nil {
		t.Fatal(err)
	}
	var early record.NormalRef
	if err := segment.ScanOriginSource(t.Context(), w.disks[roleC].Simulator, s, trimLimits, func(ref record.NormalRef, _ []byte) error {
		if ref.Sequence == 2 {
			early = ref
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := rcv.Holds(t.Context(), early); err != nil {
		t.Fatal(err)
	}
	w.finish(s)
	if _, err := w.disks[roleB].Simulator.Stat(t.Context(), "replica-lost-v3"); err == nil {
		t.Fatal("a trace before the question")
	}
	if err := rcv.Holds(t.Context(), early); err == nil {
		t.Fatalf("frame 2 is still there; %v", src.Anchors())
	}
	if _, err := w.disks[roleB].Simulator.Stat(t.Context(), "replica-lost-v3"); err == nil {
		t.Error("the copy was trimmed as it should be, and B's disk has a trace")
	}
}
