package barrier

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/retention"
	"git.buetow.org/homelabfs/internal/snapshot"
)

func TestBarrierCapturesAndReleases(t *testing.T) {
	w := newWorld(t, 1)
	set := id(0x51)
	if s := w.start(set); s.Phase != "REQUESTED" || s.Step != "B0" || s.Pinned {
		t.Fatalf("after request %+v", s)
	}
	s, err := w.m.Advance(w.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if s.Phase != "HELD" || s.Step != "B4" || !s.Pinned || len(s.Waiting) != 9 || s.DeadlineRemainingMS == nil || *s.DeadlineRemainingMS != 60000 {
		t.Fatalf("after advance %+v", s)
	}
	if !w.gate.closed || w.capture.calls != 1 || snapshotPins(w.pins.Pins()) != 2 {
		t.Fatalf("gate %v captures %d pins %+v", w.gate.closed, w.capture.calls, w.pins.Pins())
	}
	s, err = w.ackAll(set)
	if err != nil {
		t.Fatal(err)
	}
	if s.Phase != "RELEASED" || s.Step != "B5" || s.Outcome == nil || *s.Outcome != "CAPTURED" || !s.Pinned || len(s.Waiting) != 0 {
		t.Fatalf("after acks %+v", s)
	}
	if w.gate.closed || w.gate.opens != 1 {
		t.Fatal("release did not reopen admission")
	}
	if got := phases(w.records(set)); got != "REQUESTED,CUT,RELEASED" {
		t.Fatalf("records %s", got)
	}
	rel := w.records(set)[2]
	if len(rel.Acks) != 9 {
		t.Fatalf("RELEASED names %d acks", len(rel.Acks))
	}
	// Release keeps the SNAPSHOT pins: only a kind 26 drops them.
	if snapshotPins(w.pins.Pins()) != 2 {
		t.Fatal("RELEASED dropped the SNAPSHOT pins")
	}
	// The pins follow the CUT floors.
	for _, p := range w.pins.Pins() {
		if p.ID != snapshot.PinID(set) || p.From == 0 {
			t.Fatalf("pin %+v", p)
		}
	}
}

func TestLostReplyAndSetReuse(t *testing.T) {
	w := newWorld(t, 1)
	set := id(0x51)
	allow := encodeAllowlist(t, allowlist())
	req := encodeRequest(t, request(t, set, allow))
	if _, err := w.m.Request(w.ctx, req, allow); err != nil {
		t.Fatal(err)
	}
	n := len(w.m.log.Entries())
	s, err := w.m.Request(w.ctx, req, allow)
	if err != nil || s.Phase != "REQUESTED" || len(w.m.log.Entries()) != n {
		t.Fatalf("repeat: %+v %v, entries %d", s, err, len(w.m.log.Entries()))
	}
	other := request(t, set, allow)
	other.Deadlines.HoldMS = 50000
	if _, err := w.m.Request(w.ctx, encodeRequest(t, other), allow); refusal(err) != RefuseSetReused {
		t.Fatalf("a different digest for the same set: %v", err)
	}
	if _, err := w.m.Abort(w.ctx, set, snapshot.ReasonOperator); err != nil {
		t.Fatal(err)
	}
	if _, err := w.m.Request(w.ctx, encodeRequest(t, other), allow); refusal(err) != RefuseSetReused {
		t.Fatalf("set reuse after the barrier ended: %v", err)
	}
	if s, err := w.m.Request(w.ctx, req, allow); err != nil || s.Phase != "ABORTED" {
		t.Fatalf("a repeat after the end reports the state: %+v %v", s, err)
	}
}

type requestCase struct {
	want   string
	mutate func(*world, *admin.SnapshotBarrierRequest, *admin.SnapshotAllowlist)
}

func requestRefusalCases() map[string]requestCase {
	return map[string]requestCase{
		"authority": {RefuseAuthorityChanged, func(_ *world, r *admin.SnapshotBarrierRequest, _ *admin.SnapshotAllowlist) {
			r.ExpectedAuthoritySHA256 = hex64("bb")
		}},
		"gate cap": {RefuseDeadlineCap, func(_ *world, r *admin.SnapshotBarrierRequest, _ *admin.SnapshotAllowlist) {
			r.Deadlines.GateMS = 30001
		}},
		"hold cap": {RefuseDeadlineCap, func(_ *world, r *admin.SnapshotBarrierRequest, _ *admin.SnapshotAllowlist) {
			r.Deadlines.HoldMS = 120001
		}},
		"pause cap": {RefuseDeadlineCap, func(_ *world, r *admin.SnapshotBarrierRequest, _ *admin.SnapshotAllowlist) {
			r.Deadlines = admin.SnapshotDeadlines{GateMS: 30000, CutMS: 30000, HoldMS: 120001}
		}},
		"closure": {RefuseAllowlist, func(_ *world, r *admin.SnapshotBarrierRequest, _ *admin.SnapshotAllowlist) {
			r.Closure = id(0xc9).String()
		}},
		"plan": {RefuseAllowlist, func(_ *world, r *admin.SnapshotBarrierRequest, _ *admin.SnapshotAllowlist) {
			r.PlanSHA256 = hex64("04")
		}},
		"allowlist digest": {RefuseAllowlist, func(_ *world, r *admin.SnapshotBarrierRequest, _ *admin.SnapshotAllowlist) {
			r.AllowlistSHA256 = hex64("05")
		}},
		"missing entry": {RefuseAllowlist, func(_ *world, _ *admin.SnapshotBarrierRequest, a *admin.SnapshotAllowlist) { a.Entries = a.Entries[1:] }},
		"foreign cluster": {RefuseAllowlist, func(_ *world, _ *admin.SnapshotBarrierRequest, a *admin.SnapshotAllowlist) {
			a.Cluster = id(0xc8).String()
		}},
		"conflict": {RefuseConflict, func(w *world, _ *admin.SnapshotBarrierRequest, _ *admin.SnapshotAllowlist) {
			w.m.cfg.Conflict = func() error { return errors.New("trim lease") }
		}},
		"not sequencer": {RefuseNotSequencer, func(w *world, _ *admin.SnapshotBarrierRequest, _ *admin.SnapshotAllowlist) {
			w.m.cfg.Authority.Sequencer = launch(nodeB)
		}},
	}
}

func TestRequestRefusals(t *testing.T) {
	allow := allowlist()
	for name, tc := range requestRefusalCases() {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, 1)
			a := allow
			a.Entries = append([]admin.SnapshotAllowlistEntry(nil), allow.Entries...)
			r := request(t, id(0x51), encodeAllowlist(t, a))
			tc.mutate(w, &r, &a)
			raw := encodeAllowlist(t, a)
			if name != "allowlist digest" {
				r.AllowlistSHA256 = sha(raw)
			}
			_, err := w.m.Request(w.ctx, encodeRequest(t, r), raw)
			if refusal(err) != tc.want {
				t.Fatalf("refusal %q (%v), want %q", refusal(err), err, tc.want)
			}
			if len(w.m.log.Entries()) != 0 {
				t.Fatal("a refused request wrote a record")
			}
		})
	}
}

