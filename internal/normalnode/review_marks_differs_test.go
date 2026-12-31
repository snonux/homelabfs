package normalnode

import (
	"os"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Second look at 8r3: other frames were found. The next rereading is interrupted behind an older mark, and the pass
// after it begins at that one. It must not call that well.
func TestReviewDiffersOverAnInterruptedRereading(t *testing.T) {
	w := newMarksWorld(t, 87780)
	for range 8 {
		w.round(8)
		w.passReads()
	}
	stream := w.copies.streamOfC()
	raw := w.copies.journal(roleC)[2]
	r, err := record.DecodeNormal(raw)
	if err != nil {
		t.Fatal(err)
	}
	r.Observed.Seconds++
	other, err := record.EncodeNormal(r)
	if err != nil {
		t.Fatal(err)
	}
	f, err := w.copies.disk.Simulator.Open(t.Context(), w.copies.copyFile(3), os.O_WRONLY, 0)
	if err == nil {
		_, err = f.WriteAt(t.Context(), other, 0)
		_ = f.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	src, err := w.copies.rcv.Copy(stream)
	if err != nil {
		t.Fatal(err)
	}
	s := w.p.seen.streams[stream]
	s.at = record.NormalRef{}
	last, before := s.marks[len(s.marks)-1], s.marks[len(s.marks)-3]
	if err := s.readAgain(t.Context(), src, last, 1000); err == nil || !s.differs {
		t.Fatal("not found")
	}
	w.copies.disk.seq.Store(before.last.Sequence + 3)
	w.copies.disk.failRead.Store(true)
	if err := s.readAgain(t.Context(), src, last, 1000); err == nil {
		t.Fatal("not interrupted")
	}
	w.copies.disk.failRead.Store(false)
	if err := s.readAgain(t.Context(), src, before, 1000); err == nil {
		t.Errorf("frame 3 is still another one, and the rereading up to %d is called good; differs: %v", before.last.Sequence, s.differs)
	}
}
