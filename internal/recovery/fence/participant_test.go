package fence

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/vfs"
)

func predAuthority() record.NormalAuthority {
	return record.NormalAuthority{Cluster: id(1), Registry: id(2), RegistryRevision: 1, RecoveryGeneration: id(3), Closure: id(4), ManifestVersion: 1,
		Admitted:  []record.UUID{id(10), id(11), id(12)},
		Volumes:   []record.NormalVolume{{Volume: id(0x20), Generation: id(3), Configuration: id(0x21), Epoch: 1, Replicas: []record.UUID{id(10), id(11), id(12)}}},
		Sequencer: launch(10), OwnerPartner: launch(11), FenceLineage: []record.Hash{sha256.Sum256([]byte("fence"))}}
}

func predHash(t testing.TB) record.Hash {
	h, err := record.NormalAuthorityHash(predAuthority())
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// store is a fake promise store; during runs inside Promise.
type store struct {
	result promise.Result
	err    error
	during func()
	calls  int
	closed error // the floor's word on the predecessor
}

func (s *store) Closed(record.NormalAuthority) error { return s.closed }

func (s *store) Promise(context.Context, record.NormalAuthority, record.TransitionPromise, promise.GrantReader) (promise.Result, error) {
	s.calls++
	if s.during != nil {
		s.during()
	}
	return s.result, s.err
}

type flusher struct{ frontier uint64 }

func (f flusher) Flush(context.Context) (uint64, error) { return f.frontier, nil }

func newParticipant(t testing.TB, kind Kind, s PromiseStore, mounted bool) *Participant {
	t.Helper()
	d := dom(kind, launch(12), record.UUID{}, predHash(t))
	if kind == View {
		d.View, d.Mounted = id(0x42), mounted
	}
	p, err := NewParticipant(ParticipantConfig{Domain: d, Predecessor: predAuthority(), Store: s, Flush: flusher{frontier: 41}})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// Close stops admissions first, persists the promise, waits for work it
// had already admitted, flushes, and only then answers CLOSED(P).
func TestParticipantCloseIsSerializedWithPendingWork(t *testing.T) {
	ctx := t.Context()
	s := &store{result: promise.Result{Outcome: promise.Accepted}}
	p := newParticipant(t, OriginChoice, s, false)
	done, err := p.Admit()
	if err != nil {
		t.Fatal(err)
	}
	s.during = func() {
		if _, err := p.Admit(); !errors.Is(err, ErrGated) {
			t.Errorf("admission while the promise is persisted: %v", err)
		}
	}
	pr := promiseOf(predHash(t), 9, 2, 2)
	type answer struct {
		r   Reply
		err error
	}
	out := make(chan answer, 1)
	go func() { r, err := p.Close(ctx, pr); out <- answer{r, err} }()
	select {
	case a := <-out:
		t.Fatalf("CLOSED before the admitted append finished: %+v %v", a.r, a.err)
	case <-time.After(20 * time.Millisecond):
	}
	done()
	a := <-out
	if a.err != nil || a.r.Answer != AnswerClosed || a.r.Frontier != 41 || string(a.r.Promise) != string(body(t, pr)) || a.r.Domain != p.cfg.Domain.Key {
		t.Fatalf("reply %+v %v", a.r, a.err)
	}
	if _, err := p.Admit(); !errors.Is(err, ErrGated) {
		t.Fatalf("admission after close: %v", err)
	}
	// Idempotent retry gives the same answer.
	s.result.Outcome = promise.Duplicate
	if r, err := p.Close(ctx, pr); err != nil || r.Answer != AnswerClosed {
		t.Fatalf("retry %+v %v", r, err)
	}
}

// The gate of a sequencer without a source of its issued frontier is not closed: nobody hears 0.
func TestNoCloseWithoutAFrontier(t *testing.T) {
	s := &store{result: promise.Result{Outcome: promise.Accepted}}
	for kind, closes := range map[Kind]bool{SequencerGate: false, OriginChoice: true, PartnerMemory: true} {
		p, err := NewParticipant(ParticipantConfig{Domain: dom(kind, launch(12), record.UUID{}, predHash(t)), Predecessor: predAuthority(), Store: s})
		if err != nil {
			t.Fatal(err)
		}
		if r, err := p.Close(t.Context(), promiseOf(predHash(t), 9, 2, 2)); (err == nil) != closes || !closes && (!errors.Is(err, ErrInvalid) || r.Answer != 0) {
			t.Errorf("%s: %+v, %v", kind, r, err)
		}
	}
}

// Refusals of the store map to the P6 answers; a store failure or an
// unreachable etcd gives no reply at all.
func TestParticipantStoreAnswers(t *testing.T) {
	ctx := t.Context()
	pr := promiseOf(predHash(t), 9, 2, 2)
	cases := []struct {
		res    promise.Result
		err    error
		answer Answer
	}{
		{promise.Result{Outcome: promise.Superseded, Epoch: 5, Term: 5}, nil, AnswerSuperseded},
		{promise.Result{Outcome: promise.Conflict, Existing: []byte{1}}, nil, AnswerConflict},
		{promise.Result{Outcome: promise.LowRevision, Epoch: 5, Term: 5}, nil, AnswerLowRevision},
		{promise.Result{Outcome: promise.WaitingCoordination}, nil, 0},
		{promise.Result{}, promise.ErrGrantDenied, 0},
		{promise.Result{Outcome: promise.NeedsOperator}, nil, 0},
		{promise.Result{}, promise.ErrFailed, 0},
	}
	for _, tc := range cases {
		p := newParticipant(t, OriginChoice, &store{result: tc.res, err: tc.err}, false)
		r, err := p.Close(ctx, pr)
		if tc.answer == 0 {
			if err == nil {
				t.Fatalf("%v: reply %+v without a persisted promise", tc.res.Outcome, r)
			}
			continue
		}
		if err != nil || r.Answer != tc.answer || r.Epoch != tc.res.Epoch || r.Term != tc.res.Term {
			t.Fatalf("%v: %+v %v", tc.res.Outcome, r, err)
		}
	}
	other := pr
	other.PredecessorAuthority = predB
	p := newParticipant(t, OriginChoice, &store{result: promise.Result{Outcome: promise.Accepted}}, false)
	if r, err := p.Close(ctx, other); err != nil || r.Answer != AnswerUnknownPredecessor {
		t.Fatalf("unknown predecessor: %+v %v", r, err)
	}
}

// A mounted view persists the promise and stops admissions but answers
// REFUSED: its cache cannot be revoked positively before G-08.
func TestParticipantMountedViewRefuses(t *testing.T) {
	s := &store{result: promise.Result{Outcome: promise.Accepted}}
	p := newParticipant(t, View, s, true)
	r, err := p.Close(t.Context(), promiseOf(predHash(t), 9, 2, 2))
	if err != nil || r.Answer != AnswerRefused || s.calls != 1 {
		t.Fatalf("mounted view close %+v %v calls %d", r, err, s.calls)
	}
	if _, err := p.Admit(); !errors.Is(err, ErrGated) {
		t.Fatalf("admission after a refused close: %v", err)
	}
}

type noGrant struct{}

func (noGrant) GetGrant(context.Context, fsapi.UUID) (coord.Allocation, error) {
	return coord.Allocation{}, coord.ErrNotFound
}

// With the real RC07 store the promise file is synced before CLOSED(P): a
// crash right after the reply keeps the floor.
func TestParticipantRealStoreSyncsBeforeReply(t *testing.T) {
	ctx := t.Context()
	disk, err := vfs.NewSimulator(vfs.Config{Seed: 3, DataLoss: vfs.Random, NamespaceLoss: vfs.Random})
	if err != nil {
		t.Fatal(err)
	}
	cfg := promise.Config{Cluster: id(1), Generation: id(3)}
	s, err := promise.Open(ctx, disk, cfg)
	if err != nil {
		t.Fatal(err)
	}
	l := promise.Lineage{Cluster: id(1), Generation: id(3), Volume: id(0x20)}
	if st, err := s.Startup(ctx, l, nil, noGrant{}); err != nil || st != promise.StartupReady {
		t.Fatalf("startup %v %v", st, err)
	}
	p := newParticipant(t, OriginChoice, s, false)
	pr := promiseOf(predHash(t), 9, 2, 2)
	if r, err := p.Close(ctx, pr); err != nil || r.Answer != AnswerClosed {
		t.Fatalf("close %+v %v", r, err)
	}
	disk.Crash()
	again, err := promise.Open(ctx, disk, cfg)
	if err != nil {
		t.Fatal(err)
	}
	f, err := again.Floor(l)
	if err != nil {
		t.Fatal(err)
	}
	if e, tm := f.Effective(); e != 2 || tm != 2 || string(f.PromiseBytes) != string(body(t, pr)) {
		t.Fatalf("floor after crash (%d,%d)", e, tm)
	}
}

// Work is admitted only while the floor lets the predecessor act, whoever
// raised it; a floor that cannot judge yet refuses only until it can.
func TestAdmitAsksTheFloor(t *testing.T) {
	s := &store{}
	p := newParticipant(t, OriginChoice, s, false)
	for _, floor := range []error{promise.ErrClosed, promise.ErrIncomplete, promise.ErrQuarantined, promise.ErrFailed} {
		s.closed = floor
		if _, err := p.Admit(); !errors.Is(err, ErrGated) || !errors.Is(err, floor) {
			t.Fatalf("%v: %v", floor, err)
		}
	}
	s.closed = nil
	done, err := p.Admit()
	if err != nil {
		t.Fatal(err)
	}
	done()
	if err := p.Drain(t.Context()); err != nil {
		t.Fatal(err)
	}
}
