package fencebroker_test

// What broker-show says of the launches of a guest, so that a person knows whether --stops-recorded of takeover-start is true.

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/brokershow"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
)

func in(k fencebroker.Kernel) func() (fencebroker.Kernel, error) {
	return func() (fencebroker.Kernel, error) { return k, nil }
}

func (r *rebooter) shows(kernel func() (fencebroker.Kernel, error)) string {
	r.t.Helper()
	var out bytes.Buffer
	if err := brokershow.Show(&out, func() (fencebroker.Reader, error) { return r.reader(), nil }, r.Now, kernel); err != nil && !errors.Is(err, brokershow.StatusOpen) {
		r.t.Fatal(err, &out)
	}
	return out.String()
}

// Each case is what the first of two launches of a guest can be: the answer of the broker to C3's question and the word of the command go together.
func TestShowOfTheLaunches(t *testing.T) {
	t.Parallel()
	const no = "hfs-test0: --stops-recorded is NOT true"
	const alone, one = "hfs-test0: no earlier launch is recorded. If there was one, --stops-recorded is NOT true",
		"hfs-test0: each of the 1 listed before the last is over. --stops-recorded is true only if no other one ever ran"
	twice := func(r *rebooter) { r.starts(r.Old(0)); r.starts(r.Fresh(1)) }
	stopped := func(r *rebooter) { r.starts(r.Old(0)); r.stop(r.Old(0), 1); r.grant(r.Fresh(1)) }
	for name, c := range map[string]struct {
		do     func(*rebooter)
		kernel func() (fencebroker.Kernel, error)
		say    []string
	}{
		"never started":   {func(*rebooter) {}, nil, []string{"hfs-test0: no start and no stop is recorded", "hfs-test1: no start"}},
		"one":             {func(r *rebooter) { r.starts(r.Old(0)) }, in(machine(1, 1)), []string{alone, "start in audit 1", "the last one", "this is boot"}},
		"a later start":   {twice, in(machine(1, 1)), []string{one, "over: audit 2 records the later start of launch " + "42000000-0000-0000-0000-0000000000c1", "the last one"}},
		"no kernel asked": {twice, nil, []string{one, "holds if the host is still in the boot"}},
		"no word of it":   {twice, func() (fencebroker.Kernel, error) { return fencebroker.Kernel{}, errors.New("no sysctl") }, []string{no, "NOT proven: no sysctl", "proves no later start"}},
		"another machine": {twice, in(machine(2, 1)), []string{no, "another machine"}},
		"the next boot":   {twice, in(machine(1, 2)), []string{no + ": the end of 1 of the 1 before the last is proven only at a cold start", "over only for a cold start"}},
		"a stop":          {stopped, in(machine(1, 1)), []string{alone, "over: its stop is recorded"}},
		"a stop, then":    {func(r *rebooter) { stopped(r); r.starts(r.Fresh(1)) }, in(machine(1, 2)), []string{one, "over: its stop is recorded"}},
		"an older guard": {func(r *rebooter) {
			r.starts(r.Old(0))
			r.put(fencebroker.PutStart(r.store, r.VM(0), r.Fresh(1), machine(1, 1)))
		}, in(machine(1, 1)), []string{no, "NOT proven"}},
		"UNKNOWN, no start": {func(r *rebooter) {
			r.unknownStop(r.Old(0), 1)
			r.giveUp(r.Old(0))
			r.grant(r.Fresh(1))
			r.starts(r.Fresh(1))
		},
			in(machine(1, 1)), []string{no, "no start recorded", "NOT proven: fencebroker: not found: no completed stop"}},
		"an incident":                       {func(r *rebooter) { twice(r); r.put(fencebroker.PutIncident(r.store, r.VM(0))) }, in(machine(1, 1)), []string{no, "NOT proven: fencebroker: guard incident"}},
		"the same twice":                    {func(r *rebooter) { r.starts(r.Old(0)); r.starts(r.Old(0)) }, in(machine(1, 1)), []string{no + ": the last launch was started 2 times", "started 2 times: nothing proves"}},
		"the same twice, stopped":           {func(r *rebooter) { r.starts(r.Old(0)); r.starts(r.Old(0)); r.stop(r.Old(0), 1) }, in(machine(1, 1)), []string{alone, "over: its stop is recorded"}},
		"the same twice, then":              {func(r *rebooter) { r.starts(r.Old(0)); twice(r) }, in(machine(1, 1)), []string{one, "over: audit 3 records the later start"}},
		"the same twice, and the next boot": {func(r *rebooter) { r.starts(r.Old(0)); r.starts(r.Old(0)) }, in(machine(1, 2)), []string{no + ": the last launch was started 2 times", "over only for a cold start"}},
		"an open operation": {func(r *rebooter) {
			twice(r)
			r.start(&lifeline{left: 5})
			_, _ = r.b.Submit(r.t.Context(), r.RequestOn(0, r.Fresh(1), 1))
			r.start(&lifeline{left: -1})
		}, in(machine(1, 1)), []string{no + ": the broker answers nothing about this guest"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRestarter(t)
			c.do(r)
			wantLines(t, name, r.shows(c.kernel), append(c.say, "not in this list is not proven")...)
		})
	}
}

