package daemoncli

import (
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Attack (review of cb5): A dies with some hold-acks of a set in hand, or in the moment after it told the hold tool CAPTURED. The next
// sequencer must tell INCOMPLETE and refuse the missing acks in the first case, and CAPTURED in the second, whose set must still restore.
func TestReviewCb5ADiesInAPhase(t *testing.T) {
	t.Run("some acks", func(t *testing.T) {
		l := newSnapshotLab(t)
		l.makes(4, 1, 2)
		set := l.s.set(0xc1)
		l.s.hold(set.id, l.s.auth)
		l.s.awaitPhase(set.id, "HELD")
		entries := l.s.allow.Entries
		for _, x := range entries[:4] {
			if err := set.ack(x); err != nil {
				t.Fatal(err)
			}
		}
		l.takenOver()
		for _, x := range entries[4:] {
			if err := set.ack(x); err == nil {
				t.Fatal("a late hold-ack was taken")
			}
		}
		if st := l.ended(set.id); *st.Outcome != "INCOMPLETE" || !st.Pinned {
			t.Fatalf("%+v", st)
		}
		l.makes(4, 2)
		l.takes(0xc2)
	})
	t.Run("just told", func(t *testing.T) {
		l := newSnapshotLab(t)
		l.makes(4, 1, 2)
		want := len(l.want)
		set := l.s.set(0xc3)
		set.captured()
		l.takenOver()
		if st := l.ended(set.id); *st.Outcome != "CAPTURED" || !st.Pinned {
			t.Fatalf("%+v", st)
		}
		if got := set.restoredNames(); len(got) != want {
			t.Fatalf("restores %d names of %d", len(got), want)
		}
		began := time.Now()
		if _, err := l.s.c.call(2, clientRoot, createCommand(l.s.c.root(2), "behind")); err != nil {
			t.Fatal(time.Since(began), err, fsapi.OK)
		}
	})
}

// Attack: the next sequencer is asked for a set before anybody wrote under its authority. The set must have all that the lost A acknowledged.
func TestReviewCb5SetAtASuccessorBeforeItsFirstWrite(t *testing.T) {
	l := newSnapshotLab(t)
	l.makes(4, 1, 2)
	l.takenOver()
	l.takes(0xc5)
	l.makes(1, 2)
	l.takes(0xc6)
}
