package retain

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"testing"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/retention"
)

// E04 (docs/spec/Emergency.md, "Planned validation and interruption
// outcomes"): capacity pressure or survivor disk loss. The survivor S serves
// closure K (volumes A and B) alone; O is offline and B is barred. Clients
// keep sending mutations; the ledger decides admission; accepted work
// completes (sometimes overrunning its forecast into the reserve); archive
// attempts with injected faults compete with good ones; only a completely
// verified archive trims. At the end the survivor loses its disk.
const (
	e04Steps   = 1500
	e04StopAt  = 4000
	e04Reserve = 600
)

// e04Faults are the archive failures injected; "" is a good archive.
var e04Faults = []string{"", "", "truncated", "corrupt", "hold", "key", "unpinned", "failopen"}

type e04Sim struct {
	t   *testing.T
	rng *rand.Rand
	l   *Ledger

	// Bug switches for the negative test.
	bypassLedger, trimUnverified bool
	failure                      string

	tickets   []Ticket
	forecast  map[Ticket]uint64 // per-volume forecast bytes of each ticket
	accepted  int
	completed int
	refused   int
	tail      uint64             // committed frames per volume
	frameSize map[uint64]uint64  // bytes of each committed frame (per volume)
	trimmed   map[em.UUID]uint64 // frames reclaimed through, per volume
	verified  []Verified
	obl       []em.Obligation
	sawStop   bool
	sawResume bool
	badTrims  int
}

func newE04Sim(t *testing.T, seed uint64) *e04Sim {
	b := budget(e04StopAt, e04Reserve)
	l, err := NewLedger(b, scope())
	if err != nil {
		t.Fatal(err)
	}
	return &e04Sim{t: t, rng: rand.New(rand.NewPCG(seed, seed^0xe04)), l: l, forecast: map[Ticket]uint64{},
		frameSize: map[uint64]uint64{}, trimmed: map[em.UUID]uint64{}, obl: obligations()}
}

func (s *e04Sim) fail(format string, args ...any) {
	if s.failure == "" {
		s.failure = fmt.Sprintf(format, args...)
	}
}

func (s *e04Sim) run() {
	for i := 0; i < e04Steps && s.failure == ""; i++ {
		switch r := s.rng.IntN(10); {
		case r < 5:
			s.mutate()
		case r < 8:
			s.complete()
		default:
			s.archive()
		}
		s.checkInvariants()
	}
	for len(s.tickets) > 0 && s.failure == "" {
		s.complete()
	}
}

func (s *e04Sim) mutate() {
	m, f := uint64(1+s.rng.IntN(60)), uint64(1+s.rng.IntN(40))
	stoppedBefore := s.sawStop && s.refused > 0
	if s.bypassLedger {
		tk := Ticket(1000000 + s.accepted)
		s.tickets, s.forecast[tk] = append(s.tickets, tk), m+f
		s.accepted++
		return
	}
	tk, err := s.l.Admit(Request{Closure: closureK, Volume: volA, Mutation: m,
		Completion: []Charge{{Volume: volA, Redo: f, Result: 0}, {Volume: volB, Decision: m + f}}})
	var ce *CapacityError
	switch {
	case err == nil:
		s.tickets, s.forecast[tk] = append(s.tickets, tk), m+f
		s.accepted++
		if stoppedBefore {
			s.sawResume = true
		}
	case errors.As(err, &ce) && errors.Is(err, em.ErrStopWrites):
		s.refused, s.sawStop = s.refused+1, true
	case errors.Is(err, ErrGated):
		s.refused++
	default:
		s.fail("admit: unexpected %v", err)
	}
}

// complete finishes the oldest ticket; one in eight overruns its forecast.
func (s *e04Sim) complete() {
	if len(s.tickets) == 0 {
		return
	}
	tk := s.tickets[0]
	actual := s.forecast[tk]
	if s.rng.IntN(8) == 0 {
		actual += uint64(1 + s.rng.IntN(5))
	}
	if !s.bypassLedger {
		err := s.l.Complete(tk, []Actual{{Volume: volA, Bytes: actual}, {Volume: volB, Bytes: actual}})
		if errors.Is(err, ErrReserveExhausted) {
			return // stays outstanding; retried later
		}
		if err != nil {
			s.fail("complete %d: %v", tk, err)
			return
		}
		if s.l.Gated(closureK) != "" {
			s.l.Ungate(closureK) // operator reconciled the reported overrun
		}
	}
	s.tickets = s.tickets[1:]
	s.completed++
	s.tail++
	s.frameSize[s.tail] = actual
}

