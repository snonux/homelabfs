package simtest

import (
	"fmt"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/sim"
)

// seeds is the bounded seed set: each seed changes the interleaving of
// links (classes, peers) on the bus.
var seeds = []uint64{1, 2, 3, 5, 8, 13, 21, 34}

// each runs fn once per seed in a fresh world.
func each(t *testing.T, fn func(*testing.T, *World)) {
	for _, seed := range seeds {
		t.Run(fmt.Sprintf("seed%d", seed), func(t *testing.T) { fn(t, New(t, seed)) })
	}
}

// eachRotation runs fn once per rotation of the A, B and C roles over the
// three replica machines and per seed, so every replica machine plays every
// role (SN02). Rotation 0 is the historical layout.
func eachRotation(t *testing.T, fn func(t *testing.T, seed uint64, rot Rotation)) {
	for k := range Rotations {
		for _, seed := range seeds {
			t.Run(fmt.Sprintf("rot%d/seed%d", k, seed), func(t *testing.T) { fn(t, seed, Rotate(k)) })
		}
	}
}

// linearizable fails unless the oracle reports one complete legal
// linearization of the recorded history.
func linearizable(t *testing.T, w *World) {
	t.Helper()
	if len(w.A.Errors) != 0 {
		t.Fatalf("sequencer errors: %v", w.A.Errors)
	}
	if r := w.History.Check(); r.Verdict != sim.ConcurrentPass {
		t.Fatalf("oracle %s: %s\ncalls %+v\nreads %+v", r.Verdict, r.Reason, w.History.Trace.Calls, w.History.Trace.Reads)
	}
}

// caught applies a mutation to a copy of the history and requires the
// oracle to refute it.
func caught(t *testing.T, w *World, name string, mutate func(*sim.ConcurrentTrace)) {
	t.Helper()
	bad := w.History.Trace.Clone()
	mutate(&bad)
	if r := sim.CheckConcurrentHistory(t.Context(), bad, sim.ConcurrentLimits{States: 500000}); r.Verdict != sim.ConcurrentFail {
		t.Fatalf("negative trace %q not caught: %s %s", name, r.Verdict, r.Reason)
	}
}

func clean(t *testing.T, w *World) {
	t.Helper()
	if len(w.Bus.Failed) != 0 || len(w.Bus.Rejected) != 0 {
		t.Fatalf("failed %v rejected %v", w.Bus.Failed, w.Bus.Rejected)
	}
}

// content returns an object's data in a view ("" when absent).
func content(v sim.ConcurrentView, id fsapi.ObjectID) string {
	for _, o := range v.Objects {
		if o.ID == id {
			return string(o.Data)
		}
	}
	return ""
}

// setContent rewrites an object's data in read r of a trace.
func setContent(tr *sim.ConcurrentTrace, r int, id fsapi.ObjectID, data string) {
	for i := range tr.Reads[r].View.Objects {
		if o := &tr.Reads[r].View.Objects[i]; o.ID == id {
			o.Data, o.Size = []byte(data), int64(len(data))
		}
	}
}

// to matches messages by label and receiver.
func to(label string, n Node) func(*Message) bool {
	return func(m *Message) bool { return m.Label == label && m.To == n }
}

// hold parks every message matching match.
func hold(match func(*Message) bool) Fault {
	return func(m *Message) Action {
		if match(m) {
			return Hold
		}
		return Deliver
	}
}

// dropFirst loses only the first message matching match.
func dropFirst(match func(*Message) bool) Fault {
	done := false
	return func(m *Message) Action {
		if !done && match(m) {
			done = true
			return Drop
		}
		return Deliver
	}
}

func all(*Message) bool { return true }

func state(w *World, c *Call) origin.State { return w.Status(c).State }

func write(name string, offset int64, data string) Intent {
	return Intent{Kind: "write", Name: name, Offset: offset, Data: []byte(data)}
}

// requireRefusedBy requires exactly one refused message, with label, and
// that the named side's authorizer refused it ("sender A", "receiver C").
func requireRefusedBy(t *testing.T, w *World, label, side string) {
	t.Helper()
	if len(w.Bus.Rejected) != 1 {
		t.Fatalf("rejected %v, want one %s refused by the %s", w.Bus.Rejected, label, side)
	}
	r := w.Bus.Rejected[0]
	if r.Message.Label != label || !strings.HasPrefix(r.Err.Error(), side+":") {
		t.Fatalf("%s refused with %v, want the %s", r.Message.Label, r.Err, side)
	}
}
