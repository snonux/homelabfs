package handoff

import (
	"context"
	"errors"
	"os"
	"testing"
)

func TestCodecRoundTrip(t *testing.T) {
	prev := fill[Hash](0x99)
	h := testHeader()
	for _, r := range []Record{
		{Cluster: testCluster, Closure: testClosure, Attempt: testAttempt, Ordinal: 1, Controller: ctl1, Type: TypeAttempt, Header: &h},
		{Cluster: testCluster, Closure: testClosure, Attempt: testAttempt, Ordinal: 2, Previous: &prev, Controller: ctl1, Type: TypeIntent, Phase: Close},
		{Cluster: testCluster, Closure: testClosure, Attempt: testAttempt, Ordinal: 3, Previous: &prev, Controller: ctl1, Type: TypeHold, Phase: Transfer, Hold: Waiting, Reason: "crash-recovery:lost"},
		{Cluster: testCluster, Closure: testClosure, Attempt: testAttempt, Ordinal: 4, Previous: &prev, Controller: ctl1, Type: TypeComplete, Phase: Reopen, Evidence: []Hash{fill[Hash](1), fill[Hash](2)}},
		{Cluster: testCluster, Closure: testClosure, Attempt: testAttempt, Ordinal: 5, Previous: &prev, Controller: ctl1, Type: TypeSuperseded, Evidence: []Hash{fill[Hash](3)}},
	} {
		raw, err := Encode(r)
		if err != nil {
			t.Fatalf("encode %d: %v", r.Type, err)
		}
		if string(raw[:8]) != "HFSNPLA\x00" {
			t.Fatalf("magic %q", raw[:8])
		}
		if UUID(raw[headerBytes+16:headerBytes+32]) != testClosure {
			t.Fatalf("closure is not encoded after the cluster: % x", raw[headerBytes:headerBytes+48])
		}
		got, err := Decode(raw)
		if err != nil {
			t.Fatalf("decode %d: %v", r.Type, err)
		}
		if got.Closure != testClosure || got.Attempt != testAttempt {
			t.Fatalf("decode %d: closure %v attempt %v", r.Type, got.Closure, got.Attempt)
		}
		again, err := Encode(got)
		if err != nil || string(again) != string(raw) {
			t.Fatalf("re-encode %d differs: %v", r.Type, err)
		}
	}
}

