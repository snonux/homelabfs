package storage

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsapi"
)

// flooredReopen commits three floored records over objects x (with sums)
// and b (empty, no sums), removes the payloads named by gone (as a killed
// run's Reclaim would), and reopens the store with Trim on. It returns
// the redo write of 10 bytes to gone[0] (built before the reopen).
func flooredReopen(t *testing.T, gone ...fsapi.ObjectID) (*fixture, *Store, Operation) {
	t.Helper()
	f := reuseOSFixture(t)
	f.config.Trim, f.store.config.Trim = true, true
	f.apply(f.create("a", fsapi.Regular, commitObject))
	f.apply(f.create("b", fsapi.Regular, objectID(21)))
	for k := uint64(1); k <= 3; k++ {
		commitAt(t, f, 10*k, 10*k+5, k+2) // two creates, then k writes
	}
	w := f.write(gone[0], 0, bytes.Repeat([]byte("B"), 10))
	if err := f.store.Abandon(); err != nil {
		t.Fatal(err)
	}
	for _, id := range gone {
		if err := os.Remove(filepath.Join(f.dataDir, objectPath(id), "payload")); err != nil {
			t.Fatal(err)
		}
	}
	s, rec, err := Reopen(t.Context(), f.data, f.journal, f.config, f.position())
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if MarkSequence(rec.Floor) == 0 {
		t.Fatal("kept record names no floor")
	}
	return f, s, w
}

// TestRecreateNeedsALaterReclaim (S6b commit 6, tightened rule 1a; plan
// section 4 C2, C3, D2, F2): with a floor set, a payload missing at a
// redo write is recreated empty only when its object has no sums, no
// Create of this pass precedes the write, and the plan reclaims the
// object after it. Every other missing payload fails closed and leaves
// the payload missing.
func TestRecreateNeedsALaterReclaim(t *testing.T) {
	x, b := commitObject, objectID(21)
	const at = 36
	cases := []struct {
		name   string
		id     fsapi.ObjectID
		object *PlanObject
		want   string // "" recreates
	}{
		{"reclaimed later", b, &PlanObject{Create: -1, Reclaim: at + 2}, ""},
		{"never reclaimed", b, &PlanObject{Create: -1, Reclaim: -1}, "no later Reclaim"},
		{"reclaimed earlier", b, &PlanObject{Create: -1, Reclaim: at - 1}, "no later Reclaim"},
		{"created by this pass", b, &PlanObject{Create: at - 1, Reclaim: at + 2}, "after this pass created it"},
		{"not in the plan", b, nil, "does not name it"},
		{"with sums", x, &PlanObject{Create: -1, Reclaim: at + 2}, "has sums"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f, s, w := flooredReopen(t, c.id)
			plan := RedoPlan{Frames: 3, End: RedoEnd{Sequence: at + 2}, Objects: map[fsapi.ObjectID]*PlanObject{}}
			if c.object != nil {
				plan.Objects[c.id] = c.object
			}
			reg, ctl := failpoint.NewForTesting()
			hit, err := ctl.Enable(failpoint.RecoverPayloadRecreated, failpoint.Rule{Action: failpoint.ReturnError, Nth: 1 << 40, Err: errors.New("unused")})
			if err != nil {
				t.Fatal(err)
			}
			s.config.Failpoints = reg
			if err = s.BeginRedo(t.Context(), plan); err != nil {
				t.Fatalf("begin redo: %v", err)
			}
			err = s.ApplyAt(t.Context(), w, journalMark(f, at, 5))
			_, statErr := os.Stat(filepath.Join(f.dataDir, objectPath(c.id), "payload"))
			if c.want == "" {
				if err != nil || statErr != nil || hit.Hits() != 1 {
					t.Fatalf("not recreated: %v, %v, %d hits of payload-recreated", err, statErr, hit.Hits())
				}
				return
			}
			if !errors.Is(err, ErrIntegrity) || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want a refusal %q", err, c.want)
			}
			if !errors.Is(statErr, os.ErrNotExist) || hit.Hits() != 0 {
				t.Fatalf("a refused write left a payload (%v) or hit payload-recreated (%d)", statErr, hit.Hits())
			}
		})
	}
}

// TestRecreateCutThenReopened (S6b commit 6, F2; plan section 4): a start
// cut at recover.payload-recreated leaves the bucket and an empty payload;
// pass 2 finds it present, with no sums (holes), redoes the write and
// commits P+1, which drops the bucket. A killed run cannot reach the
// point (TestCrashCoverage delegates it here): the service commits the
// record that covers a write before it reclaims the object, so no single
// suffix holds a Write and the Reclaim of its object (a probe of 30
// seeds, and a reap tail, found none; holding the commit stalls the reap).
func TestRecreateCutThenReopened(t *testing.T) {
	b := objectID(21)
	const at = 36
	plan := RedoPlan{Frames: 3, End: RedoEnd{Sequence: at + 2}, Objects: map[fsapi.ObjectID]*PlanObject{b: {Create: -1, Reclaim: at + 2}}}
	f, s, w := flooredReopen(t, b)
	reg, ctl := failpoint.NewForTesting()
	if _, err := ctl.Enable(failpoint.RecoverPayloadRecreated, failpoint.Rule{Action: failpoint.ReturnError, Err: errors.New("power cut")}); err != nil {
		t.Fatal(err)
	}
	s.config.Failpoints = reg
	if err := s.BeginRedo(t.Context(), plan); err != nil {
		t.Fatal(err)
	}
	if err := s.ApplyAt(t.Context(), w, journalMark(f, at, 5)); err == nil {
		t.Fatal("pass 1 was not cut at payload-recreated")
	}
	if err := s.Abandon(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(f.dataDir, objectPath(b), "payload"))
	if err != nil || info.Size() != 0 {
		t.Fatalf("after the cut: %v, %v", info, err)
	}
	s2, _, err := Reopen(t.Context(), f.data, f.journal, f.config, f.position())
	if err != nil {
		t.Fatalf("pass 2 reopen: %v", err)
	}
	defer func() { _ = s2.Close() }()
	if err = s2.BeginRedo(t.Context(), plan); err != nil {
		t.Fatalf("pass 2: %v", err)
	}
	if s2.rd.pass != 2 {
		t.Fatalf("pass counter %d, want 2", s2.rd.pass)
	}
	if err = s2.ApplyAt(t.Context(), w, journalMark(f, at, 5)); err != nil {
		t.Fatalf("pass 2 redo write: %v", err)
	}
	if err = s2.RecoverDone(t.Context()); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 16)
	n, err := s2.Read(t.Context(), b, got, 0)
	if err != nil && !errors.Is(err, io.EOF) || string(got[:n]) != "BBBBBBBBBB" {
		t.Fatalf("read %q, %v", got[:n], err)
	}
}
