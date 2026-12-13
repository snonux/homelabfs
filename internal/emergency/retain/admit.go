package retain

import (
	"errors"
	"fmt"
	"math/bits"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

// Errors of this package. Capacity refusals are *CapacityError values that
// wrap em.ErrStopWrites (admission) or ErrReserveExhausted (completion,
// recovery, retained and control charges).
var (
	ErrForecast         = errors.New("retain: completion forecast incomplete")
	ErrGated            = errors.New("retain: closure gated")
	ErrReserveExhausted = errors.New("retain: protected reserve exhausted")
	ErrTicket           = errors.New("retain: unknown or completed ticket")
	ErrScope            = errors.New("retain: closure or volume outside the budget scope")
	ErrArchive          = errors.New("retain: archive recovery set not verified")
	ErrObligation       = errors.New("retain: obligation missing or dropped")
	ErrNoCoverage       = errors.New("retain: stream outside the verified archive cut")
)

// CapacityError reports the bytes a refused charge needed: Required is the
// volume total the charge would reach, Available the bound it passed
// (stop_at for admission, stop_at+reserve otherwise).
type CapacityError struct {
	Closure, Volume     em.UUID
	Required, Available uint64
	Err                 error
}

func (e *CapacityError) Error() string {
	return fmt.Sprintf("%v: volume %x needs %d bytes, bound %d", e.Err, e.Volume, e.Required, e.Available)
}

func (e *CapacityError) Unwrap() error { return e.Err }

// Charge is one closure volume's worst-case completion forecast.
type Charge struct {
	Volume                             em.UUID
	Redo, Result, Checkpoint, Decision uint64
}

// Request asks to admit one mutation of Mutation bytes on Volume. Completion
// holds exactly one Charge for every volume of the closure.
type Request struct {
	Closure, Volume em.UUID
	Mutation        uint64
	Completion      []Charge
}

// Actual is the bytes completion actually wrote on one volume.
type Actual struct {
	Volume em.UUID
	Bytes  uint64
}

// Ticket names one admitted, not yet completed mutation.
type Ticket uint64

// VolumeState is a volume's accounting: Used bytes allocated (completed
// work and retained charges) and Held bytes reserved for admitted tickets.
type VolumeState struct {
	Used, Held uint64
}

type volState struct {
	budget     em.VolumeBudget
	used, held uint64
}

type ticket struct {
	closure em.UUID
	held    map[em.UUID]uint64
}

// Ledger is the stop-writes admission ledger of one emergency scope. It is
// not safe for concurrent use; the caller serializes it with its closure
// transitions.
type Ledger struct {
	budget   em.Budget
	closures map[em.UUID][]em.UUID
	vols     map[em.UUID]*volState
	control  uint64
	gated    map[em.UUID]string
	tickets  map[Ticket]*ticket
	next     Ticket
}

// NewLedger validates the budget against the scope (one entry per scope
// volume) and returns an empty ledger.
func NewLedger(b em.Budget, s em.Scope) (*Ledger, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	if err := b.Validate(); err != nil {
		return nil, err
	}
	if err := b.CheckScope(s); err != nil {
		return nil, err
	}
	l := &Ledger{budget: b, closures: map[em.UUID][]em.UUID{}, vols: map[em.UUID]*volState{},
		gated: map[em.UUID]string{}, tickets: map[Ticket]*ticket{}}
	for _, k := range s.Closures {
		l.closures[k.Closure] = append([]em.UUID(nil), k.Volumes...)
	}
	for _, v := range b.PerVolume {
		l.vols[v.Volume] = &volState{budget: v}
	}
	return l, nil
}

// Admit admits r or refuses it before any closure volume would pass
// stop_at. An incomplete forecast is an underestimate: it gates the
// closure. A gated closure admits nothing.
func (l *Ledger) Admit(r Request) (Ticket, error) {
	vols, ok := l.closures[r.Closure]
	if !ok || !contains(vols, r.Volume) {
		return 0, fmt.Errorf("%w: closure %x volume %x", ErrScope, r.Closure, r.Volume)
	}
	if why, gated := l.gated[r.Closure]; gated {
		return 0, fmt.Errorf("%w: %s", ErrGated, why)
	}
	if r.Mutation == 0 {
		return 0, fmt.Errorf("%w: zero-byte mutation", em.ErrValue)
	}
	need, err := forecast(vols, r)
	if err != nil {
		l.Gate(r.Closure, err.Error())
		return 0, err
	}
	for _, v := range vols {
		s := l.vols[v]
		total, ok := sum(s.used, s.held, need[v])
		if !ok || total > s.budget.StopAt {
			if !ok {
				total = ^uint64(0)
			}
			return 0, &CapacityError{Closure: r.Closure, Volume: v, Required: total, Available: s.budget.StopAt, Err: em.ErrStopWrites}
		}
	}
	for _, v := range vols {
		l.vols[v].held += need[v]
	}
	l.next++
	l.tickets[l.next] = &ticket{closure: r.Closure, held: need}
	return l.next, nil
}

// forecast returns the bytes r holds on every closure volume: its
// completion charge plus, on r.Volume, the mutation.
func forecast(vols []em.UUID, r Request) (map[em.UUID]uint64, error) {
	need := make(map[em.UUID]uint64, len(vols))
	for _, c := range r.Completion {
		if !contains(vols, c.Volume) {
			return nil, fmt.Errorf("%w: charge for volume %x outside the closure", ErrForecast, c.Volume)
		}
		if _, dup := need[c.Volume]; dup {
			return nil, fmt.Errorf("%w: two charges for volume %x", ErrForecast, c.Volume)
		}
		n, ok := sum(c.Redo, c.Result, c.Checkpoint, c.Decision)
		if c.Volume == r.Volume && ok {
			n, ok = sum(n, r.Mutation)
		}
		if !ok {
			return nil, fmt.Errorf("%w: charge for volume %x overflows", ErrForecast, c.Volume)
		}
		need[c.Volume] = n
	}
	if len(need) != len(vols) {
		return nil, fmt.Errorf("%w: %d charges for %d closure volumes", ErrForecast, len(need), len(vols))
	}
	return need, nil
}

// Complete finishes ticket t with the bytes actually written (volumes not
// listed wrote nothing). Completion may draw on the volume reserve; any
// overrun of the forecast gates the closure. An overrun past
// stop_at+reserve is refused with the required bytes, gates the closure
// and leaves the ticket outstanding: an accepted COMMIT is never aborted.
func (l *Ledger) Complete(t Ticket, actual []Actual) error {
	tk, ok := l.tickets[t]
	if !ok {
		return fmt.Errorf("%w: %d", ErrTicket, t)
	}
	got := make(map[em.UUID]uint64, len(actual))
	for _, a := range actual {
		if _, in := tk.held[a.Volume]; !in {
			return fmt.Errorf("%w: actual bytes for volume %x outside the closure", em.ErrValue, a.Volume)
		}
		if _, dup := got[a.Volume]; dup {
			return fmt.Errorf("%w: two actuals for volume %x", em.ErrValue, a.Volume)
		}
		got[a.Volume] = a.Bytes
	}
	var overrun uint64
	vols := l.closures[tk.closure]
	for _, v := range vols {
		held, s := tk.held[v], l.vols[v]
		total, ok := sum(s.used, s.held-held, got[v])
		if bound := s.budget.StopAt + s.budget.Reserve; !ok || total > bound {
			l.Gate(tk.closure, fmt.Sprintf("completion of ticket %d needs %d bytes on volume %x", t, total, v))
			return &CapacityError{Closure: tk.closure, Volume: v, Required: total, Available: bound, Err: ErrReserveExhausted}
		}
		if got[v] > held {
			overrun += got[v] - held
		}
	}
	for _, v := range vols {
		l.vols[v].used += got[v]
		l.vols[v].held -= tk.held[v]
	}
	delete(l.tickets, t)
	if overrun > 0 {
		l.Gate(tk.closure, fmt.Sprintf("completion of ticket %d overran its forecast by %d bytes", t, overrun))
	}
	return nil
}

// ChargeRetained records n bytes that stay charged to volume v whatever
// happens: snapshot holds, failed resources, encrypted export staging and
// outer replication growth. The charge is a fact and is always recorded;
// past stop_at it stops admission, past stop_at+reserve it also gates the
// closure and returns ErrReserveExhausted.
func (l *Ledger) ChargeRetained(v em.UUID, n uint64) error {
	s, closure, err := l.volume(v, n)
	if err != nil {
		return err
	}
	used, ok := sum(s.used, n)
	if !ok {
		return fmt.Errorf("%w: retained charge on volume %x", em.ErrOverflow, v)
	}
	s.used = used
	if total, _ := sum(s.used, s.held); total > s.budget.StopAt+s.budget.Reserve {
		l.Gate(closure, fmt.Sprintf("retained charges need %d bytes on volume %x", total, v))
		return &CapacityError{Closure: closure, Volume: v, Required: total, Available: s.budget.StopAt + s.budget.Reserve, Err: ErrReserveExhausted}
	}
	return nil
}

// ChargeRecovery admits n bytes of recovery work on volume v inside its
// protected reserve, never past stop_at+reserve.
func (l *Ledger) ChargeRecovery(v em.UUID, n uint64) error {
	s, closure, err := l.volume(v, n)
	if err != nil {
		return err
	}
	total, ok := sum(s.used, s.held, n)
	if bound := s.budget.StopAt + s.budget.Reserve; !ok || total > bound {
		return &CapacityError{Closure: closure, Volume: v, Required: total, Available: bound, Err: ErrReserveExhausted}
	}
	s.used = total - s.held
	return nil
}

// ChargeControl admits n bytes of emergency control or exit records against
// Budget.ReserveBytes, which workload admission never uses.
func (l *Ledger) ChargeControl(n uint64) error {
	total, ok := sum(l.control, n)
	if !ok || total > l.budget.ReserveBytes {
		return fmt.Errorf("%w: control needs %d bytes, reserve %d", ErrReserveExhausted, total, l.budget.ReserveBytes)
	}
	l.control = total
	return nil
}

// Release gives back n bytes that a verified trim reclaimed on volume v.
func (l *Ledger) Release(v em.UUID, n uint64) error {
	s, _, err := l.volume(v, n)
	if err != nil {
		return err
	}
	if n > s.used {
		return fmt.Errorf("%w: release of %d bytes, %d used on volume %x", em.ErrValue, n, s.used, v)
	}
	s.used -= n
	return nil
}

func (l *Ledger) volume(v em.UUID, n uint64) (*volState, em.UUID, error) {
	s, ok := l.vols[v]
	if !ok {
		return nil, em.UUID{}, fmt.Errorf("%w: volume %x", ErrScope, v)
	}
	if n == 0 {
		return nil, em.UUID{}, fmt.Errorf("%w: zero-byte charge", em.ErrValue)
	}
	for k, vols := range l.closures {
		if contains(vols, v) {
			return s, k, nil
		}
	}
	return s, em.UUID{}, nil
}

// Gate stops admission to the closure: threshold uncertainty, a sync
// failure or an underestimated completion cost. Accepted work still
// completes. Only an explicit Ungate after reconciliation reopens it.
func (l *Ledger) Gate(closure em.UUID, reason string) {
	if _, gated := l.gated[closure]; !gated {
		l.gated[closure] = reason
	}
}

// Ungate reopens admission to the closure.
func (l *Ledger) Ungate(closure em.UUID) { delete(l.gated, closure) }

// Gated returns why the closure is gated, or "".
func (l *Ledger) Gated(closure em.UUID) string { return l.gated[closure] }

// Outstanding returns the number of admitted tickets not yet completed.
func (l *Ledger) Outstanding() int { return len(l.tickets) }

// Volume returns the accounting of volume v (zero for an unknown volume).
func (l *Ledger) Volume(v em.UUID) VolumeState {
	if s, ok := l.vols[v]; ok {
		return VolumeState{Used: s.used, Held: s.held}
	}
	return VolumeState{}
}

func contains(set []em.UUID, v em.UUID) bool {
	for _, x := range set {
		if x == v {
			return true
		}
	}
	return false
}

// sum adds without overflow; ok is false on overflow.
func sum(xs ...uint64) (uint64, bool) {
	var total, carry uint64
	for _, x := range xs {
		total, carry = bits.Add64(total, x, 0)
		if carry != 0 {
			return 0, false
		}
	}
	return total, true
}