func TestBusyAndRetentionLimit(t *testing.T) {
	w := newWorld(t, 1)
	w.start(id(0x51))
	allow := encodeAllowlist(t, allowlist())
	if _, err := w.m.Request(w.ctx, encodeRequest(t, request(t, id(0x52), allow)), allow); refusal(err) != RefuseBusy {
		t.Fatalf("second barrier: %v", err)
	}
	for _, set := range []record.UUID{id(0x51), id(0x52)} {
		if set != id(0x51) {
			w.start(set)
		}
		if _, err := w.m.Advance(w.ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := w.ackAll(set); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.m.Request(w.ctx, encodeRequest(t, request(t, id(0x53), allow)), allow); refusal(err) != RefuseRetentionLimit {
		t.Fatalf("third pinned set: %v", err)
	}
}

// N4 of the second ab5 review: the refusal names the sets and the way out, or
// that there is none: a replaced set waits for a RETIRE, which this node
// refuses without a survey.
func TestRetentionLimitNamesTheWayOut(t *testing.T) {
	w := newWorld(t, 1)
	sets := []record.UUID{id(0x51), id(0x52)}
	for _, set := range sets {
		w.captured(set)
	}
	w.releasable()
	third := func(want ...string) {
		t.Helper()
		allow := encodeAllowlist(t, allowlist())
		_, err := w.m.Request(w.ctx, encodeRequest(t, request(t, id(0x53), allow)), allow)
		if refusal(err) != RefuseRetentionLimit {
			t.Fatal(err)
		}
		for _, part := range want {
			if !strings.Contains(err.Error(), part) {
				t.Errorf("the refusal does not say %q: %v", part, err)
			}
		}
	}
	third(sets[0].String()+" needs a DISCARD", sets[1].String()+" needs a DISCARD", "a REPLACE keeps a set pinned")
	if _, err := w.m.BackupRelease(w.ctx, replaceInput(t, sets[0], w.manifest(sets[0]), nil)); err != nil {
		t.Fatal(err)
	}
	third(sets[0].String()+" needs a RETIRE", sets[1].String()+" needs a DISCARD")
	w.m.cfg.Referenced = nil
	third(sets[0].String() + " needs a RETIRE, which this node refuses")
}

func TestHoldTimeoutNeverReleases(t *testing.T) {
	w := newWorld(t, 1)
	set := id(0x51)
	w.start(set)
	if _, err := w.m.Advance(w.ctx); err != nil {
		t.Fatal(err)
	}
	es := allowlist().Entries
	for _, e := range es[:len(es)-1] { // one hold-ack is missing
		if _, err := w.m.HoldAck(w.ctx, ack(t, set, e)); err != nil {
			t.Fatal(err)
		}
	}
	w.now += 60000 * time.Millisecond
	if s, err := w.m.Advance(w.ctx); err != nil || s.Phase != "HELD" {
		t.Fatalf("at the deadline itself the barrier still holds: %+v %v", s, err)
	}
	w.now += time.Millisecond
	s, err := w.m.Advance(w.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if s.Phase != "ABORTED" || s.AbortReason == nil || *s.AbortReason != "hold-timeout" || s.Outcome == nil || *s.Outcome != "INCOMPLETE" || !s.Pinned {
		t.Fatalf("after the hold deadline %+v", s)
	}
	if snapshotPins(w.pins.Pins()) != 2 || w.gate.closed {
		t.Fatal("a timeout dropped the pins or kept the gate")
	}
	if got := phases(w.records(set)); got != "REQUESTED,CUT,ABORTED(hold-timeout)" {
		t.Fatalf("records %s", got)
	}
	if _, err := w.m.HoldAck(w.ctx, ack(t, set, es[len(es)-1])); refusal(err) != RefuseAborted {
		t.Fatalf("a late hold-ack: %v", err)
	}
	if got := phases(w.records(set)); got != "REQUESTED,CUT,ABORTED(hold-timeout)" {
		t.Fatalf("a late hold-ack changed the records: %s", got)
	}
}

func TestLateAckAfterTheDeadlineAborts(t *testing.T) {
	w := newWorld(t, 1)
	set := id(0x51)
	w.start(set)
	_, _ = w.m.Advance(w.ctx)
	w.now += 60001 * time.Millisecond
	if _, err := w.ackAll(set); refusal(err) != RefuseAborted {
		t.Fatalf("hold-acks after the deadline: %v", err)
	}
	if got := phases(w.records(set)); got != "REQUESTED,CUT,ABORTED(hold-timeout)" {
		t.Fatalf("records %s", got)
	}
}

func TestAckBeforeHeldChangesNothing(t *testing.T) {
	es := allowlist().Entries
	set := id(0x51)
	w := newWorld(t, 1)
	w.start(set)
	if _, err := w.m.HoldAck(w.ctx, ack(t, set, es[0])); refusal(err) != RefuseNotHeld {
		t.Fatalf("got %v", err)
	}
	if got := phases(w.records(set)); got != "REQUESTED" {
		t.Fatalf("records %s", got)
	}
}

func TestAckRepeatIsIdempotent(t *testing.T) {
	es := allowlist().Entries
	set := id(0x51)
	w := newWorld(t, 1)
	w.start(set)
	_, _ = w.m.Advance(w.ctx)
	a := ack(t, set, es[0])
	if _, err := w.m.HoldAck(w.ctx, a); err != nil {
		t.Fatal(err)
	}
	n := len(w.m.log.Entries())
	if s, err := w.m.HoldAck(w.ctx, a); err != nil || s.Phase != "HELD" || len(w.m.log.Entries()) != n {
		t.Fatalf("repeat: %+v %v", s, err)
	}
}

func ackRefusalCases() map[string]func(*admin.SnapshotHoldAckDoc) {
	return map[string]func(*admin.SnapshotHoldAckDoc){
		"guid":   func(d *admin.SnapshotHoldAckDoc) { d.DatasetGUID = "999" },
		"holder": func(d *admin.SnapshotHoldAckDoc) { d.Holder = "someone" },
		"tag": func(d *admin.SnapshotHoldAckDoc) {
			d.HoldTag = "hfs_canary_8_x"
			d.Snapshot = d.Dataset + "@" + d.HoldTag
		},
		"unknown entry": func(d *admin.SnapshotHoldAckDoc) {
			d.Dataset = "hfsdata0/data/hfs-run-7/v9"
			d.Snapshot = d.Dataset + "@" + d.HoldTag
		},
		"children": func(d *admin.SnapshotHoldAckDoc) {
			d.Children = []admin.SnapshotAckChild{{Dataset: "x", DatasetGUID: "1", SnapshotGUID: "2"}}
		},
		"second differs": func(d *admin.SnapshotHoldAckDoc) {
			d.SnapshotGUID = "77"
		},
	}
}

func TestAckRefusalsAbortAndKeepPins(t *testing.T) {
	es := allowlist().Entries
	set := id(0x51)
	for name, mutate := range ackRefusalCases() {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, 1)
			w.start(set)
			_, _ = w.m.Advance(w.ctx)
			if name == "second differs" {
				if _, err := w.m.HoldAck(w.ctx, ack(t, set, es[0])); err != nil {
					t.Fatal(err)
				}
			}
			d, err := admin.DecodeSnapshotHoldAck(ack(t, set, es[0]))
			if err != nil {
				t.Fatal(err)
			}
			mutate(&d)
			raw, err := admin.EncodeSnapshotHoldAck(d)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.m.HoldAck(w.ctx, raw); refusal(err) != RefuseAckRefused {
				t.Fatalf("got %v", err)
			}
			if got := phases(w.records(set)); got != "REQUESTED,CUT,ABORTED(ack-refused)" {
				t.Fatalf("records %s", got)
			}
			if snapshotPins(w.pins.Pins()) != 2 || w.gate.closed {
				t.Fatal("an ack refusal dropped the pins or kept the gate")
			}
		})
	}
}

