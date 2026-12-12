package delivery

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// trimmedO is O's stream after O released 1..4 (anchor first 5): only frames
// 5..8 are durable anywhere, and baseO is O's retained base.
func trimmedO() ([]Frame, Base) {
	all := prefix(sO, lifeO, record.NormalOpen, record.NormalFragmentKind, record.NormalFragmentKind, record.NormalChoiceKind,
		record.NormalFragmentKind, record.NormalFragmentKind, record.NormalChoiceKind, record.NormalSourceReleaseKind)
	return all[4:], Base{Holder: lifeO, Stream: sO, First: 5, LastHash: ref(sO, 4, lifeO, record.NormalChoiceKind).SHA256}
}

func trimmedInput(cps ...Checkpoint) Input {
	frames, base := trimmedO()
	in := Input{Volume: volV, Replicas: []record.Launch{lifeR1, lifeR2}, Frames: frames, Bases: []Base{base}, Checkpoints: cps}
	for _, c := range cps {
		in.Frames = append(in.Frames, Frame{Ref: c.Frame, Bytes: 100})
	}
	return in
}

func TestTrimmedPrefixIsNeitherHoleNorConflict(t *testing.T) {
	// Without the base the released prefix reads as a hole (the pre-RC20 bug).
	noBase := trimmedInput()
	noBase.Bases = nil
	if d := Derive(noBase); len(d.Holes) == 0 || lagFor(t, d, lifeR1, sO).State != StateHole {
		t.Fatalf("control: without a base 1..4 must be a hole: %+v", d.Holes)
	}
	at4 := checkpoint(lifeR1, 1, sO, 4, ref(sO, 4, lifeO, record.NormalChoiceKind))
	at8 := checkpoint(lifeR2, 1, sO, 8, ref(sO, 8, lifeO, record.NormalSourceReleaseKind))
	d := Derive(trimmedInput(at4, at8))
	if len(d.Holes) != 0 || len(d.Conflicts) != 0 || len(d.Rejected) != 0 {
		t.Fatalf("trimmed prefix reported: holes %+v conflicts %+v rejected %+v", d.Holes, d.Conflicts, d.Rejected)
	}
	if l := lagFor(t, d, lifeR1, sO); l.State != StateBehind || l.Through != 4 || l.FramesBehind != 4 || l.FirstHole != 0 {
		t.Fatalf("checkpoint at first-1 must read BEHIND through 4: %+v", l)
	}
	if l := lagFor(t, d, lifeR2, sO); l.State != StateCurrent || l.Through != 8 {
		t.Fatalf("checkpoint at the tail must read CURRENT: %+v", l)
	}
	// No checkpoint at all is UNKNOWN, never HOLE.
	if l := lagFor(t, Derive(trimmedInput()), lifeR1, sO); l.State != StateUnknown || l.FirstHole != 0 {
		t.Fatalf("no checkpoint must read UNKNOWN: %+v", l)
	}
}

func TestCheckpointBelowBaseIsBehindNotConflict(t *testing.T) {
	// r1's checkpoint at 2 lies wholly in the released prefix: its Last cannot
	// be checked against a frame, so it is kept, unverified, as BEHIND.
	at2 := checkpoint(lifeR1, 1, sO, 2, ref(sO, 2, lifeO, record.NormalFragmentKind))
	d := Derive(trimmedInput(at2))
	if l := lagFor(t, d, lifeR1, sO); l.State != StateBehind || l.Through != 2 || l.FramesBehind != 6 || l.BytesBehind != 400 {
		t.Fatalf("checkpoint below the base: %+v (rejected %+v)", l, d.Rejected)
	}
	if o, ok := obligationFor(d, lifeR1, sO); !ok || o.From != 3 || o.Through != 8 {
		t.Fatalf("obligation %+v, want 3..8 (the owed set is unchanged by a release)", o)
	}
}

