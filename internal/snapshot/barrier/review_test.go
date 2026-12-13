package barrier

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/snapshot"
)

// Review round 1, BLOCKING: a failing Gate.Open after RELEASED or ABORTED
// must not leave admission closed with nothing retrying it.
func TestGateOpenFailureAfterReleaseIsRetried(t *testing.T) {
	w := newWorld(t, 1)
	set := id(0x51)
	w.start(set)
	if _, err := w.m.Advance(w.ctx); err != nil {
		t.Fatal(err)
	}
	w.gate.failOpens = 1
	s, err := w.ackAll(set)
	if err != nil {
		t.Fatalf("the last hold-ack of a released barrier returned %v", err)
	}
	if s.Phase != "RELEASED" || !w.gate.closed || !w.m.ReopenPending() {
		t.Fatalf("status %+v gate closed %v pending %v", s, w.gate.closed, w.m.ReopenPending())
	}
	if _, err := w.m.Advance(w.ctx); refusal(err) != RefuseNoBarrier {
		t.Fatalf("advance after the retry: %v", err)
	}
	if w.gate.closed || w.m.ReopenPending() {
		t.Fatal("Advance did not retry the reopen")
	}
}

func TestGateOpenFailureAfterAbortIsRetried(t *testing.T) {
	for _, retry := range []string{"advance", "abort", "request"} {
		t.Run(retry, func(t *testing.T) {
			w := newWorld(t, 1)
			set := id(0x51)
			w.start(set)
			_, _ = w.m.Advance(w.ctx)
			w.gate.failOpens = 2
			w.now += 60001 * 1e6
			s, err := w.m.Advance(w.ctx)
			if err != nil || s.Phase != "ABORTED" || !w.gate.closed || !w.m.ReopenPending() {
				t.Fatalf("hold timeout: %+v %v closed %v", s, err, w.gate.closed)
			}
			// The second Open also fails: the retry reports it and stays pending.
			if _, err := w.m.Advance(w.ctx); err == nil || refusal(err) == RefuseNoBarrier || !w.m.ReopenPending() {
				t.Fatalf("a failed retry: %v pending %v", err, w.m.ReopenPending())
			}
			switch retry {
			case "advance":
				_, err = w.m.Advance(w.ctx)
				if refusal(err) != RefuseNoBarrier {
					t.Fatalf("advance: %v", err)
				}
			case "abort":
				if _, err := w.m.Abort(w.ctx, set, snapshot.ReasonOperator); err != nil {
					t.Fatal(err)
				}
			case "request":
				w.start(id(0x52))
			}
			if w.gate.closed || w.m.ReopenPending() {
				t.Fatalf("%s did not reopen admission", retry)
			}
		})
	}
}

// NON-BLOCKING: the pinner error paths.
func TestPinnerErrorRetriesThenHolds(t *testing.T) {
	w := newWorld(t, 1)
	set := id(0x51)
	w.start(set)
	w.pins.fail = 1
	if _, err := w.m.Advance(w.ctx); err == nil {
		t.Fatal("a failed pin install advanced")
	}
	if s, _ := w.m.Status(set); s.Step != "B3" {
		t.Fatalf("status after a pin failure %+v", s)
	}
	s, err := w.m.Advance(w.ctx)
	if err != nil || s.Phase != "HELD" || snapshotPins(w.pins.Pins()) != 2 {
		t.Fatalf("retry: %+v %v", s, err)
	}
}

func TestAbortAfterPinnerErrorInstallsPins(t *testing.T) {
	w := newWorld(t, 1)
	set := id(0x51)
	w.start(set)
	w.pins.fail = 1
	_, _ = w.m.Advance(w.ctx)
	if len(w.pins.Pins()) != 0 {
		t.Fatal("pins present after the failure")
	}
	if _, err := w.m.Abort(w.ctx, set, snapshot.ReasonTransition); err != nil {
		t.Fatal(err)
	}
	if snapshotPins(w.pins.Pins()) != 2 {
		t.Fatal("an aborted CUT set is not pinned")
	}
}