func TestGateTimeout(t *testing.T) {
	w := newWorld(t, 1)
	w.gate.failClose = errors.New("draining")
	set := id(0x51)
	w.start(set)
	if _, err := w.m.Advance(w.ctx); err == nil {
		t.Fatal("an undrained gate advanced")
	}
	w.now += 15001 * time.Millisecond
	s, err := w.m.Advance(w.ctx)
	if err != nil || s.Phase != "ABORTED" || s.Pinned {
		t.Fatalf("%+v %v", s, err)
	}
	if got := phases(w.records(set)); got != "REQUESTED,ABORTED(gate-timeout)" || w.capture.calls != 0 {
		t.Fatalf("records %s captures %d", got, w.capture.calls)
	}
}

// A gate that stopped admission but never drained returns an error from
// Close; the gate-timeout abort must still reopen it (W10).
func TestGateTimeoutReopensAPartlyClosedGate(t *testing.T) {
	w := newWorld(t, 1)
	w.gate.failClose, w.gate.closed = errors.New("still draining"), true
	set := id(0x51)
	w.start(set)
	if _, err := w.m.Advance(w.ctx); err == nil {
		t.Fatal("an undrained gate advanced")
	}
	w.now += 15001 * time.Millisecond
	s, err := w.m.Advance(w.ctx)
	if err != nil || s.Phase != "ABORTED" {
		t.Fatalf("%+v %v", s, err)
	}
	if w.gate.closed || w.gate.opens != 1 {
		t.Fatalf("admission stays closed after gate-timeout: closed %v opens %d", w.gate.closed, w.gate.opens)
	}
}

