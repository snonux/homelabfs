package simtest

import (
	"reflect"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/sim"
)

// Trace 1: "abcd"; O1 overwrites offset 1 with XY (slot 1); O2 truncates to
// 2 (slot 2) and extends to 4 (slot 3). A read after slot 1 sees aXYd, after
// slot 3 aX plus two zero bytes, on A before its disk applies anything; a
// staged slot 2 does not affect a slot-1 read.
func TestTraceOverlapTruncateExtend(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, w *World) {
		w.Submit(NodeC, "xy", write("f", 1, "XY"))
		w.Run()
		if got := content(w.History.Read("slot1"), w.File()); got != "aXYd" {
			t.Fatalf("after slot 1: %q", got)
		}
		w.A.Ledger.Blocked = true // A's disk stalls; installs and sends continue
		durable := w.A.Ledger.Durable()
		w.Bus.Fault(hold(to("PREPARED_ACCEPT", NodeD)))
		shrink := w.Submit(NodeD, "shrink", Intent{Kind: "truncate", Name: "f", Size: 2})
		w.Run()
		if state(w, shrink) != origin.Staged {
			t.Fatalf("slot 2 state %v, want staged", state(w, shrink))
		}
		staged := w.History.Read("staged")
		if got := content(staged, w.File()); got != "aXYd" || len(staged.Cut) != 1 {
			t.Fatalf("staged slot 2 visible: %q cut %v", got, staged.Cut)
		}
		w.Bus.ClearFaults()
		w.Bus.Release(all)
		w.Run()
		w.Submit(NodeD, "extend", Intent{Kind: "truncate", Name: "f", Size: 4})
		w.Run()
		if got := content(w.History.Read("slot3"), w.File()); got != "aX\x00\x00" {
			t.Fatalf("after slot 3: %q", got)
		}
		if w.A.Ledger.Durable() != durable || w.A.Ledger.Installed() <= durable {
			t.Fatalf("A's blocked disk applied frames: durable %d installed %d", w.A.Ledger.Durable(), w.A.Ledger.Installed())
		}
		clean(t, w)
		linearizable(t, w)
		caught(t, w, "slot-1 read sees a later truncate", func(tr *sim.ConcurrentTrace) { setContent(tr, 0, w.File(), "aX") })
		caught(t, w, "partial truncate visible", func(tr *sim.ConcurrentTrace) { setContent(tr, 1, w.File(), "aXY") })
		caught(t, w, "stale read after extension", func(tr *sim.ConcurrentTrace) { setContent(tr, 2, w.File(), "aXYd") })
	})
}

// Overlapping writes from two origins to one offset follow the one grant
// order: the final bytes are the later grant's, in the published cut order.
func TestTraceOverlapWrites(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, w *World) {
		w.Submit(NodeC, "xy", write("f", 1, "XY"))
		w.Submit(NodeD, "zw", write("f", 1, "ZW"))
		w.Run()
		v := w.History.Read("final")
		last := "aXYd"
		if v.Cut[len(v.Cut)-1] == identity(w.uuid("op/zw")) {
			last = "aZWd"
		}
		if got := content(v, w.File()); got != last || len(v.Cut) != 2 {
			t.Fatalf("final %q cut %v, want %q", got, v.Cut, last)
		}
		clean(t, w)
		linearizable(t, w)
		other := map[string]string{"aXYd": "aZWd", "aZWd": "aXYd"}[last]
		caught(t, w, "bytes of the earlier grant win", func(tr *sim.ConcurrentTrace) { setContent(tr, 0, w.File(), other) })
		caught(t, w, "mixed overlap", func(tr *sim.ConcurrentTrace) { setContent(tr, 0, w.File(), "aXWd") })
	})
}

