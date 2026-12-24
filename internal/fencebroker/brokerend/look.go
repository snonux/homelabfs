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

// look is steps 1 and 2: the clock, the records and the plans. It returns what is open, or everything that
// refuses. broker-show says the same of a store.
func (e *end) look(s fencebroker.Reader) ([]fencebroker.OpenOperation, error) {
	if err := e.Synchronized(); err != nil {
		return nil, refusal(fmt.Errorf("clock: %w", err))
	}
	now := e.Clock.Now().Round(0)
	open, newest, err := fencebroker.OpenOperations(s, now)
	if err != nil {
		return nil, refusal(err)
	}
	why := []error{e.clock(now, newest)}
	raw, err := s.Get(fencebroker.AllowlistPath)
	if err != nil {
		return nil, refusal(err)
	}
	allow, err := codec.DecodeAllowlist(raw)
	if err != nil {
		return nil, refusal(err)
	}
	why = append(why, fencebroker.CheckPlans(e.Plans, allow))
	why = append(why, e.records(s, allow, open)...)
	for _, o := range open {
		if err := ends(o, e.Plans); err != nil {
			why = append(why, fmt.Errorf("%s operation %x of run %v: %w", e.names[o.Target.VM], o.Request[:8], o.Run, err))
		}
	}
	if err := errors.Join(why...); err != nil {
		return nil, refusal(err)
	}
	return open, nil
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

// records checks every enrolled guest and every other one with an open operation.
func (e *end) records(s fencebroker.Reader, allow codec.Allowlist, open []fencebroker.OpenOperation) (why []error) {
	seen := map[record.UUID]bool{}
	check := func(vm record.UUID, name string) {
		if seen[vm] {
			return
		}
		seen[vm], e.names[vm] = true, name
		if err := fencebroker.CheckRecords(s, vm); err != nil {
			why = append(why, fmt.Errorf("%s: %w", name, err))
		}
	}
	for _, t := range allow.Targets {
		check(t.VM, t.Name)
	}
	for _, o := range open {
		check(o.Target.VM, fmt.Sprintf("VM %v (not enrolled)", o.Target.VM))
	}
	return why
}

// ends says why this command must not begin while o is open.
func ends(o fencebroker.OpenOperation, plans []fencebroker.Plan) error {
	switch {
	case o.Other != "":
		return fmt.Errorf("it was accepted under another %s", o.Other)
	case o.Exit && !o.Proof:
		return errors.New("its exit is recorded and its proof is not stored: a run would lose the proof, because there is no Authorizer yet")
	case o.Exit:
		return o.Planned(plans)
	}
	return nil
}
