package emergency

import "fmt"

// VolumeBudget = volume:uuid || ceiling:u64 || stop_at:u64 || reserve:u64.
// Zero never means unlimited: a zero ceiling admits no bytes.
type VolumeBudget struct {
	Volume  UUID
	Ceiling uint64
	StopAt  uint64
	Reserve uint64
}

// Validate enforces a nonzero volume and stop_at+reserve <= ceiling without
// overflow.
func (v VolumeBudget) Validate() error {
	if err := requireUUID("budget volume", v.Volume); err != nil {
		return err
	}
	sum, err := checkedAdd(v.StopAt, v.Reserve)
	if err != nil {
		return fmt.Errorf("%w: stop_at+reserve for %x", ErrOverflow, v.Volume)
	}
	if sum > v.Ceiling {
		return fmt.Errorf("%w: stop_at+reserve %d > ceiling %d", ErrBudget, sum, v.Ceiling)
	}
	return nil
}

// Charge adds n nonzero bytes to used and returns the new total. It fails
// with ErrStopWrites once the total would pass stop_at; the reserve above
// stop_at stays available only to recovery work outside this charge path.
// Precondition: v passed Validate (Budget.Validate checks every entry).
// Charge checks only stop_at, which a valid entry keeps within the ceiling.
func (v VolumeBudget) Charge(used, n uint64) (uint64, error) {
	if n == 0 {
		return used, fmt.Errorf("%w: zero-byte charge", ErrValue)
	}
	total, err := checkedAdd(used, n)
	if err != nil {
		return used, err
	}
	if total > v.StopAt {
		return used, fmt.Errorf("%w: %d > stop_at %d", ErrStopWrites, total, v.StopAt)
	}
	return total, nil
}

// Budget = total_bytes:u64 || per_volume:array<VolumeBudget> ||
// reserve_bytes:u64 || queue_bytes:u64 || graph_bytes:u64 ||
// archive_bytes:u64 || staging_bytes:u64 || deadline:Time.
type Budget struct {
	TotalBytes   uint64
	PerVolume    []VolumeBudget
	ReserveBytes uint64
	QueueBytes   uint64
	GraphBytes   uint64
	ArchiveBytes uint64
	StagingBytes uint64
	Deadline     Time
}

// Validate enforces the Budget rules of Emergency-format.md l.388-390 and
// the EM02 decisions at the end of that file: per-volume entries are sorted unique
// by volume (1..4096), graph_bytes is at most 64 MiB, and the sum of every
// volume ceiling and the five global charges fits total_bytes without
// overflow.
func (b Budget) Validate() error {
	if len(b.PerVolume) == 0 || len(b.PerVolume) > MaxArray {
		return fmt.Errorf("%w: %d per-volume budgets", ErrBound, len(b.PerVolume))
	}
	if err := b.Deadline.Validate(); err != nil {
		return err
	}
	if b.GraphBytes > MaxGraphBytes {
		return fmt.Errorf("%w: graph_bytes %d", ErrBound, b.GraphBytes)
	}
	keys := make([][]byte, len(b.PerVolume))
	var sum uint64
	for i, v := range b.PerVolume {
		if err := v.Validate(); err != nil {
			return err
		}
		keys[i] = append([]byte(nil), v.Volume[:]...)
		var err error
		if sum, err = checkedAdd(sum, v.Ceiling); err != nil {
			return fmt.Errorf("%w: volume ceilings", ErrOverflow)
		}
	}
	if err := checkSet(keys, keys); err != nil {
		return err
	}
	for _, c := range []uint64{b.ReserveBytes, b.QueueBytes, b.GraphBytes, b.ArchiveBytes, b.StagingBytes} {
		var err error
		if sum, err = checkedAdd(sum, c); err != nil {
			return fmt.Errorf("%w: budget charges", ErrOverflow)
		}
	}
	if sum > b.TotalBytes {
		return fmt.Errorf("%w: charges %d > total %d", ErrBudget, sum, b.TotalBytes)
	}
	return nil
}

// CheckScope requires exactly one per-volume entry for every scope volume:
// each closure volume and each deliberately unavailable volume. An
// unavailable volume admits no writes, so its entry has a zero ceiling
// (and therefore zero stop_at and reserve). s must be a validated Scope.
func (b Budget) CheckScope(s Scope) error {
	unavailable := make(map[UUID]bool, len(s.Unavailable))
	for _, v := range s.Unavailable {
		unavailable[v] = true
	}
	closure := s.Volumes()
	if len(b.PerVolume) != len(closure)+len(unavailable) {
		return fmt.Errorf("%w: %d per-volume budgets for %d scope volumes",
			ErrBudget, len(b.PerVolume), len(closure)+len(unavailable))
	}
	for _, v := range b.PerVolume {
		switch {
		case closure[v.Volume]:
		case unavailable[v.Volume] && v.Ceiling == 0:
		case unavailable[v.Volume]:
			return fmt.Errorf("%w: unavailable volume %x has ceiling %d", ErrBudget, v.Volume, v.Ceiling)
		default:
			return fmt.Errorf("%w: budget for non-scope volume %x", ErrBudget, v.Volume)
		}
	}
	return nil
}

func (w *writer) budget(b Budget) {
	w.u64(b.TotalBytes)
	w.u32(uint32(len(b.PerVolume)))
	for _, v := range b.PerVolume {
		w.uuid(v.Volume)
		w.u64(v.Ceiling)
		w.u64(v.StopAt)
		w.u64(v.Reserve)
	}
	w.u64(b.ReserveBytes)
	w.u64(b.QueueBytes)
	w.u64(b.GraphBytes)
	w.u64(b.ArchiveBytes)
	w.u64(b.StagingBytes)
	w.time(b.Deadline)
}

func (r *reader) budget() Budget {
	b := Budget{TotalBytes: r.u64()}
	if n := r.count(MaxArray, uuidLen+24); n > 0 {
		b.PerVolume = make([]VolumeBudget, n)
		for i := range b.PerVolume {
			b.PerVolume[i] = VolumeBudget{Volume: r.uuid(), Ceiling: r.u64(), StopAt: r.u64(), Reserve: r.u64()}
		}
	}
	b.ReserveBytes, b.QueueBytes, b.GraphBytes = r.u64(), r.u64(), r.u64()
	b.ArchiveBytes, b.StagingBytes = r.u64(), r.u64()
	b.Deadline = r.time()
	return b
}
