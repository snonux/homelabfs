// Package brokershow is the first slice of the broker process (mb5 step 8,
// docs/design/Takeover-in-the-daemon.md): it shows what a run would find and do. It takes no
// lock, opens no key, makes no Broker and writes nothing.
package brokershow

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Status is the exit status of the command, as an error. Without one it is 0: nothing is
// open and nothing is wrong. 1 is every other error, and 2 is that of a Go panic.
type Status int

const (
	// StatusOpen: an operation is open, or the clock is behind the records.
	StatusOpen Status = 3
	// StatusRecords: records are damaged, contradict each other or are of a newer build.
	StatusRecords Status = 4
	// StatusCopy: the store and its copy differ, so nothing could be listed.
	StatusCopy Status = 5
)

func (s Status) Error() string {
	switch s {
	case StatusOpen:
		return "an operation is open or the clock is behind; nothing was changed"
	case StatusRecords:
		return "the records are damaged, contradict each other or are of a newer build; nothing was changed"
	case StatusCopy:
		return "the store and its copy differ; nothing was changed"
	}
	return fmt.Sprintf("status %d", int(s))
}

// ExitCode is the exit status of the command.
func (s Status) ExitCode() int { return int(s) }

const storeCheck = "hfs-fence store-check says what is wrong. It counts only with the broker stopped"

type report struct {
	out io.Writer
	err error // of the first write that failed
}

// line prints one. A value can hold the text of a record, which whoever wrote the store chose: with a line end or a control byte in it, it is quoted, so that it
// cannot write a line of its own.
func (r *report) line(what, format string, a ...any) {
	for i, v := range a {
		if s := fmt.Sprint(v); strings.ContainsFunc(s, func(c rune) bool { return !strconv.IsPrint(c) }) {
			a[i] = strconv.Quote(s)
		}
	}
	if r.err == nil {
		_, r.err = fmt.Fprintf(r.out, "%-10s  %s\n", what, fmt.Sprintf(format, a...))
	}
}

// Show prints what read returns and what a run of the broker would do with it. read
// must be filestore.Read, which compares the copy. now is asked after the read: a broker may have
// written meanwhile, and that record must not look newer than the time. kernel says which machine and boot this is, as a broker here would be
// told; nil is not known. The error is a Status, that of read, or that of out.
func Show(out io.Writer, read func() (fencebroker.Reader, error), now func() time.Time, kernel func() (fencebroker.Kernel, error)) error {
	r := &report{out: out}
	status, err := r.show(read, now, kernel)
	if r.err != nil {
		return r.err
	}
	if err != nil {
		return err
	}
	if status != 0 {
		return status
	}
	return nil
}

func (r *report) show(read func() (fencebroker.Reader, error), clock func() time.Time, kernel func() (fencebroker.Kernel, error)) (Status, error) {
	s, err := read()
	now := clock()
	switch {
	case errors.Is(err, fencebroker.ErrCopyDiffers):
		r.line("INCIDENT", "%v", err)
		r.line("", "nothing can be listed. %s", storeCheck)
		return StatusCopy, nil
	case refusesRecords(err):
		return r.damaged(err), nil
	case err != nil:
		return 0, err
	}
	raw, err := s.Get(fencebroker.AllowlistPath)
	if err != nil {
		return 0, err
	}
	allow, err := codec.DecodeAllowlist(raw)
	if err != nil {
		return r.damaged(fmt.Errorf("allowlist: %w", err)), nil
	}
	open, newest, err := fencebroker.OpenOperations(s, now)
	if err != nil {
		return r.damaged(err), nil
	}
	status := r.clock(now, newest)
	names, refused := r.guests(s, allow, open)
	r.line("inventory", "not looked at")
	r.line("Authorizer", "not looked at")
	for _, o := range open {
		status = StatusOpen
		r.operation(names[o.Target.VM], o, refused[o.Target.VM])
	}
	if len(open) == 0 {
		r.line("open", "nothing")
	}
	r.start(now.Before(newest), refused, open)
	r.launches(s, allow, kernel, open, refused)
	if len(refused) > 0 {
		r.line("", "%s", storeCheck)
		status = StatusRecords
	}
	return status, nil
}