func TestBaseNegativeCases(t *testing.T) {
	// A checkpoint at first-1 whose Last differs from the anchor's hash is a
	// conflict, exactly as against a present frame.
	forged := ref(sO, 4, lifeO, record.NormalChoiceKind)
	forged.SHA256[9] = 0xEE
	if l := lagFor(t, Derive(trimmedInput(checkpoint(lifeR1, 1, sO, 4, forged))), lifeR1, sO); l.State != StateConflict {
		t.Fatalf("forged Last at first-1 must conflict: %+v", l)
	}
	// A mismatch above the base still conflicts.
	wrong := ref(sO, 6, lifeO, record.NormalChoiceKind)
	if l := lagFor(t, Derive(trimmedInput(checkpoint(lifeR1, 1, sO, 6, wrong))), lifeR1, sO); l.State != StateConflict {
		t.Fatalf("mismatch above the base must conflict: %+v", l)
	}
	// A gap above the base is still a hole.
	in := trimmedInput()
	in.Frames = slices.DeleteFunc(in.Frames, func(f Frame) bool { return f.Ref.Stream == sO && f.Ref.Sequence == 6 })
	d := Derive(in)
	if len(d.Holes) != 1 || d.Holes[0].From != 6 || d.Holes[0].Through != 6 {
		t.Fatalf("gap above the base must stay a hole: %+v", d.Holes)
	}
	// A checkpoint beyond every known frame is still rejected.
	ahead := checkpoint(lifeR1, 1, sO, 12, ref(sO, 12, lifeO, record.NormalChoiceKind))
	if d := Derive(trimmedInput(ahead)); len(d.Rejected) != 1 {
		t.Fatalf("checkpoint above the known tail must be rejected: %+v", d.Rejected)
	}
	// Malformed bases are rejected, and leave the gap a hole.
	for name, b := range map[string]Base{
		"other volume": {Holder: lifeO, Stream: stream(nodeO), First: 5},
		"first 1":      {Holder: lifeO, Stream: sO, First: 1},
	} {
		in := trimmedInput()
		if name == "other volume" {
			b.Stream.Volume = uid(0x77)
		}
		in.Bases = []Base{b}
		d := Derive(in)
		if len(d.Rejected) != 1 || len(d.Holes) == 0 {
			t.Fatalf("%s: rejected %+v holes %+v", name, d.Rejected, d.Holes)
		}
	}
}

func TestBaseIsTheHighestAnchorAndOrderIndependent(t *testing.T) {
	in := trimmedInput(checkpoint(lifeR1, 1, sO, 4, ref(sO, 4, lifeO, record.NormalChoiceKind)))
	// r2's copy released only 1..2: the higher anchor (O's) still governs.
	in.Bases = append(in.Bases, Base{Holder: lifeR2, Stream: sO, First: 3, LastHash: ref(sO, 2, lifeO, record.NormalFragmentKind).SHA256})
	want := Derive(in)
	slices.Reverse(in.Bases)
	if got := Derive(in); !slices.EqualFunc(got.Lag, want.Lag, func(a, b Lag) bool { return a.State == b.State && a.Through == b.Through }) {
		t.Fatal("base order changed the derivation")
	}
	if len(want.Holes) != 0 || lagFor(t, want, lifeR1, sO).State != StateBehind {
		t.Fatalf("two bases: holes %+v lag %+v", want.Holes, lagFor(t, want, lifeR1, sO))
	}
}

func TestSurveyDerivesUnavailable(t *testing.T) {
	at2 := checkpoint(lifeR1, 1, sO, 2, ref(sO, 2, lifeO, record.NormalFragmentKind))
	at4 := checkpoint(lifeR1, 1, sO, 4, ref(sO, 4, lifeO, record.NormalChoiceKind))
	creator := Holder{Launch: lifeO, Stream: sO, Anchor: 5, Through: 8, Reachable: true}
	for _, test := range []struct {
		name    string
		cp      Checkpoint
		holders []Holder
		state   State
		cause   Cause
	}{
		{"creator serves the need", at4, []Holder{creator}, StateBehind, 0},
		{"need below every anchor, creator surveyed", at2, []Holder{creator}, StateUnavailable, CauseReleased},
		{"only an unreachable copy holds the need", at2, []Holder{creator, {Launch: lifeR2, Stream: sO, Anchor: 1, Through: 6}}, StateUnavailable, CauseOffline},
		{"a reachable copy holds the need", at2, []Holder{creator, {Launch: lifeR2, Stream: sO, Anchor: 1, Through: 6, Reachable: true}}, StateBehind, 0},
		{"creator not surveyed", at2, []Holder{{Launch: lifeR2, Stream: sO, Anchor: 5, Through: 8, Reachable: true}}, StateUnavailable, CauseOffline},
		{"r's own copy never serves r", at2, []Holder{creator, {Launch: lifeR1, Stream: sO, Anchor: 1, Through: 8, Reachable: true}}, StateUnavailable, CauseReleased},
		{"creator unreachable", at4, []Holder{{Launch: lifeO, Stream: sO, Anchor: 5, Through: 8}}, StateUnavailable, CauseOffline},
		{"no holder reported", at4, []Holder{}, StateUnavailable, CauseOffline},
	} {
		t.Run(test.name, func(t *testing.T) {
			in := trimmedInput(test.cp)
			in.Survey = &Survey{Holders: test.holders}
			l := lagFor(t, Derive(in), lifeR1, sO)
			if l.State != test.state || (test.cause != 0) != slices.Contains(l.Causes, test.cause) {
				t.Fatalf("lag %+v, want %v cause %v", l, test.state, test.cause)
			}
			if test.cause == 0 && len(l.Causes) != 0 {
				t.Fatalf("unexpected causes %v", l.Causes)
			}
		})
	}
}

