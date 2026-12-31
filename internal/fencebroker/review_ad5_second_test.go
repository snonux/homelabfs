package fencebroker_test

// The second look of the review of a later start (docs/reviews/REVIEW-ad5-later-start.md): broker-show, and grants and requests over a store of an older
// build. A test with Shows in its name passes while the finding is there.

import (
	"bytes"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/brokershow"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
)

const saysTrue = "hfs-test0: --stops-recorded is true"

// Shows: the headline says that the flag is true where C3 gets no proof of an earlier run: the first launch was started by a guard that recorded none, or the
// same launch was started twice. Only a later line says what is missing.
func TestReviewShowsTheFlagCalledTrueWithoutAProof(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		do   func(*rebooter)
		last func(*rebooter) codec.NodeLaunch
		want error
	}{
		"no record of the first": {func(r *rebooter) { r.starts(r.Fresh(1)) }, func(r *rebooter) codec.NodeLaunch { return r.Fresh(1) }, fencebroker.ErrNotFound},
		"nor behind two others":  {func(r *rebooter) { r.starts(r.Fresh(1)); r.starts(r.Fresh(2)) }, func(r *rebooter) codec.NodeLaunch { return r.Fresh(2) }, fencebroker.ErrNotFound},
		"the same launch twice":  {func(r *rebooter) { r.starts(r.Old(0)); r.starts(r.Old(0)) }, func(r *rebooter) codec.NodeLaunch { return r.Old(0) }, fencebroker.ErrNotFound},
		"an open operation": {func(r *rebooter) {
			r.starts(r.Old(0))
			r.starts(r.Fresh(1))
			r.start(&lifeline{left: 5})
			_, _ = r.b.Submit(r.t.Context(), r.RequestOn(0, r.Fresh(1), 1))
			r.start(&lifeline{left: -1})
		}, func(r *rebooter) codec.NodeLaunch { return r.Fresh(1) }, fencebroker.ErrConflict},
	} {
		r := newRestarter(t)
		c.do(r)
		if _, err := r.ended(r.Old(0), c.last(r)); !errors.Is(err, c.want) {
			t.Fatal(name, err)
		}
		if out := r.shows(in(machine(1, 1))); !strings.Contains(out, saysTrue) {
			t.Errorf("%s: cured\n%s", name, out)
		}
	}
}

// The broker answers nothing while its last ordinal is lost, and the command says no word about the flag then.
func TestReviewALostOrdinalHidesTheLaunches(t *testing.T) {
	t.Parallel()
	r := newRestarter(t)
	first, second := r.Old(0), r.Fresh(1)
	r.starts(first)
	r.stop(first, 1)
	r.grant(second)
	r.starts(second)
	files := map[string][]byte{}
	names, err := r.store.List("")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		if n != fencebroker.OrdinalPath {
			files[n] = get(t, r.store, n)
		}
	}
	if len(files) == len(names) {
		t.Fatal("no ordinal")
	}
	r.store = memStore(t, files)
	r.start(&lifeline{left: -1})
	if _, err := r.ended(first, second); !errors.Is(err, fencebroker.ErrIncident) {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err = brokershow.Show(&out, func() (fencebroker.Reader, error) { return r.reader(), nil }, r.Now, in(machine(1, 1)))
	if !errors.Is(err, brokershow.StatusRecords) || strings.Contains(out.String(), "is true") {
		t.Errorf("%v\n%s", err, &out)
	}
}

// Shows: the text of an incident comes to the terminal as it is, with its line ends and control bytes, so it can write a line of the report.
func TestReviewShowsTheTextOfAnIncidentUnquoted(t *testing.T) {
	t.Parallel()
	r := newRestarter(t)
	r.starts(r.Old(0))
	r.starts(r.Fresh(1))
	const line = "launches    " + saysTrue + " for the 1 before the last"
	r.put(fencebroker.PutIncidentOf(r.store, r.VM(0), "x\x1b[2J\n"+line+"\n"))
	out := r.shows(in(machine(1, 1)))
	if !slices.Contains(strings.Split(out, "\n"), line) || !strings.Contains(out, "\x1b[2J") {
		t.Errorf("cured\n%q", out)
	}
}