func TestCodecRefusals(t *testing.T) {
	prev := fill[Hash](0x99)
	good := testHeader()
	header := func(mut func(*Header)) *Header {
		h := testHeader()
		h.Rounds = append([]Round(nil), h.Rounds...)
		mut(&h)
		return &h
	}
	for name, r := range map[string]Record{
		"attempt not ordinal 1":   {Ordinal: 2, Previous: &prev, Type: TypeAttempt, Header: &good},
		"attempt without header":  {Ordinal: 1, Type: TypeAttempt},
		"previous at ordinal 1":   {Ordinal: 1, Previous: &prev, Type: TypeAttempt, Header: &good},
		"intent without phase":    {Ordinal: 2, Previous: &prev, Type: TypeIntent},
		"phase on finished":       {Ordinal: 2, Previous: &prev, Type: TypeFinished, Phase: Reopen},
		"hold without reason":     {Ordinal: 2, Previous: &prev, Type: TypeHold, Phase: Close, Hold: Waiting},
		"hold on intent":          {Ordinal: 2, Previous: &prev, Type: TypeIntent, Phase: Close, Hold: Waiting, Reason: "x"},
		"unsorted evidence":       {Ordinal: 2, Previous: &prev, Type: TypeComplete, Phase: Close, Evidence: []Hash{fill[Hash](2), fill[Hash](1)}},
		"superseded without hash": {Ordinal: 2, Previous: &prev, Type: TypeSuperseded},
		"two rounds":              {Ordinal: 1, Type: TypeAttempt, Header: header(func(h *Header) { h.Rounds = h.Rounds[:2] })},
		"gap in rounds":           {Ordinal: 1, Type: TypeAttempt, Header: header(func(h *Header) { h.Rounds[2].Round++ })},
		"winner changes":          {Ordinal: 1, Type: TypeAttempt, Header: header(func(h *Header) { h.Rounds[1].Winner = nodeB })},
		"target is not winner":    {Ordinal: 1, Type: TypeAttempt, Header: header(func(h *Header) { h.Target = launchOf(nodeB, 0x90) })},
		"target is source":        {Ordinal: 1, Type: TypeAttempt, Header: header(func(h *Header) { h.Source = launchOf(nodeC, 0x91) })},
		"target is own partner":   {Ordinal: 1, Type: TypeAttempt, Header: header(func(h *Header) { h.TargetPartner = launchOf(nodeC, 0x92) })},
		"33 members":              {Ordinal: 1, Type: TypeAttempt, Header: header(func(h *Header) { h.Members = make([]UUID, 33) })},
		"zero term":               {Ordinal: 1, Type: TypeAttempt, Header: header(func(h *Header) { h.Term = 0 })},
		"round last below 5": {Ordinal: 1, Type: TypeAttempt, Header: header(func(h *Header) {
			for i := range h.Rounds {
				h.Rounds[i].Last = 4 + uint64(i)
			}
		})},
		"counts without summary": {Ordinal: 1, Type: TypeAttempt, Header: header(func(h *Header) { h.Rounds[0].Summaries = h.Rounds[0].Summaries[:len(h.Rounds[0].Summaries)-1] })},
		"zero closure":           {Ordinal: 2, Previous: &prev, Type: TypeIntent, Phase: Close},
	} {
		r.Cluster, r.Closure, r.Attempt, r.Controller = testCluster, testClosure, testAttempt, ctl1
		if name == "zero closure" {
			r.Closure = UUID{}
		}
		if _, err := Encode(r); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestLoadFailsClosedOnDamagedLog(t *testing.T) {
	ctx := context.Background()
	dir := "placement-v1/" + testCluster.String() + "/attempts/" + testAttempt.String()
	for name, damage := range map[string]func(w *world){
		"foreign file": func(w *world) {
			f, _ := w.disk.Open(ctx, dir+"/junk", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
			_ = f.Close()
		},
		"torn tail": func(w *world) {
			f, _ := w.disk.Open(ctx, dir+"/"+recordName(5), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
			_, _ = f.WriteAt(ctx, []byte("HFSNPLA\x00torn"), 0)
			_ = f.Sync(ctx)
			_ = f.Close()
		},
		"complete out of order": func(w *world) {
			// Bypass the controller: phase 3 COMPLETE without its INTENT.
			appendDamaged(t, w, func(*Log) {}, Record{Type: TypeComplete, Phase: Transfer, Evidence: []Hash{fill[Hash](1)}})
		},
		"canceled after close": func(w *world) {
			appendDamaged(t, w, func(*Log) {}, Record{Type: TypeCanceled})
		},
		"chain break": func(w *world) {
			appendDamaged(t, w, func(l *Log) { l.last = fill[Hash](0xEE) }, Record{Type: TypeHold, Phase: Close, Hold: Waiting, Reason: "x"})
		},
		"record of another closure": func(w *world) {
			appendDamaged(t, w, func(l *Log) { l.closure = otherClosure }, Record{Type: TypeHold, Phase: Close, Hold: Waiting, Reason: "x"})
		},
		"record of another attempt": func(w *world) {
			appendDamaged(t, w, func(l *Log) { l.attempt = fill[UUID](0x23) }, Record{Type: TypeHold, Phase: Close, Hold: Waiting, Reason: "x"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.fail = "close.after-intent"
			c := w.begin()
			if _, err := c.Run(ctx); !errors.Is(err, errCrash) {
				t.Fatal(err)
			}
			damage(w)
			if _, err := w.store.Load(ctx, testAttempt, testClosure, ctl2); !errors.Is(err, ErrCorrupt) {
				t.Fatalf("load: %v", err)
			}
		})
	}
}

// appendDamaged loads the crashed log, applies mut and writes r without the
// sequence checks, as a damaged or foreign writer would.
func appendDamaged(t *testing.T, w *world, mut func(*Log), r Record) {
	t.Helper()
	ctx := context.Background()
	s := &Store{backend: w.disk, cluster: testCluster}
	l, err := s.Load(ctx, testAttempt, testClosure, ctl1)
	if err != nil {
		t.Fatal(err)
	}
	mut(l)
	if err := l.appendRaw(ctx, r); err != nil {
		t.Fatal(err)
	}
}

func TestLoadRefusesAnotherClosure(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	w.fail = "close.after-intent"
	if _, err := w.begin().Run(ctx); !errors.Is(err, errCrash) {
		t.Fatal(err)
	}
	for _, r := range w.store.mustLoad(t, testClosure).Records() {
		if r.Closure != testClosure {
			t.Fatalf("record %d closure %v", r.Ordinal, r.Closure)
		}
	}
	if _, err := w.store.Load(ctx, testAttempt, otherClosure, ctl2); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("load under another closure: %v", err)
	}
}

func (s *Store) mustLoad(t *testing.T, closure UUID) *Log {
	t.Helper()
	l, err := s.Load(context.Background(), testAttempt, closure, ctl2)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestCreateRefusesAnExistingAttempt(t *testing.T) {
	w := newWorld(t)
	w.begin()
	if _, err := w.store.Create(context.Background(), testAttempt, testClosure, ctl1, testHeader()); err == nil {
		t.Fatal("second create of one attempt succeeded")
	}
}

// appendRaw writes r without the controller's sequence checks.
func (l *Log) appendRaw(ctx context.Context, r Record) error { return l.append(ctx, r, false) }
