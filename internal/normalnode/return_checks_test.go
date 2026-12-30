package normalnode

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

// C's journal has a return whose report says more than A's floor leaves to compare: the
// floor rose since. What lies above it must agree as before.
func TestRestartHistoryAboveAFloor(t *testing.T) {
	s := restartStreams(restartAuthority())[0]
	old := record.Launch{Node: s.Origin, Incarnation: id(91)}
	next := record.Launch{Node: s.Origin, Incarnation: id(92)}
	d := orderedLocalDisk{order: map[record.Launch]int{old: 1, next: 2}}
	ref := func(at uint64, kind uint16, b byte) record.NormalRef {
		return record.NormalRef{Stream: s, Sequence: at, Creator: old, Kind: kind, SHA256: record.Hash{b}}
	}
	frame := func(r record.NormalRef) recovery.Frame {
		return recovery.Frame{Ref: r, Record: record.NormalRecord{Stream: s, Sequence: r.Sequence, Creator: r.Creator}}
	}
	below, last := ref(1, record.NormalFragmentKind, 1), ref(2, record.NormalResultKind, 2)
	third := ref(3, record.NormalFragmentKind, 3)
	low := record.ReportFloor{Through: 1, Last: below, Prefix: record.Hash{7}}
	floor := record.ReportFloor{Through: 2, Last: last, Prefix: record.Hash{8}}
	report := record.LifetimeReport{Authority: record.Hash{1}, Old: old, Successor: next, Attempt: id(74), VerifiedThrough: 3, Last: &third,
		Fragments: []record.NormalRef{below, third}, Results: []record.NormalRef{last}, Exclusion: record.Hash{2}}
	for name, tc := range map[string]struct {
		change func(*record.LifetimeReport)
		want   bool
	}{
		"as it is":        {func(*record.LifetimeReport) {}, true},
		"above a lower":   {func(p *record.LifetimeReport) { p.Floor, p.Fragments = &low, p.Fragments[1:] }, true},
		"above this one":  {func(p *record.LifetimeReport) { p.Floor, p.Fragments, p.Results = &floor, p.Fragments[1:], nil }, true},
		"above a later":   {func(p *record.LifetimeReport) { f := floor; f.Through = 3; p.Floor = &f }, false},
		"lacks one above": {func(p *record.LifetimeReport) { p.Fragments = p.Fragments[:1] }, false},
		"one too short":   {func(p *record.LifetimeReport) { p.VerifiedThrough = 2 }, false},
		"another last":    {func(p *record.LifetimeReport) { l := third; l.SHA256[0]++; p.Last = &l }, false},
	} {
		p := report
		tc.change(&p)
		at := ref(4, record.NormalLifetimeReportKind, 4)
		at.Creator = next
		f := frame(at)
		f.Record.Payload = p
		if err := d.checkAuthors(recovery.Scan{Stream: s, Floor: &floor, Frames: []recovery.Frame{frame(third), f}}); (err == nil) != tc.want {
			t.Errorf("%s: %v", name, err)
		}
	}
	// The report itself is the first frame above the floor.
	p := report
	p.Fragments, p.VerifiedThrough, p.Last = p.Fragments[:1], 2, &last
	at := ref(3, record.NormalLifetimeReportKind, 4)
	at.Creator = next
	f := frame(at)
	f.Record.Payload = p
	scan := recovery.Scan{Stream: s, Floor: &floor, Frames: []recovery.Frame{f}}
	if err := d.checkAuthors(scan); err != nil {
		t.Error(err)
	}
	other := floor
	other.Last.SHA256[0]++
	if scan.Floor = &other; d.checkAuthors(scan) == nil {
		t.Error("the frame at the floor is another one")
	}
}

// While C is away a pass can fail for want of its frames. Clients get NoSpace then if the view
// is full; once C is back they wait for the next pass again.
func TestReturnClearsWhatItExplains(t *testing.T) {
	p := &checkpointer{}
	p.passed(errInjected, p.returns)
	if p.failure() == nil {
		t.Fatal("a failure was not kept")
	}
	began := p.returns
	p.cameBack()
	if err := p.failure(); err != nil {
		t.Fatal(err)
	}
	if p.passed(errInjected, began); p.failure() != nil {
		t.Fatal("a pass from before the return counts")
	}
	if p.passed(errors.Join(errReturning, errInjected), p.returns); p.failure() != nil {
		t.Fatal("a pass that gave way counts")
	}
	if p.passed(errInjected, p.returns); p.failure() == nil {
		t.Fatal("a pass from after the return does not count")
	}
}