// A grant that rests on a later start opens nothing while the guest runs or its stop is open, and the launch that is over stays refused. The proof about the
// launch that runs without a permission is what the grant can cost: its recorded stop counts no more, and the start of the granted one is its proof.
func TestReviewAGrantOverALaterStart(t *testing.T) {
	t.Parallel()
	r := newRestarter(t)
	first, second, third := r.Old(0), r.Fresh(1), r.Fresh(2)
	r.starts(first)
	r.starts(second)
	r.Host(true, 0)
	if res, err := r.SubmitAgain(r.RequestOn(0, first, 1)); err != nil || res.Outcome != fencebroker.Unknown {
		t.Fatal(res, err)
	}
	if err := r.Authorize(first); !errors.Is(err, fencebroker.ErrInhibited) {
		t.Fatal(err)
	}
	if err := r.Authorize(second); err != nil { // the present launch can have its permission back
		t.Fatal(err)
	}
	if err := r.b.CheckLaunch(r.VM(0), second); err != nil {
		t.Fatal(err)
	}
	if err := r.Authorize(third); err != nil {
		t.Fatal(err)
	}
	for _, l := range []codec.NodeLaunch{first, second} {
		if err := r.b.RecordStart(r.VM(0), l); !errors.Is(err, fencebroker.ErrInhibited) {
			t.Error("starts:", l.Launch, err)
		}
	}
	r.Host(false, 0)
	if res := r.stop(second, 2); r.VerifyOn(res, second) == nil {
		t.Error("the attestation counts behind the grant")
	}
	if _, err := r.ended(second, second); !errors.Is(err, fencebroker.ErrHistory) {
		t.Error("its recorded stop:", err)
	}
	r.starts(third)
	if s, err := r.ended(second, third); err != nil || s.Succession.By != third {
		t.Fatal(s.Succession, err)
	}
}

// Any order of starts, ends, stops, grants and restarts, with requests of an older build that revoke a launch that is over, and with stops of the
// launch that runs: no launch is called over while it runs, none starts behind that, and the launch that runs is never refused its stop as overtaken.
func TestReviewRequestsOfAnOlderBuildInAnyOrder(t *testing.T) {
	t.Parallel()
	met := map[string]int{}
	for seed := range uint64(400) {
		r := newReality(t, seed, 0)
		r.later, r.cold = true, seed%2 == 0
		over := map[codec.NodeLaunch]bool{}
		for range 24 {
			switch r.rnd.IntN(16) {
			case 0: // an older build takes a request about any launch that does not run
				l := r.pool[r.rnd.IntN(len(r.pool))]
				if r.runs != nil && *r.runs == l {
					continue
				}
				r.nonce++
				r.Host(true, 0)
				if _, err := r.SubmitAgain(r.RequestOn(0, l, r.nonce)); err != nil {
					t.Fatal(seed, err, r.did)
				}
				r.note("an older build revokes %v", l.Launch)
				met["revoked"]++
			case 1:
				if r.runs == nil {
					continue
				}
				r.nonce++
				r.Host(false, 0)
				l, left := *r.runs, r.permit
				res, err := r.b.Submit(t.Context(), r.RequestOn(0, l, r.nonce))
				if errors.Is(err, fencebroker.ErrInhibited) {
					t.Fatalf("seed %d: a launch that runs has no stop (permit %v): %v: %v", seed, left, err, r.did)
				}
				if completed(res, err) == nil {
					r.is(nil)
					met["stopped"]++
				}
			default:
				r.step()
			}
			if r.runs != nil && over[*r.runs] {
				t.Fatalf("seed %d: runs, and was called over: %v", seed, r.did)
			}
			r.asks()
			for _, l := range r.pool {
				r.floor = codec.Floor{}
				if s, err := r.ended(l, r.last); err == nil && s.Succession.Next != 0 {
					over[l] = true
					met["over"]++
				}
			}
		}
		if r.lied > 0 {
			t.Fatalf("seed %d: %v", seed, r.did)
		}
	}
	t.Log(met)
	for _, k := range slices.Sorted(maps.Keys(met)) {
		if met[k] < 50 {
			t.Error(k, met[k])
		}
	}
}