func TestCutTimeouts(t *testing.T) {
	t.Run("cut", func(t *testing.T) {
		w := newWorld(t, 1)
		w.capture.delay = 15001 * time.Millisecond
		set := id(0x51)
		w.start(set)
		s, err := w.m.Advance(w.ctx)
		if err != nil || s.Phase != "ABORTED" || s.Pinned || len(w.pins.Pins()) != 0 {
			t.Fatalf("%+v %v pins %+v", s, err, w.pins.Pins())
		}
		if got := phases(w.records(set)); got != "REQUESTED,ABORTED(cut-timeout)" || w.gate.closed {
			t.Fatalf("records %s gate %v", got, w.gate.closed)
		}
	})
	t.Run("capture error retries under the cut deadline", func(t *testing.T) {
		w := newWorld(t, 1)
		w.capture.err = errors.New("view not durable")
		set := id(0x51)
		w.start(set)
		if _, err := w.m.Advance(w.ctx); err == nil {
			t.Fatal("a failed capture advanced")
		}
		w.now += 15001 * time.Millisecond
		if s, err := w.m.Advance(w.ctx); err != nil || s.Phase != "ABORTED" {
			t.Fatalf("%+v %v", s, err)
		}
		if got := phases(w.records(set)); got != "REQUESTED,ABORTED(cut-timeout)" {
			t.Fatalf("records %s", got)
		}
	})
}

