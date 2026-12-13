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
		{Cluster: testCluster, Attempt: testAttempt, Ordinal: 1, Controller: ctl1, Type: TypeAttempt, Header: &h},
		{Cluster: testCluster, Attempt: testAttempt, Ordinal: 2, Previous: &prev, Controller: ctl1, Type: TypeIntent, Phase: Close},
		{Cluster: testCluster, Attempt: testAttempt, Ordinal: 3, Previous: &prev, Controller: ctl1, Type: TypeHold, Phase: Transfer, Hold: Waiting, Reason: "crash-recovery:lost"},
		{Cluster: testCluster, Attempt: testAttempt, Ordinal: 4, Previous: &prev, Controller: ctl1, Type: TypeComplete, Phase: Reopen, Evidence: []Hash{fill[Hash](1), fill[Hash](2)}},
		{Cluster: testCluster, Attempt: testAttempt, Ordinal: 5, Previous: &prev, Controller: ctl1, Type: TypeSuperseded, Evidence: []Hash{fill[Hash](3)}},
	} {
		raw, err := Encode(r)
		if err != nil {
			t.Fatalf("encode %d: %v", r.Type, err)
		}
		if string(raw[:8]) != "HFSNPLA\x00" {
			t.Fatalf("magic %q", raw[:8])
		}
		got, err := Decode(raw)
		if err != nil {
			t.Fatalf("decode %d: %v", r.Type, err)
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
	} {
		r.Cluster, r.Attempt, r.Controller = testCluster, testAttempt, ctl1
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
			s := &Store{backend: w.disk, cluster: testCluster}
			l, err := s.Load(ctx, testAttempt, ctl1)
			if err != nil {
				t.Fatal(err)
			}
			// Bypass the controller: phase 3 COMPLETE without its INTENT.
			if err := l.appendRaw(ctx, Record{Type: TypeComplete, Phase: Transfer, Evidence: []Hash{fill[Hash](1)}}); err != nil {
				t.Fatal(err)
			}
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
			if _, err := w.store.Load(ctx, testAttempt, ctl2); !errors.Is(err, ErrCorrupt) {
				t.Fatalf("load: %v", err)
			}
		})
	}
}

func TestCreateRefusesAnExistingAttempt(t *testing.T) {
	w := newWorld(t)
	w.begin()
	if _, err := w.store.Create(context.Background(), testAttempt, ctl1, testHeader()); err == nil {
		t.Fatal("second create of one attempt succeeded")
	}
}

// appendRaw writes r without the controller's sequence checks.
func (l *Log) appendRaw(ctx context.Context, r Record) error { return l.append(ctx, r, false) }
