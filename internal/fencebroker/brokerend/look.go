package brokerend

import (
	"errors"
	"fmt"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

func refusal(err error) error {
	hint := ""
	if errors.Is(err, fencebroker.ErrIncident) || errors.Is(err, fencebroker.ErrCorrupt) || errors.Is(err, fencebroker.ErrCopyDiffers) {
		hint = "; hfs-fence store-check says what is wrong"
	}
	return fmt.Errorf("%w: %w%s", ErrRefused, err, hint)
}

// Sight is what one look found: the open operations that this run can end, and what it has to leave, each with its guest.
type Sight struct {
	Open  []fencebroker.OpenOperation // all of them
	Can   []fencebroker.OpenOperation
	Stays []error
	// Waits are those of Stays whose exit is recorded without a stored proof, and which Ready did not let through.
	Waits []fencebroker.OpenOperation
}

// Watch looks at the store for one run of a broker process, again and again. The run that looks is the only one that may use it.
type Watch struct {
	Synchronized func() error
	Clock        fencebroker.Clock
	Plans        []fencebroker.Plan
	// Ready says of an operation whose exit is recorded without a stored proof that this run may make its broker ask for that
	// proof, which can end it for good. Nil is never.
	Ready func(fencebroker.OpenOperation) bool

	last   time.Time // the latest time that this run saw
	names  map[record.UUID]string
	failed map[record.UUID]error // guests whose operation the broker could not end: this run leaves them alone
}

// Name is the guest as the last look had it.
func (e *Watch) Name(vm record.UUID) string { return e.names[vm] }

// Fail has the run leave a guest alone from now on.
func (e *Watch) Fail(vm record.UUID, why error) { e.failed[vm] = why }

// Failed is why, nil if it does not.
func (e *Watch) Failed(vm record.UUID) error { return e.failed[vm] }

// Look is steps 1 and 2: the clock, the records and the plans. The error refuses the whole run: a clock, a store or a plans file
// that cannot be used. An obstacle of one guest is only in what stays. The broker ends by guest, so a guest is left
// alone as soon as one of its operations has an obstacle. broker-show says the same of a store.
func (e *Watch) Look(s fencebroker.Reader) (Sight, error) {
	if e.names == nil {
		e.names, e.failed = map[record.UUID]string{}, map[record.UUID]error{}
	}
	if err := e.Synchronized(); err != nil {
		return Sight{}, refusal(fmt.Errorf("clock: %w", err))
	}
	now := e.Clock.Now().Round(0)
	open, newest, err := fencebroker.OpenOperations(s, now)
	if err != nil {
		return Sight{}, refusal(err)
	}
	raw, err := s.Get(fencebroker.AllowlistPath)
	if err != nil {
		return Sight{}, refusal(err)
	}
	allow, err := codec.DecodeAllowlist(raw)
	if err != nil {
		return Sight{}, refusal(err)
	}
	if err := errors.Join(e.clock(now, newest), fencebroker.CheckPlans(e.Plans, allow)); err != nil {
		return Sight{}, refusal(err)
	}
	bad, stays := e.records(s, allow, open)
	found := Sight{Open: open, Stays: stays}
	why := make([]error, len(open))
	alone := map[record.UUID]bool{}
	for i, o := range open {
		waits := false
		if why[i], waits = e.obstacle(o, bad[o.Target.VM]); why[i] != nil {
			alone[o.Target.VM] = true
		}
		if waits {
			found.Waits = append(found.Waits, o)
		}
	}
	for i, o := range open {
		if !alone[o.Target.VM] {
			found.Can = append(found.Can, o)
			continue
		}
		if why[i] == nil {
			why[i] = errors.New("another operation of its guest must be left alone")
		}
		found.Stays = append(found.Stays, fmt.Errorf("%s operation %x of run %v stays open: %w", e.names[o.Target.VM], o.Request[:8], o.Run, why[i]))
	}
	return found, nil
}

// obstacle says why this run must not touch o, and whether documents could change that: waits is an exit that only lacks its proof and
// the word of Ready.
func (e *Watch) obstacle(o fencebroker.OpenOperation, bad bool) (why error, waits bool) {
	if bad {
		return errors.New("the records of its guest fail, or it could not be ended"), false
	}
	said := o.Obstacle()
	if o.Other == "" && o.Exit {
		if err := o.Planned(e.Plans); err != nil {
			return err, false
		}
		if said != "" && e.Ready != nil && e.Ready(o) {
			return nil, false
		}
	}
	if said != "" {
		return errors.New(said), o.Other == ""
	}
	return nil, false
}

func (e *Watch) clock(now, newest time.Time) error {
	if now.Before(newest) {
		return fmt.Errorf("clock: %s is behind the newest record of %s", now.UTC().Format(time.RFC3339), newest.UTC().Format(time.RFC3339))
	}
	if now.Before(e.last) {
		return fmt.Errorf("clock: it was set back during the run, from %s to %s", e.last.UTC().Format(time.RFC3339), now.UTC().Format(time.RFC3339))
	}
	e.last = now
	return nil
}

// records checks every enrolled guest and every other one with an open operation. It returns the guests that this run must
// leave alone and why.
func (e *Watch) records(s fencebroker.Reader, allow codec.Allowlist, open []fencebroker.OpenOperation) (bad map[record.UUID]bool, why []error) {
	bad = map[record.UUID]bool{}
	seen := map[record.UUID]bool{}
	check := func(vm record.UUID, name string) {
		if seen[vm] {
			return
		}
		seen[vm], e.names[vm] = true, name
		if err := errors.Join(fencebroker.CheckRecords(s, vm), e.failed[vm]); err != nil {
			bad[vm] = true
			why = append(why, fmt.Errorf("%s: %w", name, err))
		}
	}
	for _, t := range allow.Targets {
		check(t.VM, t.Name)
	}
	for _, o := range open {
		check(o.Target.VM, fmt.Sprintf("VM %v (not enrolled)", o.Target.VM))
	}
	return bad, why
}
