package vmproc

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// watcher follows one run of a VM to its end and beyond (TestRealEnd). It says each change
// once, and remembers what must never be seen.
type watcher struct {
	o     *Observer
	first launch
	again bool // the VM must run again; otherwise nothing may run it
	say   func(string)
	last  string
	ended bool
	wrong []string
}

func newWatcher(ctx context.Context, o *Observer, again bool, say func(string)) (*watcher, error) {
	name, err := o.Current(ctx)
	if err != nil {
		return nil, err
	}
	l, err := parseLaunch(name)
	if err != nil {
		return nil, err
	}
	say("launch: " + name)
	w := &watcher{o: o, first: l, again: again, say: say}
	// Otherwise the end would find no tap with the old PID only because ifconfig never
	// shows one.
	if holders, err := w.holders(ctx); err != nil || !w.held(holders) {
		return nil, fmt.Errorf("no tap has the VM's PID %d before the end: %q %v", l.pid, holders, err)
	}
	return w, nil
}

// held reports whether the first run's PID is among the holders.
func (w *watcher) held(holders string) bool {
	return strings.Contains(holders+" ", fmt.Sprintf(":%d ", w.first.pid))
}

func (w *watcher) fault(format string, args ...any) {
	if text := fmt.Sprintf(format, args...); !slices.Contains(w.wrong, text) {
		w.wrong = append(w.wrong, text)
		w.say("WRONG: " + text)
	}
}

// look takes one look and reports whether the end is complete: the first run is over, the
// VM is as expected, and no tap names the old PID. A doubt is no fault: it passes, or the
// time does.
func (w *watcher) look(ctx context.Context) bool {
	// Ended before Current: a run that is over at the first cannot run at the second.
	over, endErr := w.o.Ended(ctx, w.first.String())
	now, nowErr := w.o.Current(ctx)
	runs := "unclear"
	switch {
	case nowErr == nil && now == w.first.String():
		runs = "the first run"
	case nowErr == nil:
		runs = now
	case errors.Is(nowErr, ErrNone):
		runs = "none"
	}
	if endErr == nil {
		if over && runs == "the first run" {
			w.fault("the first run is said to be over, and runs")
		}
		if w.ended && !over {
			w.fault("the first run was over, and is not any more")
		}
		w.ended = w.ended || over
	}
	holders, tapErr := w.holders(ctx)
	text := fmt.Sprintf("ended=%v runs=%s taps=%s", over, runs, holders)
	if endErr != nil {
		text = fmt.Sprintf("ended=unclear runs=%s taps=%s", runs, holders)
	}
	if text != w.last {
		w.last = text
		w.say(text)
	}
	left := tapErr == nil && !w.held(holders)
	arrived := runs == "none"
	if w.again {
		arrived = nowErr == nil && runs != "the first run"
	}
	return endErr == nil && over && arrived && left
}

// holders are the opened interfaces, each with the PID that ifconfig names.
func (w *watcher) holders(ctx context.Context) (string, error) {
	out, err := w.o.run(ctx, ifconfigCommand, "-n", "-a")
	if err != nil {
		return "unclear", err
	}
	links, err := parseLinks(out)
	if err != nil {
		return "unclear", err
	}
	var found []string
	for name, l := range links {
		if l.pid > 0 {
			found = append(found, fmt.Sprintf("%s:%d", name, l.pid))
		}
	}
	slices.Sort(found)
	return strings.Join(found, " "), nil
}

// follow looks until the end is complete, and then for a while more, so that something
// that comes back is seen.
func (w *watcher) follow(ctx context.Context, pause, more time.Duration) error {
	var since time.Time
	for {
		if w.look(ctx) {
			if since.IsZero() {
				since = time.Now()
			}
			if time.Since(since) >= more {
				break
			}
		} else {
			since = time.Time{}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("the end was not complete in time; last: %s", w.last)
		case <-time.After(pause):
		}
	}
	if len(w.wrong) > 0 {
		return errors.New(strings.Join(w.wrong, "; "))
	}
	return nil
}

// script changes the machine before the n-th look at the process table.
func script(m *machine, steps map[int]func()) {
	n := 0
	m.looked = func() {
		n++
		if f := steps[n]; f != nil {
			f()
		}
	}
}

// watched follows a scripted machine. In a bubble its 300 ms are some 300 looks, however long
// one look takes: on a busy machine 21 looks did not always fit.
func watched(t *testing.T, again bool, steps func(*machine, *network) map[int]func()) (all string, err error) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		m, n, o, _ := onF3(t)
		var said []string
		w, werr := newWatcher(t.Context(), o, again, func(s string) { said = append(said, s) })
		if werr != nil {
			t.Fatal(werr)
		}
		script(m, steps(m, n))
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		defer cancel()
		err = w.follow(ctx, time.Millisecond, 20*time.Millisecond)
		all = strings.Join(said, "\n")
	})
	return all, err
}