// Over any order of starts, ends, restarts of the host, stops, grants and stores that were put back: what is called over is what the broker signs if it is asked, by the
// same end, and what is not is what it refuses.
func TestTheLaunchesSayWhatTheBrokerSigns(t *testing.T) {
	t.Parallel()
	met := map[fencebroker.End]int{}
	for seed := range uint64(200) {
		r := newReality(t, seed, int(seed%2))
		for range 20 {
			r.step()
			ends := map[codec.NodeLaunch]fencebroker.End{}
			all, err := fencebroker.Launches(r.reader(), r.VM(0), in(machine(1, r.boot)))
			if err != nil {
				t.Fatal(seed, err, r.did)
			}
			for _, l := range all {
				if (l.End == fencebroker.EndNone) == (l.Why == nil) {
					t.Fatalf("seed %d: %+v", seed, l)
				}
				ends[l.Launch] = l.End
			}
			for _, l := range r.pool {
				r.floor = codec.Floor{}
				r.later = true
				for _, r.cold = range []bool{false, true} {
					s, err := r.ended(l, r.last)
					got := fencebroker.EndStop
					switch {
					case err != nil:
						got = fencebroker.EndNone
					case s.Succession.Next != 0:
						got = fencebroker.EndLaterStart
					case s.Succession != (codec.Succession{}):
						got = fencebroker.EndHostBoot
					}
					want := ends[l]
					if want == fencebroker.EndHostBoot && !r.cold {
						want = fencebroker.EndNone
					}
					// What is not looked at can refuse more: the host, the inventory, an open operation.
					looked := err == nil || errors.Is(err, fencebroker.ErrNotFound) || errors.Is(err, fencebroker.ErrHistory) || errors.Is(err, fencebroker.ErrIncident)
					if met[got]++; looked && got != want {
						t.Fatalf("seed %d: launch %v is %v by the records, and the broker says %v (%v): %v", seed, l.Launch, want, got, err, r.did)
					}
				}
			}
		}
	}
	for _, e := range []fencebroker.End{fencebroker.EndNone, fencebroker.EndStop, fencebroker.EndLaterStart, fencebroker.EndHostBoot} {
		if met[e] < 50 {
			t.Errorf("met end %v only %d times", e, met[e])
		}
	}
	t.Log(met)
}

// Showing changes nothing in the records, and one guest whose records fail hides no other one.
func TestShowOfTheLaunchesBesideDamage(t *testing.T) {
	t.Parallel()
	s := newShown(t)
	if _, err := s.open(9).Submit(t.Context(), s.Request()); err == nil {
		t.Fatal("not killed")
	}
	s.close()
	out, err := s.unchanged("open")
	if !errors.Is(err, brokershow.StatusOpen) || !strings.Contains(out, "launches    hfs-test0: ") || !strings.Contains(out, "no start recorded") || !strings.Contains(out, "launches    hfs-test2: no start") {
		t.Errorf("%v\n%s", err, out)
	}
}