// guests checks the records of each enrolled guest and of each other one that has an open operation. It returns
// their names and those whose records fail.
func (r *report) guests(s fencebroker.Reader, allow codec.Allowlist, open []fencebroker.OpenOperation) (names map[record.UUID]string, refused map[record.UUID]bool) {
	names, refused = map[record.UUID]string{}, map[record.UUID]bool{}
	check := func(vm record.UUID, name string) {
		if names[vm] != "" {
			return
		}
		names[vm] = name
		if err := fencebroker.CheckRecords(s, vm); err != nil {
			refused[vm] = true
			r.line("records", "%s FAIL: %v", name, err)
			return
		}
		r.line("records", "%s ok", name)
	}
	for _, t := range allow.Targets {
		check(t.VM, t.Name)
	}
	for _, o := range open {
		check(o.Target.VM, fmt.Sprintf("VM %v (not enrolled)", o.Target.VM))
	}
	return names, refused
}

// start says whether a run would start at all, and what it would leave. What is said of an operation is for a run that does.
func (r *report) start(behind bool, refused map[record.UUID]bool, open []fencebroker.OpenOperation) {
	if behind {
		r.line("a run", "would refuse to start: the clock is behind the records")
		return
	}
	var why []string
	can := 0
	if len(refused) > 0 {
		why = append(why, "records fail")
	}
	alone := maps.Clone(refused) // a run leaves a guest alone as soon as one of its operations has an obstacle
	for _, o := range open {
		said := o.Obstacle()
		if refused[o.Target.VM] || said == "" {
			continue
		}
		alone[o.Target.VM] = true
		if !slices.Contains(why, said) {
			why = append(why, said)
		}
	}
	for _, o := range open {
		if !alone[o.Target.VM] {
			can++
		}
	}
	switch {
	case len(why) == 0:
		r.line("a run", "would start, if the kernel calls the clock synchronized")
	case can == 0:
		r.line("a run", "would refuse to start: %s", strings.Join(why, "; "))
	default:
		r.line("a run", "would start, if the kernel calls the clock synchronized, and end %d of %d. It would leave the rest: %s", can, len(open), strings.Join(why, "; "))
	}
}

func refusesRecords(err error) bool {
	return errors.Is(err, fencebroker.ErrIncident) || errors.Is(err, fencebroker.ErrCorrupt) || errors.Is(err, fencebroker.ErrNewer)
}

func (r *report) damaged(err error) Status {
	r.line("records", "FAIL: %v", err)
	r.line("", "nothing can be listed. %s", storeCheck)
	return StatusRecords
}

func (r *report) clock(now, newest time.Time) Status {
	r.line("clock", "%s here; whether the kernel calls it synchronized was not looked at", stamp(now))
	if newest.IsZero() {
		return 0
	}
	if !now.Before(newest) {
		r.line("", "the newest record is of %s", stamp(newest))
		return 0
	}
	r.line("", "it is BEHIND the newest record of %s", stamp(newest))
	return StatusOpen
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// other says what an operation was accepted under that this store or this build does not have, and what helps.
func (r *report) other(what string) {
	if what == fencebroker.OtherAllowlist || what == fencebroker.OtherBoth {
		r.line("", "it was accepted under ANOTHER allowlist than that of this store: put the old allowlist back")
	}
	if what == fencebroker.OtherPolicy || what == fencebroker.OtherBoth {
		r.line("", "it was accepted under ANOTHER policy than that of this build: end it with the build that accepted it")
	}
}

func (r *report) operation(name string, o fencebroker.OpenOperation, refused bool) {
	r.line("open", "%s operation %x of run %v, %v", name, o.Request[:8], o.Run, o.Step)
	r.line("", "launch %v, stops counted: %d", o.Target.Launch.Launch, o.Attempts)
	if !o.Started.IsZero() {
		r.line("", "started %s, %v left", stamp(o.Started), o.Left.Truncate(time.Second))
	}
	r.other(o.Other)
	switch {
	case refused:
		r.line("", "no run can end it while the records of the guest fail")
	case o.Exit && o.Other != "":
		r.line("", "the end of the guest is recorded. No run of this build over this store can end it, whatever the plan")
	case o.Proof:
		r.line("", "the proof is stored, only the last step is missing. A run completes it with the plan of")
		r.line("", "run %v, recovery %v, and needs nothing else for it", o.Run, o.Recovery)
	case o.Exit:
		r.line("", "the end of the guest is recorded, its proof is missing. It needs an Authorizer, and")
		r.line("", "of run %v, recovery %v, the plan and the inventory", o.Run, o.Recovery)
	case o.Over:
		r.line("", "its time is over: a run ends it UNKNOWN at once")
	case o.Step == 0:
		r.line("", "a run stores its start, waits %v and ends it UNKNOWN", fencebroker.TotalBudget)
	default:
		r.line("", "a run waits for the rest of its time and ends it UNKNOWN")
	}
}