func TestCaptureUnderAnotherAuthorityIsNotRecorded(t *testing.T) {
	w := newWorld(t, 1)
	w.m.cfg.Capture = captureFunc(func() (Capture, error) { c := captureResult(); c.Authority = hash(0x99); return c, nil })
	w.start(id(0x51))
	if _, err := w.m.Advance(w.ctx); err == nil {
		t.Fatal("a capture under another authority was recorded")
	}
	if got := phases(w.records(id(0x51))); got != "REQUESTED" {
		t.Fatalf("records %s", got)
	}
}

func TestOperatorAbort(t *testing.T) {
	w := newWorld(t, 1)
	set := id(0x51)
	w.start(set)
	_, _ = w.m.Advance(w.ctx)
	s, err := w.m.Abort(w.ctx, set, snapshot.ReasonOperator)
	if err != nil || s.Phase != "ABORTED" || !s.Pinned || w.gate.closed {
		t.Fatalf("%+v %v", s, err)
	}
	// After the end, release only reports the state.
	n := len(w.m.log.Entries())
	if s, err := w.m.Abort(w.ctx, set, snapshot.ReasonOperator); err != nil || s.Phase != "ABORTED" || len(w.m.log.Entries()) != n {
		t.Fatalf("second abort: %+v %v", s, err)
	}
	if _, err := w.m.Abort(w.ctx, set, snapshot.ReasonRestart); err == nil {
		t.Fatal("an operator call may not claim the restart reason")
	}
}

