package retain

import (
	"errors"
	"testing"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

func newLedger(t *testing.T, stopAt, reserve uint64) *Ledger {
	t.Helper()
	l, err := NewLedger(budget(stopAt, reserve), scope())
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// req writes mutation bytes to volA and forecasts per-volume completion.
func req(mutation, forecastA, forecastB uint64) Request {
	return Request{Closure: closureK, Volume: volA, Mutation: mutation, Completion: []Charge{
		{Volume: volA, Redo: forecastA},
		{Volume: volB, Decision: forecastB},
	}}
}

// TestE04AdmitBoundary checks byte accounting at stop_at-1, stop_at and
// stop_at+1: the mutation plus the closure's forecast on the written volume
// may reach stop_at exactly, never pass it.
func TestE04AdmitBoundary(t *testing.T) {
	for _, tc := range []struct {
		name  string
		total uint64 // mutation+forecast on volA
		ok    bool
	}{{"stop_at-1", 999, true}, {"stop_at", 1000, true}, {"stop_at+1", 1001, false}} {
		t.Run(tc.name, func(t *testing.T) {
			l := newLedger(t, 1000, 200)
			_, err := l.Admit(req(tc.total-10, 10, 1))
			if tc.ok != (err == nil) {
				t.Fatalf("admit %d bytes: %v", tc.total, err)
			}
			if !tc.ok {
				var ce *CapacityError
				if !errors.As(err, &ce) || !errors.Is(err, em.ErrStopWrites) {
					t.Fatalf("want CapacityError wrapping ErrStopWrites, got %v", err)
				}
				if ce.Volume != volA || ce.Required != tc.total || ce.Available != 1000 {
					t.Fatalf("capacity report %+v", ce)
				}
			}
			s := l.Volume(volA)
			if tc.ok && s.Used+s.Held != tc.total || !tc.ok && s.Used+s.Held != 0 {
				t.Fatalf("accounting %+v after %v", s, err)
			}
		})
	}
}

// TestE04ForecastWholeClosure: the forecast on the other closure volume
// counts too, so a request that fits volA is refused when volB's
// completion forecast would pass volB's stop_at.
func TestE04ForecastWholeClosure(t *testing.T) {
	l := newLedger(t, 1000, 200)
	if _, err := l.Admit(req(10, 0, 1000)); err != nil {
		t.Fatalf("volB exactly at stop_at: %v", err)
	}
	_, err := l.Admit(req(10, 0, 1))
	var ce *CapacityError
	if !errors.As(err, &ce) || ce.Volume != volB {
		t.Fatalf("want volB capacity refusal, got %v", err)
	}
	if got := l.Volume(volA); got.Held != 10 {
		t.Fatalf("refused admission changed volA: %+v", got)
	}
}

// TestE04ForecastIncompleteGates: a forecast missing a closure volume is an
// underestimate; it refuses and gates the closure.
func TestE04ForecastIncompleteGates(t *testing.T) {
	l := newLedger(t, 1000, 200)
	r := req(10, 1, 1)
	r.Completion = r.Completion[:1]
	if _, err := l.Admit(r); !errors.Is(err, ErrForecast) {
		t.Fatalf("want ErrForecast, got %v", err)
	}
	if _, err := l.Admit(req(10, 1, 1)); !errors.Is(err, ErrGated) {
		t.Fatalf("want closure gated, got %v", err)
	}
}

// TestE04CompletionUsesReserve: accepted work completes even when its
// actual cost overruns the forecast into the protected reserve; the overrun
// gates the closure and reports the bytes. Nothing aborts the ticket.
func TestE04CompletionUsesReserve(t *testing.T) {
	l := newLedger(t, 1000, 200)
	tk, err := l.Admit(req(900, 100, 0))
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Complete(tk, []Actual{{Volume: volA, Bytes: 1200}}); err != nil {
		t.Fatalf("completion within stop_at+reserve must succeed: %v", err)
	}
	if s := l.Volume(volA); s.Used != 1200 || s.Held != 0 {
		t.Fatalf("after overrun %+v", s)
	}
	if r := l.Gated(closureK); r == "" {
		t.Fatal("overrun must gate the closure")
	}
	if _, err := l.Admit(req(1, 0, 0)); !errors.Is(err, ErrGated) {
		t.Fatalf("gated closure admitted: %v", err)
	}
}

// TestE04CompletionPastReserveKeepsTicket: an overrun past stop_at+reserve
// is refused with the required bytes; the ticket stays outstanding (the
// COMMIT is not aborted) and a later completion within bounds succeeds.
func TestE04CompletionPastReserveKeepsTicket(t *testing.T) {
	l := newLedger(t, 1000, 200)
	tk, err := l.Admit(req(900, 100, 0))
	if err != nil {
		t.Fatal(err)
	}
	err = l.Complete(tk, []Actual{{Volume: volA, Bytes: 1201}})
	var ce *CapacityError
	if !errors.Is(err, ErrReserveExhausted) || !errors.As(err, &ce) || ce.Required != 1201 || ce.Available != 1200 {
		t.Fatalf("want ErrReserveExhausted with 1201/1200, got %v", err)
	}
	if s := l.Volume(volA); s.Held != 1000 || s.Used != 0 || l.Outstanding() != 1 {
		t.Fatalf("ticket must stay outstanding: %+v outstanding %d", s, l.Outstanding())
	}
	if err := l.Complete(tk, []Actual{{Volume: volA, Bytes: 1200}}); err != nil {
		t.Fatalf("completion at the reserve boundary: %v", err)
	}
	if err := l.Complete(tk, []Actual{{Volume: volA, Bytes: 1}}); !errors.Is(err, ErrTicket) {
		t.Fatalf("second completion: %v", err)
	}
}

// TestE04ReserveNotForWorkload: the protected reserve and the control
// reserve never admit workload; control charges draw only on ReserveBytes.
func TestE04ReserveNotForWorkload(t *testing.T) {
	l := newLedger(t, 1000, 200)
	if err := l.ChargeRetained(volA, 1000); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Admit(req(1, 0, 0)); !errors.Is(err, em.ErrStopWrites) {
		t.Fatalf("workload admitted into the reserve: %v", err)
	}
	if err := l.ChargeControl(4096); err != nil {
		t.Fatalf("control reserve: %v", err)
	}
	if err := l.ChargeControl(1); !errors.Is(err, ErrReserveExhausted) {
		t.Fatalf("control past ReserveBytes: %v", err)
	}
	if err := l.ChargeRecovery(volA, 200); err != nil {
		t.Fatalf("recovery work inside the volume reserve: %v", err)
	}
	if err := l.ChargeRecovery(volA, 1); !errors.Is(err, ErrReserveExhausted) {
		t.Fatalf("recovery past the reserve: %v", err)
	}
}

// TestE04RetainedChargesNeverPruned: retained charges (snapshot holds,
// failed resources, staging) past stop_at stop writes; they are recorded,
// not refused, and only a verified trim (Release) gives bytes back.
func TestE04RetainedChargesNeverPruned(t *testing.T) {
	l := newLedger(t, 1000, 200)
	if err := l.ChargeRetained(volA, 1100); err != nil {
		t.Fatalf("retained charge must be recorded: %v", err)
	}
	if l.Volume(volA).Used != 1100 {
		t.Fatal("retained bytes not charged")
	}
	if err := l.ChargeRetained(volA, 101); !errors.Is(err, ErrReserveExhausted) {
		t.Fatalf("retained past the ceiling must gate: %v", err)
	}
	if l.Gated(closureK) == "" {
		t.Fatal("retained charge past the ceiling must gate the closure")
	}
	if l.Volume(volA).Used != 1201 {
		t.Fatal("a retained charge is a fact: it stays recorded even past the reserve")
	}
	if err := l.Release(volA, 1202); err == nil {
		t.Fatal("release of more than used")
	}
}

// TestE04UncertaintyGates: threshold uncertainty or a sync failure gates
// the closure; accepted work still completes; only an explicit Ungate
// reopens admission.
func TestE04UncertaintyGates(t *testing.T) {
	l := newLedger(t, 1000, 200)
	tk, err := l.Admit(req(10, 10, 10))
	if err != nil {
		t.Fatal(err)
	}
	l.Gate(closureK, "sync failure on volA")
	if _, err := l.Admit(req(1, 0, 0)); !errors.Is(err, ErrGated) {
		t.Fatalf("gated closure admitted: %v", err)
	}
	if err := l.Complete(tk, []Actual{{Volume: volA, Bytes: 20}, {Volume: volB, Bytes: 5}}); err != nil {
		t.Fatalf("accepted work must complete under a gate: %v", err)
	}
	l.Ungate(closureK)
	if _, err := l.Admit(req(1, 0, 0)); err != nil {
		t.Fatalf("after Ungate: %v", err)
	}
}

func TestLedgerRejectsBadBudget(t *testing.T) {
	b := budget(1000, 200)
	b.PerVolume = b.PerVolume[:1]
	if _, err := NewLedger(b, scope()); err == nil {
		t.Fatal("budget without volB accepted")
	}
	l := newLedger(t, 1000, 200)
	if _, err := l.Admit(Request{Closure: fill(0x99), Volume: volA, Mutation: 1}); !errors.Is(err, ErrScope) {
		t.Fatalf("unknown closure: %v", err)
	}
	if _, err := l.Admit(req(0, 1, 1)); err == nil {
		t.Fatal("zero-byte mutation admitted")
	}
}