func (s *e04Sim) archive() {
	if s.tail == 0 || s.tail == min(s.trimmed[volA], s.trimmed[volB]) {
		return
	}
	fault := e04Faults[s.rng.IntN(len(e04Faults))]
	f := newArchiveFixture(s.t, s.tail)
	n := Need{Closure: closure(), Obligations: []em.Obligation{s.obl[1], s.obl[2]}}
	switch fault {
	case "truncated":
		f.dest.truncated = true
	case "corrupt":
		f.dest.files[fill(0x5a)] = []byte("frames of Z")
	case "hold":
		f.dest.holds[holdH] = false
	case "key":
		f.dest.keys[keyK] = false
	case "unpinned":
		f.archive.Obligations = []em.UUID{nodeO}
	case "failopen":
		f.dest.failOpen = true
	}
	set := f.set(s.t)
	verify := func(ctx context.Context) (Verified, error) { return VerifyArchive(ctx, profile(), set, n, f.dest) }
	for _, vol := range []em.UUID{volA, volB} {
		cfg := trimConfig(&fakeLeaser{})
		cfg.OwnStream, cfg.TargetStream = stream(vol), stream(vol)
		trimmer := s.trimmer(vol, fault)
		if s.trimUnverified && fault != "" { // bug: the executor runs without the gate
			cfg.Through = s.tail
			_, _ = trimmer(context.Background(), cfg)
			continue
		}
		_, err := (Gate{Trimmer: trimmer}).Trim(context.Background(), cfg, TrimRequest{Verify: verify, Offline: []em.UUID{nodeO, nodeB}})
		if fault == "" && err != nil {
			s.fail("good archive did not trim: %v", err)
		}
	}
	if fault == "" {
		v, err := verify(context.Background())
		if err != nil {
			s.fail("good archive: %v", err)
		}
		s.verified = append(s.verified, v)
	}
}

// trimmer reclaims frames of vol through cfg.Through and gives their bytes
// back to the ledger; the oracle counts trims of faulty archives.
func (s *e04Sim) trimmer(vol em.UUID, fault string) func(context.Context, retention.TrimConfig) (retention.TrimResult, error) {
	return func(_ context.Context, cfg retention.TrimConfig) (retention.TrimResult, error) {
		if fault != "" {
			s.badTrims++
		}
		var n uint64
		for seq := s.trimmed[vol] + 1; seq <= cfg.Through; seq++ {
			n += s.frameSize[seq]
		}
		if n > 0 && !s.bypassLedger {
			if err := s.l.Release(vol, n); err != nil {
				s.fail("release %v", err)
			}
		}
		s.trimmed[vol] = max(s.trimmed[vol], cfg.Through)
		return retention.TrimResult{Through: cfg.Through}, nil
	}
}

func (s *e04Sim) checkInvariants() {
	for _, vol := range []em.UUID{volA, volB} {
		v := s.l.Volume(vol)
		if v.Used+v.Held > e04StopAt+e04Reserve {
			s.fail("volume %x used %d held %d past the reserve", vol[:1], v.Used, v.Held)
		}
	}
	if s.bypassLedger && len(s.tickets) > 0 {
		var held uint64
		for _, tk := range s.tickets {
			held += s.forecast[tk]
		}
		if held > e04StopAt {
			s.fail("admitted %d bytes past stop_at", held)
		}
	}
	if s.badTrims > 0 {
		s.fail("a faulty archive trimmed")
	}
	if err := CheckCarry(obligations(), s.obl); err != nil {
		s.fail("obligation dropped: %v", err)
	}
	if err := CheckObligations(closure(), assigned(), s.obl, em.Minor21); err != nil {
		s.fail("obligations: %v", err)
	}
}

func (s *e04Sim) checkEnd() {
	if s.failure != "" {
		return
	}
	if s.accepted != s.completed || s.l.Outstanding() != 0 {
		s.fail("accepted %d, completed %d, outstanding %d: an accepted outcome was lost", s.accepted, s.completed, s.l.Outstanding())
	}
	if !s.sawStop || !s.sawResume || len(s.verified) == 0 {
		s.fail("coverage: stop %v resume %v verified archives %d", s.sawStop, s.sawResume, len(s.verified))
	}
	// Survivor disk loss: only a verified external cut recovers; writes
	// after it have one-copy exposure; without one the closure stays
	// unavailable for an explicit loss choice.
	out := AfterDiskLoss(closure(), s.verified)
	if out.Unavailable || len(out.Candidates) == 0 {
		s.fail("verified external cut not offered after disk loss: %+v", out)
	}
	for _, c := range out.Candidates {
		if c.Through[stream(volA)] > s.tail || !c.Independent {
			s.fail("candidate cut %d past tail %d or not independent", c.Through[stream(volA)], s.tail)
		}
	}
	if out := AfterDiskLoss(closure(), nil); !out.Unavailable {
		s.fail("disk loss without an external set recovered: %+v", out)
	}
}

func TestE04Sim(t *testing.T) {
	for seed := uint64(1); seed <= 12; seed++ {
		s := newE04Sim(t, seed)
		s.run()
		s.checkEnd()
		if s.failure != "" {
			t.Fatalf("seed %d: %s", seed, s.failure)
		}
		t.Logf("seed %d: accepted %d refused %d archives %d trimmed through %d of %d", seed, s.accepted, s.refused, len(s.verified), s.trimmed[volA], s.tail)
	}
}

// TestE04SimNegative: the oracle catches admission without the ledger and a
// trim of an unverified archive.
func TestE04SimNegative(t *testing.T) {
	for _, bug := range []string{"bypass ledger", "trim unverified"} {
		caught := false
		for seed := uint64(1); seed <= 12 && !caught; seed++ {
			s := newE04Sim(t, seed)
			s.bypassLedger = bug == "bypass ledger"
			s.trimUnverified = bug == "trim unverified"
			s.run()
			s.checkEnd()
			caught = s.failure != ""
		}
		if !caught {
			t.Fatalf("%s: oracle missed the bug", bug)
		}
	}
}
