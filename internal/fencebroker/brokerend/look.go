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

// sight is what one look found: the open operations that this run can end, and what it has to leave, each with its guest.
type sight struct {
	can   []fencebroker.OpenOperation
	stays []error
}

// look is steps 1 and 2: the clock, the records and the plans. The error refuses the whole run: a clock, a store or a plans file
// that cannot be used. An obstacle of one guest is only in what stays. The broker ends by guest, so a guest is left
// alone as soon as one of its operations has an obstacle. broker-show says the same of a store.
func (e *end) look(s fencebroker.Reader) (sight, error) {
	if err := e.Synchronized(); err != nil {
		return sight{}, refusal(fmt.Errorf("clock: %w", err))
	}
	now := e.Clock.Now().Round(0)
	open, newest, err := fencebroker.OpenOperations(s, now)
	if err != nil {
		return sight{}, refusal(err)
	}
	raw, err := s.Get(fencebroker.AllowlistPath)
	if err != nil {
		return sight{}, refusal(err)
	}
	allow, err := codec.DecodeAllowlist(raw)
	if err != nil {
		return sight{}, refusal(err)
	}
	if err := errors.Join(e.clock(now, newest), fencebroker.CheckPlans(e.Plans, allow)); err != nil {
		return sight{}, refusal(err)
	}
	bad, stays := e.records(s, allow, open)
	found := sight{stays: stays}
	why := make([]error, len(open))
	alone := map[record.UUID]bool{}
	for i, o := range open {
		if why[i] = e.obstacle(o, bad[o.Target.VM]); why[i] != nil {
			alone[o.Target.VM] = true
		}
	}
	for i, o := range open {
		if !alone[o.Target.VM] {
			found.can = append(found.can, o)
			continue
		}
		if why[i] == nil {
			why[i] = errors.New("another operation of its guest must be left alone")
		}
		found.stays = append(found.stays, fmt.Errorf("%s operation %x of run %v stays open: %w", e.names[o.Target.VM], o.Request[:8], o.Run, why[i]))
	}
	return found, nil
}

// obstacle says why this run must not touch o.
func (e *end) obstacle(o fencebroker.OpenOperation, bad bool) error {
	switch {
	case bad:
		return errors.New("the records of its guest fail, or it could not be ended")
	case o.Obstacle() != "":
		return errors.New(o.Obstacle())
	case o.Exit:
		return o.Planned(e.Plans)
	}
	return nil
}

func (e *end) clock(now, newest time.Time) error {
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
func (e *end) records(s fencebroker.Reader, allow codec.Allowlist, open []fencebroker.OpenOperation) (bad map[record.UUID]bool, why []error) {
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