func TestCutTimeoutAfterPinnerError(t *testing.T) {
	w := newWorld(t, 1)
	set := id(0x51)
	w.start(set)
	w.pins.fail = 1
	_, _ = w.m.Advance(w.ctx)
	w.now += 15001 * 1e6
	w.pins.fail = 1 // still failing at the deadline; the abort's reinstall succeeds
	if _, err := w.m.Advance(w.ctx); err != nil {
		t.Fatal(err)
	}
	if got := phases(w.records(set)); got != "REQUESTED,CUT,ABORTED(cut-timeout)" || snapshotPins(w.pins.Pins()) != 2 {
		t.Fatalf("records %s pins %+v", got, w.pins.Pins())
	}
}

// NON-BLOCKING: malformed documents get their own label.
func TestMalformedDocuments(t *testing.T) {
	w := newWorld(t, 1)
	allow := encodeAllowlist(t, allowlist())
	if _, err := w.m.Request(w.ctx, []byte("{"), allow); refusal(err) != RefuseMalformed {
		t.Fatalf("request: %v", err)
	}
	if _, err := w.m.HoldAck(w.ctx, []byte("{")); refusal(err) != RefuseMalformed {
		t.Fatalf("hold-ack: %v", err)
	}
}

// NON-BLOCKING: forged logs that break the replay chain rules.
func TestOpenRefusesForgedChains(t *testing.T) {
	forge := map[string]func(w *world, set [16]byte){
		"changed request values": func(w *world, set [16]byte) {
			es := w.m.log.Entries()
			b, _ := snapshot.DecodeBarrier(es[0].Body)
			b.Phase, b.Previous, b.Reason, b.HoldMS = snapshot.PhaseAborted, &es[0].Ref, snapshot.ReasonOperator, 59000
			appendBarrier(w, b)
		},
		"released with other acks": func(w *world, set [16]byte) {
			_, _ = w.m.Advance(w.ctx)
			_, _ = w.m.HoldAck(w.ctx, ack(w.t, set, allowlist().Entries[0]))
			es := w.m.log.Entries()
			b, _ := snapshot.DecodeBarrier(es[0].Body)
			wrong := es[len(es)-1].Ref
			wrong.Sequence = 99
			b.Phase, b.Previous, b.Acks = snapshot.PhaseReleased, &es[1].Ref, []record.NormalRef{wrong}
			appendBarrier(w, b)
		},
	}
	for name, f := range forge {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, 1)
			set := id(0x51)
			w.start(set)
			f(w, set)
			w.sim.Crash()
			l, err := OpenLog(w.ctx, w.sim, "barrier.log", stream(nodeA))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := Open(w.ctx, l, w.config()); err == nil {
				t.Fatal("a forged chain was replayed")
			}
		})
	}
}

// NON-BLOCKING: kind 26 order (REPLACE after DISCARD, a second REPLACE).
func TestOpenRefusesReleaseOutOfOrder(t *testing.T) {
	for _, modes := range [][]snapshot.Mode{{snapshot.ModeDiscard, snapshot.ModeReplace}, {snapshot.ModeReplace, snapshot.ModeReplace}} {
		w := newWorld(t, 1)
		set := id(0x51)
		w.start(set)
		_, _ = w.m.Advance(w.ctx)
		if _, err := w.ackAll(set); err != nil {
			t.Fatal(err)
		}
		terminal := w.m.log.Entries()[len(w.m.log.Entries())-1].Ref
		for _, mode := range modes {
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
		}
		w.sim.Crash()
		l, _ := OpenLog(w.ctx, w.sim, "barrier.log", stream(nodeA))
		if _, err := Open(w.ctx, l, w.config()); err == nil {
			t.Fatalf("modes %v replayed", modes)
		}
	}
}

func appendBarrier(w *world, b snapshot.Barrier) {
	body, err := snapshot.EncodeBarrier(b)
	if err != nil {
		w.t.Fatal(err)
	}
	if _, err := w.m.log.Append(w.ctx, launch(nodeA), snapshot.BarrierKind, body); err != nil {
		w.t.Fatal(err)
	}
}
