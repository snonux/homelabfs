package brokershow

import (
	"slices"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// launches shows for each guest which of its launches a broker could prove over, so that a person knows before takeover-start whether
// --stops-recorded is true. The look of that command asks no broker.
func (r *report) launches(s fencebroker.Reader, allow codec.Allowlist, kernel func() (fencebroker.Kernel, error), open []fencebroker.OpenOperation, refused map[record.UUID]bool) {
	r.kernel(kernel)
	for _, t := range allow.Targets {
		if refused[t.VM] {
			r.line("launches", "%s not looked at, as its records fail", t.Name)
			continue
		}
		all, err := fencebroker.Launches(s, t.VM, kernel)
		switch {
		case err != nil:
			r.line("launches", "%s FAIL: %v", t.Name, err)
			refused[t.VM] = true
		case len(all) == 0:
			r.line("launches", "%s: no start and no stop is recorded. If it was started again, --stops-recorded is NOT true", t.Name)
		default:
			r.guest(t.Name, all, slices.ContainsFunc(open, func(o fencebroker.OpenOperation) bool { return o.Target.VM == t.VM }))
		}
	}
	r.line("", "a launch that is not in this list is not proven. The broker also asks the inventory and the host, which were not looked at")
}

func (r *report) kernel(kernel func() (fencebroker.Kernel, error)) {
	if kernel == nil {
		r.line("kernel", "not looked at: what follows holds if the host is still in the boot of the newest start")
		return
	}
	now, err := kernel()
	if err != nil {
		r.line("kernel", "it does not say which machine and boot this is, so a broker here proves no later start: %v", err)
		return
	}
	r.line("kernel", "this is boot %v", now.Boot)
}

// guest: all launches but the last one of a guest have to be over. That one can be stopped, or the pair lives in it.
func (r *report) guest(name string, all []fencebroker.PastLaunch, busy bool) {
	last := 0
	for i, l := range all {
		if l.Audit >= all[last].Audit {
			last = i
		}
	}
	open, cold := 0, 0
	for i, l := range all {
		switch {
		case i == last:
		case l.End == fencebroker.EndNone:
			open++
		case l.End == fencebroker.EndHostBoot:
			cold++
		}
	}
	r.headline(name, all, last, busy, open, cold)
	for i, l := range all {
		r.launch(l, i == last)
	}
}

// headline says no more of the flag than the list knows: a guard from before the records of a start left none, and the broker proves no such launch.
func (r *report) headline(name string, all []fencebroker.PastLaunch, last int, busy bool, open, cold int) {
	twice := all[last].Starts > 1 && all[last].End != fencebroker.EndStop
	switch {
	case busy:
		r.line("launches", "%s: --stops-recorded is NOT true: the broker answers nothing about this guest before its open operation has ended", name)
	case open > 0:
		r.line("launches", "%s: --stops-recorded is NOT true: the end of %d of the %d before the last is not proven", name, open, len(all)-1)
	case cold > 0:
		r.line("launches", "%s: --stops-recorded is NOT true: the end of %d of the %d before the last is proven only at a cold start (--cold)", name, cold, len(all)-1)
	case twice:
		r.line("launches", "%s: --stops-recorded is NOT true: the last launch was started %d times, and only the last run of it can be stopped", name, all[last].Starts)
	case len(all) == 1:
		r.line("launches", "%s: no earlier launch is recorded. If there was one, --stops-recorded is NOT true", name)
	default:
		r.line("launches", "%s: each of the %d listed before the last is over. --stops-recorded is true only if no other one ever ran", name, len(all)-1)
	}
}

func (r *report) launch(l fencebroker.PastLaunch, last bool) {
	if l.Audit == 0 {
		r.line("", "launch %v, no start recorded", l.Launch.Launch)
	} else {
		r.line("", "launch %v, start in audit %d, boot %v", l.Launch.Launch, l.Audit, l.Boot)
	}
	switch {
	case l.End == fencebroker.EndStop:
		r.line("", "  over: its stop is recorded")
	case l.End == fencebroker.EndLaterStart:
		r.line("", "  over: audit %d records the later start of launch %v", l.Next, l.By.Launch)
	case l.End == fencebroker.EndHostBoot:
		r.line("", "  over only for a cold start: the host started again since")
	case last:
		r.line("", "  the last one: it can run. A stop by the broker or a start in another launch ends it")
	default:
		r.line("", "  NOT proven: %v", l.Why)
	}
	if l.Starts > 1 && l.End == fencebroker.EndNone {
		r.line("", "  started %d times: nothing proves that the runs before the last one of it are over", l.Starts)
	}
}
