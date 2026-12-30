package recovery_test

import (
	"errors"
	"reflect"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
)

// Task 9d5: a history and a scan that start at a floor (Takeover part 20).

// basedAt is a world with three writes, the last one stopped after last, and A's history from
// the second on. A no longer has a frame of the first.
func basedAt(t *testing.T, last phase) (*world, recovery.SerialHistory, [3]*claim) {
	t.Helper()
	w := newWorld(t)
	var c [3]*claim
	for i := range c {
		c[i] = w.newClaim(byte(0x31+i), false)
		if err := w.runTo(c[i], []phase{phaseReplied, phaseReplied, last}[i]); err != nil {
			t.Fatal(err)
		}
	}
	w.crash()
	own, through := c[1].grantRef.Sequence-1, c[1].fragment.Sequence-1
	b := recovery.HistoryBase{Own: own, Floor: record.ReportFloor{Slot: 2, Through: through}}
	var sums []record.Hash
	for _, f := range w.oFrames()[:through] {
		sums, b.Floor.Last = append(sums, f.Ref.SHA256), f.Ref
	}
	b.Floor.Prefix = recovery.PrefixDigest(sums)
	h := serialHistory(w)
	h.Frames, h.Base = h.Frames[own:], &b
	w.floor = &b.Floor
	return w, h, c
}

// Above the base A decides as it does with the whole history.
func TestHistoryAboveABase(t *testing.T) {
	for last := phaseGrant; last <= phaseReplied; last++ {
		t.Run(last.String(), func(t *testing.T) {
			w, h, c := basedAt(t, last)
			got := h.Reconcile(w.submission())
			w.floor = nil
			whole := serialHistory(w)
			want := whole.Reconcile(w.submission())
			if got.Hold != want.Hold || got.Reason != want.Reason || got.Seal.IssuedThrough != want.Seal.IssuedThrough || !reflect.DeepEqual(got.Seal.Unresolved, want.Seal.Unresolved) {
				t.Fatalf("got %v %q %+v, want %v %q %+v", got.Hold, got.Reason, got.Seal, want.Hold, want.Reason, want.Seal)
			}
			delete(want.Verdicts, c[0].grantRef)
			if len(got.Verdicts) != len(want.Verdicts) || last > phaseGrant && len(got.Verdicts) != 2 || !reflect.DeepEqual(got.Verdicts[c[1].grantRef], want.Verdicts[c[1].grantRef]) || !reflect.DeepEqual(got.Verdicts[c[2].grantRef], want.Verdicts[c[2].grantRef]) {
				t.Fatalf("got %v, want %v", got.Verdicts, want.Verdicts)
			}
		})
	}
}

// A base that does not fit A's frames or C's report proves nothing.
func TestHistoryAtAWrongBase(t *testing.T) {
	for name, change := range map[string]func(w *world, h *recovery.SerialHistory){
		"no base":                func(_ *world, h *recovery.SerialHistory) { h.Base = nil },
		"one frame more":         func(w *world, h *recovery.SerialHistory) { h.Frames = serialHistory(w).Frames[h.Base.Own-1:] },
		"one frame less":         func(_ *world, h *recovery.SerialHistory) { h.Frames = h.Frames[1:] },
		"nothing":                func(_ *world, h *recovery.SerialHistory) { h.Frames, h.Frontiers.Next = nil, h.Base.Own+1 },
		"another place at A":     func(_ *world, h *recovery.SerialHistory) { h.Base.Own-- },
		"another slot":           func(_ *world, h *recovery.SerialHistory) { h.Base.Floor.Slot++ },
		"a report from the base": func(w *world, _ *recovery.SerialHistory) { w.floor = nil },
		"a partner":              func(_ *world, h *recovery.SerialHistory) { h.Partner = []recovery.Frame{} },
		"another digest": func(w *world, h *recovery.SerialHistory) {
			own := h.Base.Floor
			own.Prefix[0]++
			h.Base = &recovery.HistoryBase{Own: h.Base.Own, Floor: own}
		},
	} {
		t.Run(name, func(t *testing.T) {
			w, h, _ := basedAt(t, phasePublished)
			if got := h.Reconcile(w.submission()); got.Hold != recovery.Running {
				t.Fatalf("the right base: %v %q", got.Hold, got.Reason)
			}
			floor := h.Base.Floor
			w.floor = &floor
			change(w, &h)
			if got := h.Reconcile(w.submission()); got.Hold == recovery.Running || got.Seal.State != 0 || len(got.Verdicts) != 0 {
				t.Fatal("released with a wrong base")
			}
		})
	}
}

// C reads every frame up to the floor and holds it to A's digest. Its disk must go on behind it.
func TestScanAboveAFloor(t *testing.T) {
	w, h, c := basedAt(t, phaseReplied)
	all := w.oFrames()
	scan := func(f record.ReportFloor) (recovery.Scan, error) {
		return recovery.ScanStreamAbove(w.ctx, w.disk, w.stream, segment.OriginLimits{}, &f)
	}
	right := h.Base.Floor
	s, err := scan(right)
	if err != nil || len(s.Frames) != len(all)-int(right.Through) || s.Frames[0].Ref != *c[1].fragment || uint64(len(s.Below)) != right.Through {
		t.Fatalf("%d frames, %v", len(s.Frames), err)
	}
	whole, err := recovery.ScanStream(w.ctx, w.disk, w.stream, segment.OriginLimits{})
	if err != nil || s.Prefix() != whole.Prefix() {
		t.Fatalf("the prefix of all frames is another one: %v", err)
	}
	for name, change := range map[string]func(f *record.ReportFloor){
		"digest":            func(f *record.ReportFloor) { f.Prefix[3] ^= 1 },
		"last frame":        func(f *record.ReportFloor) { f.Last = all[f.Through-2].Ref },
		"place":             func(f *record.ReportFloor) { f.Through-- },
		"nothing behind it": func(f *record.ReportFloor) { f.Through = uint64(len(all)) },
		"behind the end":    func(f *record.ReportFloor) { f.Through = uint64(len(all)) + 1 },
	} {
		f := right
		change(&f)
		if _, err := scan(f); !errors.Is(err, recovery.ErrBelowFloor) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