const oldPID, newPID = "Opened by PID 6387", "Opened by PID 7001"

// TestWatchSeesTheEnd: a guest's reboot and its shutdown, with the tap as the last to go.
func TestWatchSeesTheEnd(t *testing.T) {
	said, err := watched(t, true, func(m *machine, n *network) map[int]func() {
		return map[int]func(){
			7:  func() { m.end(6387) },
			15: func() { m.run(7001, 90*time.Second, "bhyve: rocky\x00") },
			21: func() { n.links = strings.ReplaceAll(n.links, oldPID, newPID) },
		}
	})
	if err != nil {
		t.Fatal(err, said)
	}
	for _, want := range []string{"ended=false runs=the first run taps=tap0:6387", "ended=true runs=none taps=tap0:6387", "taps=tap0:7001"} {
		if !strings.Contains(said, want) {
			t.Errorf("no %q in\n%s", want, said)
		}
	}
	if said, err := watched(t, false, func(m *machine, n *network) map[int]func() {
		return map[int]func(){7: func() { m.end(6387); n.links = strings.ReplaceAll(n.links, "\t"+oldPID+"\n", "") }}
	}); err != nil {
		t.Fatal(err, said)
	}
}

// TestWatchNeedsTheTapFirst: "no tap has the old PID" says something only if one had it.
// The watch does not begin then, so nobody ends the guest for it.
func TestWatchNeedsTheTapFirst(t *testing.T) {
	for what, change := range map[string]change{
		"no PID":           links("\t"+oldPID+"\n", ""),
		"another form":     links(oldPID, "Opened by process 6387"),
		"another PID":      links(oldPID, newPID),
		"a longer PID":     links(oldPID, oldPID+"1"),
		"no list of links": func(_ *machine, n *network) { n.fail = "ifconfig -n -a" },
	} {
		m, n, o, _ := onF3(t)
		change(m, n)
		if _, err := newWatcher(t.Context(), o, false, func(string) {}); err == nil || !strings.Contains(err.Error(), "no tap has the VM's PID 6387") {
			t.Errorf("%s: %v", what, err)
		}
	}
}

// TestWatchFails: what would make guest_vm unsafe is not taken for an end.
func TestWatchFails(t *testing.T) {
	for what, c := range map[string]struct {
		again bool
		steps func(*machine, *network) map[int]func()
		want  string
	}{
		"nothing ends": {true, func(*machine, *network) map[int]func() { return nil }, "not complete"},
		"the old PID keeps the tap": {false, func(m *machine, _ *network) map[int]func() {
			return map[int]func(){5: func() { m.end(6387) }}
		}, "not complete"},
		"it does not run again": {true, func(m *machine, n *network) map[int]func() {
			return map[int]func(){5: func() { m.end(6387); n.links = strings.ReplaceAll(n.links, "\t"+oldPID+"\n", "") }}
		}, "not complete"},
		"it comes back from the dead": {false, func(m *machine, n *network) map[int]func() {
			old := m.procs[6387]
			return map[int]func(){
				5: func() { m.end(6387); n.links = strings.ReplaceAll(n.links, "\t"+oldPID+"\n", "") },
				9: func() { m.run(old.pid, old.started, "bhyve: rocky\x00") },
				// It ends for good, so only the memory of the fault is left.
				15: func() { m.end(6387) },
			}
		}, "is not any more"},
		"another run follows a stop": {false, func(m *machine, n *network) map[int]func() {
			return map[int]func(){5: func() {
				m.end(6387)
				m.run(7001, 90*time.Second, "bhyve: rocky\x00")
				n.links = strings.ReplaceAll(n.links, oldPID, newPID)
			}}
		}, "not complete"},
		"a zombie has not ended": {false, func(m *machine, n *network) map[int]func() {
			return map[int]func(){5: func() {
				p := m.procs[6387]
				p.zombie = true
				m.procs[6387] = p
				n.links = strings.ReplaceAll(n.links, "\t"+oldPID+"\n", "")
			}}
		}, "not complete"},
		"over at one look, running at the next": {false, func(m *machine, n *network) map[int]func() {
			old := m.procs[6387]
			return map[int]func(){
				// One look of the watch is three at the table; the first is Ended's.
				4:  func() { m.end(6387); n.links = strings.ReplaceAll(n.links, "\t"+oldPID+"\n", "") },
				5:  func() { m.run(old.pid, old.started, "bhyve: rocky\x00") },
				10: func() { m.end(6387) },
			}
		}, "is said to be over, and runs"},
	} {
		if said, err := watched(t, c.again, c.steps); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q\n%s", what, err, c.want, said)
		}
	}
}
