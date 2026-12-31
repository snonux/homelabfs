package normalnode

import (
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/vfs"
)

// A launch of B behind the lost one made its report for an attempt already. The next one takes the file, and another attempt goes on.
func TestReview8aAReportBeforeTheFile(t *testing.T) {
	k := lives(t, 9810, 2)
	k.allDown()
	if _, err := k.reportOf(roleB).seal(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := k.reportOf(roleC).seal(t.Context()); err != nil {
		t.Fatal(err)
	}
	saved, err := k.saves()
	if err != nil {
		t.Fatal(err)
	}
	r := k.reportOf(roleB)
	r.copies = r.openCopies
	t.Log("the launch with the report:", r.takeJournals(t.Context(), k.promise.PredecessorAuthority, saved.File))
	k.boot(roleB)
	if err := k.takes(saved.File); err != nil {
		t.Fatal("the next launch:", err)
	}
	if _, err := k.both(); err == nil {
		t.Log("the first attempt goes on")
	} else {
		t.Log("the first attempt:", err)
	}
	k.promise.Transition = id(202)
	b, err := k.both()
	if err != nil {
		t.Fatal("another attempt:", err)
	}
	if b.Basis.Own != selection.OwnKept {
		t.Fatalf("%+v", b.Basis)
	}
	e, err := k.evidenceOf(b)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.begins(roleB, e); err != nil {
		t.Fatal(err)
	}
}

// B wrote a part of its set, and with it that A's disk had more than it has now. B has that word on its own disk as it takes the file.
func TestReview8aThePartOfASetSaysMore(t *testing.T) {
	k := lives(t, 9820, 2)
	r := k.report()
	n := int(r.kept.next.Of)
	k.power[roleB].mu.Lock()
	k.power[roleB].at = k.power[roleB].syncs + n - 1
	k.power[roleB].mu.Unlock()
	if _, err := r.seal(t.Context()); err == nil {
		t.Fatal("no cut")
	}
	k.allDown()
	k.nodes[roleB].r.roles.cfg.Journal = id(211) // each launch of a daemon has a journal of its own
	stream, frames := k.ofA7b()
	last := uint64(len(frames)) - 6
	for n := last + 1; n <= uint64(len(frames)); n++ {
		if err := k.disks[roleA].Unlink(t.Context(), fmt.Sprintf("%s/s%020d.hfsn", segment.OriginDirectory(stream), n)); err != nil {
			t.Fatal(err)
		}
	}
	saved, err := k.saves()
	if err != nil {
		t.Fatal(err)
	}
	if err := k.takes(saved.File); err != nil {
		t.Log("B refuses:", err)
		return
	}
	lost := k.looksAt(roleB, k.old).runs.lost
	_, err = k.both()
	if !lost && errors.Is(err, survey.ErrJournals) {
		t.Errorf("B took it, the plan misses nothing, and behind S5: %v", err)
	} else {
		t.Log(lost, err)
	}
}

// A person took the journals from an old image of A's disk first, and brings the right ones later. B says yes to them and keeps nothing.
func TestReview8aTheRightFileBehindAnOldOne(t *testing.T) {
	m := newMix(t, 9830, vfs.Lose)
	if !m.begin() || !m.work(2) {
		t.Fatal("dark")
	}
	w, _ := m.keeping.own("own")
	if err := m.accepted(w); err != nil {
		t.Fatal(err)
	}
	s := w.told()
	m.own[w.operation] = s.State == origin.Replied && !s.NoEffect && s.Denied == nil
	if !m.own[w.operation] {
		t.Fatal("nobody was told")
	}
	k := m.over(t)
	k.allDown()
	right, err := k.saves()
	if err != nil {
		t.Fatal(err)
	}
	stream, frames := k.ofA7b()
	last := uint64(0)
	for _, raw := range frames { // the frame before the grant of the write
		if ref, _ := record.NormalReference(raw); ref.Kind == record.NormalGrantKind {
			last = ref.Sequence - 1
		}
	}
	for n := last + 1; n <= uint64(len(frames)); n++ {
		if err := k.disks[roleA].Unlink(t.Context(), fmt.Sprintf("%s/s%020d.hfsn", segment.OriginDirectory(stream), n)); err != nil {
			t.Fatal(err)
		}
	}
	old, err := k.saves()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("the old image ends at %d, the right one at %d", old.Ends[0].Sequence, right.Ends[0].Sequence)
	if err := k.takes(old.File); err != nil {
		t.Fatal(err)
	}
	k.boot(roleB)
	k.nodes[roleB].r.roles.cfg.Journal = id(212) // as every launch of a daemon
	if err := k.takes(right.File); err != nil {
		t.Log("B says no, which is right:", err)
		return
	}
	b, err := k.both()
	if err != nil {
		t.Fatal(err)
	}
	e, err := k.evidenceOf(b)
	if err != nil {
		t.Fatal(err)
	}
	start, err := k.begins(roleB, e)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.answered(start); err != nil {
		t.Errorf("B took the right file without an error, and the successor begins: %v", err)
	}
}