func TestPinRuleAppliesAcrossRestart(t *testing.T) {
	for _, mode := range []snapshot.Mode{snapshot.ModeReplace, snapshot.ModeDiscard} {
		w := newWorld(t, 1)
		set := id(0x51)
		w.start(set)
		_, _ = w.m.Advance(w.ctx)
		if _, err := w.ackAll(set); err != nil {
			t.Fatal(err)
		}
		es := w.m.log.Entries()
		terminal := es[len(es)-1].Ref
		floors := captureResult().Floors
		r := snapshot.BackupRelease{Closure: id(0xc2), Set: set, Mode: mode, Barrier: terminal, Released: floors}
		if mode == snapshot.ModeReplace {
			r.SetDigest, r.Inventory, r.Installed = ptr(hash(0x5d)), &snapshot.InventoryRef{Sequence: 1, Digest: hash(1)}, floors
		} else {
			r.Approval = ptr(hash(0xab))
		}
		body, err := snapshot.EncodeRelease(r)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.m.log.Append(w.ctx, launch(nodeA), snapshot.ReleaseKind, body); err != nil {
			t.Fatal(err)
		}
		w.restart()
		ps := w.pins.Pins()
		backup := 0
		for _, p := range ps {
			if p.Category == retention.CategoryBackup {
				backup++
			}
		}
		if snapshotPins(ps) != 0 || (mode == snapshot.ModeReplace) != (backup == 2) {
			t.Fatalf("mode %d: pins %+v", mode, ps)
		}
		// A released set no longer counts toward the retention limit when
		// DISCARD dropped its pins.
		if mode == snapshot.ModeDiscard && len(w.m.pinnedSets()) != 0 {
			t.Fatal("a discarded set still counts as pinned")
		}
	}
}

func TestOpenRefusesABrokenChain(t *testing.T) {
	w := newWorld(t, 1)
	set := id(0x51)
	w.start(set)
	// An end with other request values than its REQUESTED is not a valid chain.
	first := w.m.log.Entries()[0]
	b, _ := snapshot.DecodeBarrier(first.Body)
	b.Request, b.Previous = hash(0x42), &first.Ref
	b.Phase, b.Reason = snapshot.PhaseAborted, snapshot.ReasonOperator
	body, _ := snapshot.EncodeBarrier(b)
	if _, err := w.m.log.Append(w.ctx, launch(nodeA), snapshot.BarrierKind, body); err != nil {
		t.Fatal(err)
	}
	w.sim.Crash()
	l, err := OpenLog(w.ctx, w.sim, "barrier.log", stream(nodeA))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Open(w.ctx, l, w.config()); err == nil {
		t.Fatal("an end with changed request values was replayed")
	}
}

func TestStatusEncodes(t *testing.T) {
	w := newWorld(t, 1)
	set := id(0x51)
	w.start(set)
	_, _ = w.m.Advance(w.ctx)
	s, err := w.m.Status(set)
	if err != nil {
		t.Fatal(err)
	}
	b, err := admin.EncodeSnapshotBarrierStatus(s)
	if err != nil || !bytes.Contains(b, []byte(`"phase":"HELD"`)) {
		t.Fatalf("%s %v", b, err)
	}
	if _, err := w.m.Status(id(0x99)); refusal(err) != RefuseUnknownSet {
		t.Fatalf("unknown set: %v", err)
	}
}

type captureFunc func() (Capture, error)

func (f captureFunc) Capture(context.Context, record.UUID) (Capture, error) { return f() }

func ptr[T any](v T) *T { return &v }

func hex64(b string) string {
	out := ""
	for i := 0; i < 32; i++ {
		out += b
	}
	return out
}

func sha(b []byte) string {
	d := sha256.Sum256(b)
	return hex.EncodeToString(d[:])
}