// Trace 2: two origins append concurrently; each gets a distinct successive
// offset. A retry of the same claim answers the original result without a
// second append; a changed claim under the same identity is an ID conflict.
func TestTraceAppendAppendRetryAndConflict(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, w *World) {
		a := w.Submit(NodeC, "aa", Intent{Kind: "append", Name: "f", Data: []byte("aa")})
		b := w.Submit(NodeD, "bb", Intent{Kind: "append", Name: "f", Data: []byte("bb")})
		w.Run()
		ra, rb := w.History.Reply(a), w.History.Reply(b)
		if ra == nil || rb == nil || ra.Offset == rb.Offset || ra.Offset+rb.Offset != 10 {
			t.Fatalf("append replies %+v %+v", ra, rb)
		}
		installed := w.A.Ledger.Installed()
		retry, err := w.Retry("bb-retry", b)
		if r := w.History.Reply(retry); err != nil || r == nil || !reflect.DeepEqual(*r, *rb) {
			t.Fatalf("retry %+v err %v, want %+v", w.History.Reply(retry), err, rb)
		}
		if _, err := w.Conflicting("bb-changed", b, Intent{Kind: "append", Name: "f", Data: []byte("cc")}); err == nil {
			t.Fatal("changed claim under an existing identity accepted")
		}
		w.Run()
		if w.A.Ledger.Installed() != installed {
			t.Fatal("retry or conflict reached A")
		}
		if got := content(w.History.Read("final"), w.File()); len(got) != 8 {
			t.Fatalf("final %q", got)
		}
		clean(t, w)
		linearizable(t, w)
		caught(t, w, "duplicate offset", func(tr *sim.ConcurrentTrace) { tr.Calls[1].Reply.Offset = tr.Calls[0].Reply.Offset })
		caught(t, w, "retry appended again", func(tr *sim.ConcurrentTrace) { setContent(tr, 0, w.File(), content(tr.Reads[0].View, w.File())+"bb") })
		caught(t, w, "retry answered another offset", func(tr *sim.ConcurrentTrace) { tr.Calls[2].Reply.Offset += 2 })
	})
}

// Two creates of one name resolve against the first result; rename and
// unlink of one name follow one order (the loser sees not_found).
func TestTraceCreateCreateAndRenameUnlink(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, w *World) {
		c1 := w.Submit(NodeC, "g1", Intent{Kind: "create", Name: "g", Mode: 0o644})
		c2 := w.Submit(NodeD, "g2", Intent{Kind: "create", Name: "g", Mode: 0o600})
		w.Run()
		r1, r2 := w.History.Reply(c1), w.History.Reply(c2)
		if r1 == nil || r2 == nil || (r1.Status == "committed") == (r2.Status == "committed") {
			t.Fatalf("create replies %+v %+v", r1, r2)
		}
		mv := w.Submit(NodeC, "mv", Intent{Kind: "rename", Name: "f", NewName: "h"})
		rm := w.Submit(NodeE, "rm", Intent{Kind: "unlink", Name: "f"})
		w.Run()
		rmv, rrm := w.History.Reply(mv), w.History.Reply(rm)
		if rmv == nil || rrm == nil || (rmv.Status == "committed") == (rrm.Status == "committed") {
			t.Fatalf("rename/unlink replies %+v %+v", rmv, rrm)
		}
		w.History.Read("final")
		clean(t, w)
		linearizable(t, w)
		caught(t, w, "both creates committed", func(tr *sim.ConcurrentTrace) {
			for i := range 2 {
				tr.Calls[i].Reply = &sim.ConcurrentResult{Status: "committed", Code: "ok", Origin: tr.Calls[i].Origin, Object: w.Allocation(tr.Calls[i].Attempt)}
			}
		})
		caught(t, w, "rename and unlink both committed", func(tr *sim.ConcurrentTrace) {
			for i := 2; i < 4; i++ {
				tr.Calls[i].Reply = &sim.ConcurrentResult{Status: "committed", Code: "ok", Origin: tr.Calls[i].Origin, Object: w.File()}
			}
		})
	})
}

// Trace 3: A publishes O1's chmod first, then authorizes O2's already queued
// write against that cut and denies it before any grant.
func TestTraceChmodThenWriteDenied(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, w *World) {
		chmod := w.Submit(NodeC, "chmod", Intent{Kind: "chmod", Name: "f", Mode: 0o444})
		w.RunUntil(func() bool { return w.A.granted(chmod.ID) })
		cut := w.Submit(NodeD, "cut", Intent{Kind: "truncate", Name: "f", Size: 1})
		w.Run()
		if r := w.History.Reply(cut); r == nil || r.Status != "rejected" || r.Code != "permission" {
			t.Fatalf("write after chmod: %+v", r)
		}
		if w.A.granted(cut.ID) {
			t.Fatal("denied write got a grant")
		}
		if got := content(w.History.Read("final"), w.File()); got != BaselineData {
			t.Fatalf("final %q", got)
		}
		clean(t, w)
		linearizable(t, w)
		caught(t, w, "write authorized by the old mode", func(tr *sim.ConcurrentTrace) {
			tr.Calls[1].Reply = &sim.ConcurrentResult{Status: "committed", Code: "ok", Origin: tr.Calls[1].Origin, Object: w.File()}
		})
	})
}

// granted reports whether A issued a grant for the operation.
func (s *Sequencer) granted(op fsapi.UUID) bool {
	for _, id := range s.grants {
		if id == op {
			return true
		}
	}
	return false
}