func TestSurveyLeavesOtherStatesAndNilSurveyAlone(t *testing.T) {
	at8 := checkpoint(lifeR2, 1, sO, 8, ref(sO, 8, lifeO, record.NormalSourceReleaseKind))
	in := trimmedInput(at8)
	in.Survey = &Survey{} // nobody can serve anything
	d := Derive(in)
	if l := lagFor(t, d, lifeR2, sO); l.State != StateCurrent {
		t.Fatalf("survey changed CURRENT: %+v", l)
	}
	if l := lagFor(t, d, lifeR1, sO); l.State != StateUnknown {
		t.Fatalf("survey changed UNKNOWN: %+v", l)
	}
	in.Survey = nil
	in.Checkpoints = []Checkpoint{checkpoint(lifeR1, 1, sO, 2, ref(sO, 2, lifeO, record.NormalFragmentKind))}
	in.Frames = append(in.Frames, Frame{Ref: in.Checkpoints[0].Frame, Bytes: 100})
	if l := lagFor(t, Derive(in), lifeR1, sO); l.State != StateBehind {
		t.Fatalf("no survey must not derive UNAVAILABLE: %+v", l)
	}
}

// Two bases at one First with different hashes cannot both be right: the
// checkpoint at First-1 is kept unverified (BEHIND), in either input order.
func TestTiedBasesWithDifferentHashesAreUnverified(t *testing.T) {
	good := ref(sO, 4, lifeO, record.NormalChoiceKind)
	other := good
	other.SHA256[9] = 0xEE
	for _, last := range []record.NormalRef{good, other} {
		in := trimmedInput(checkpoint(lifeR1, 1, sO, 4, last))
		in.Bases = append(in.Bases, Base{Holder: lifeR2, Stream: sO, First: 5, LastHash: other.SHA256})
		for range 2 {
			if l := lagFor(t, Derive(in), lifeR1, sO); l.State != StateBehind || l.Through != 4 {
				t.Fatalf("tied bases: %+v", l)
			}
			slices.Reverse(in.Bases)
		}
	}
}

// If every retained frame above the base is a receiver checkpoint, the owed
// tail is at least First-1: the released prefix was owed, so no replica reads
// CURRENT without a checkpoint that reaches it and matches the anchor hash.
func TestOwedTailNeverBelowBase(t *testing.T) {
	var frames []Frame
	for n := uint64(5); n <= 8; n++ {
		frames = append(frames, frame(sO, n, lifeO, record.NormalFrontierKind))
	}
	h4 := ref(sO, 4, lifeO, record.NormalChoiceKind)
	in := Input{Volume: volV, Replicas: []record.Launch{lifeR1, lifeR2, lifeR3}, Frames: frames,
		Bases: []Base{{Holder: lifeO, Stream: sO, First: 5, LastHash: h4.SHA256}}}
	at4 := checkpoint(lifeR1, 1, sO, 4, h4)
	at2 := checkpoint(lifeR2, 1, sO, 2, ref(sO, 2, lifeO, record.NormalFragmentKind))
	in.Checkpoints = []Checkpoint{at4, at2}
	in.Frames = append(in.Frames, Frame{Ref: at4.Frame, Bytes: 100}, Frame{Ref: at2.Frame, Bytes: 100})
	d := Derive(in)
	for r, want := range map[record.Launch]State{lifeR1: StateCurrent, lifeR2: StateBehind, lifeR3: StateUnknown} {
		if l := lagFor(t, d, r, sO); l.State != want || l.OwedTail != 4 {
			t.Fatalf("replica %x: %+v, want %v with owed tail 4", r.Node[0], l, want)
		}
	}
}
