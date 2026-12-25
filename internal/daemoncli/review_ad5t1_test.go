package daemoncli

import (
	"context"
	"errors"
	"log/slog"
	"runtime"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// Review of ad5 T1 (REVIEW-ad5-t1.md on ad5-review-t1): attacks with an etcd that a script plays.

func namesAuthority(h record.Hash) *coord.ActivationRecord {
	return &coord.ActivationRecord{Activation: coord.Activation{Authority: hexHash(h)}}
}

// Etcd named the installed authority and is gone since. Then another authority is installed
// here, or none is any more. SAME was said of the authority before, so it ends.
func TestReviewAd5T1SameOfAnEarlierAuthority(t *testing.T) {
	for name, now := range map[string]func() (record.NormalVolume, record.Hash, bool){
		"another is installed": func() (record.NormalVolume, record.Hash, bool) {
			return record.NormalVolume{Volume: uuidN(7), Configuration: uuidN(16), Epoch: 5}, record.Hash{0xb}, true
		},
		"none is installed": func() (v record.NormalVolume, h record.Hash, ok bool) { return },
	} {
		t.Run(name, func(t *testing.T) {
			var fail error
			e := &scriptedEtcd{found: coord.Observation{Activation: namesAuthority(record.Hash{0xa})}}
			e.observe = func(int) error { return fail }
			e.local = e.observe
			w, _ := watchOf(e, 3)
			w.round(t.Context())
			if s := w.observed(); s.Authority != authoritySame {
				t.Fatalf("%+v", s)
			}
			fail = coord.ErrUnavailable
			w.round(t.Context())
			if s := w.observed(); s.Authority != authoritySame {
				t.Fatalf("etcd is away and nothing else changed: %+v", s)
			}
			w.installed = now
			for range 5 {
				w.round(t.Context())
			}
			s := w.observed()
			t.Logf("%+v", s)
			if s.Authority != etcdUnknown || s.Named != "" || s.State != etcdNoAnswer {
				t.Fatal("SAME outlives the authority that it was said of")
			}
		})
	}
}

// Etcd named the installed authority and names none any more. Nothing takes an activation
// away, so this etcd lost data or is another one. How many lines say so?
func TestReviewAd5T1ActivationGone(t *testing.T) {
	e := &scriptedEtcd{observe: always(nil), found: coord.Observation{Activation: namesAuthority(record.Hash{0xa})}}
	w, log := watchOf(e, 1)
	w.round(t.Context())
	e.found = coord.Observation{}
	w.round(t.Context())
	if s := w.observed(); s.Authority != authorityNone || lines(log) != 1 || !strings.Contains(log.String(), "lost data") {
		t.Fatalf("not told: %+v\n%s", s, log.String())
	}
	// The same after another authority was named.
	e.found = coord.Observation{Activation: namesAuthority(record.Hash{0xb})}
	w.round(t.Context())
	e.found = coord.Observation{}
	w.round(t.Context())
	t.Log(log.String())
	if lines(log) != 3 || strings.Count(log.String(), "lost data") != 2 {
		t.Fatal("not one line for each change")
	}
}

type lineCounter struct{ n int }

func (c *lineCounter) Write(b []byte) (int, error) { c.n++; return len(b), nil }

// Three days of an etcd that comes and goes with every round and names something else each
// time it is there: what one round can put into the log, and what stays in memory. In a
// process of its own, for the heap is that of all tests.
func TestReviewAd5T1DaysOfFlapping(t *testing.T) {
	if !ownProcess(t) {
		return
	}
	up, n := true, 0
	e := &scriptedEtcd{}
	e.observe = func(int) error {
		if up {
			return nil
		}
		return errors.Join(coord.ErrUnavailable, errors.New("attempt "+itoa(n)))
	}
	e.local = e.observe
	w, _ := watchOf(e, 3)
	log := &lineCounter{}
	w.log = slog.New(slog.NewJSONHandler(log, nil)) // one watch for all rounds, and a log that keeps nothing
	const rounds = 3 * 24 * 360
	most := 0
	heap := func() uint64 {
		var m runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	w.round(t.Context())
	start := heap()
	for n = range rounds {
		up = !up
		e.found = coord.Observation{Activation: namesAuthority(record.Hash{byte(n), byte(n >> 8), 1})}
		before := log.n
		w.round(t.Context())
		most = max(most, log.n-before)
	}
	total, end := log.n, heap()
	runtime.KeepAlive(w)
	t.Logf("%d lines in %d rounds, at most %d in one; heap %d, then %d bytes", total, rounds, most, start, end)
	if most > 2 || total > rounds*3/2+2 || end > start+1<<20 {
		t.Error("the log or the memory grows faster than the review says")
	}
}

// With the key, replication-lag answers before an authority is installed; without it that is an
// error. Every other error of the hook must go through, and with the key off nothing changes.
func TestReviewAd5T1LagHook(t *testing.T) {
	w, _ := watchOf(&scriptedEtcd{observe: always(nil)}, 1)
	for _, c := range []struct {
		watch *etcdWatch
		err   error
		fails bool
	}{
		{nil, normalnode.ErrNotReady, true}, {w, normalnode.ErrNotReady, false},
		{w, errors.New("the disk"), true}, {w, context.Canceled, true}, {w, nil, false}, {nil, nil, false},
	} {
		lag, err := c.watch.lag(func(context.Context) (admin.ReplicationLag, error) {
			return admin.ReplicationLag{}, c.err
		})(t.Context())
		if (err != nil) != c.fails || lag.Converged || (lag.Etcd != nil) != (c.watch != nil && !c.fails) {
			t.Errorf("watch %v, hook error %v: %+v, %v", c.watch != nil, c.err, lag, err)
		}
	}
}

// An authority of the same configuration and epoch but another hash, and an activation beside
// a grant that is not its own: never SAME.
func TestReviewAd5T1NeverSame(t *testing.T) {
	grant := func(configuration byte, epoch uint64) *coord.Allocation {
		return &coord.Allocation{Grant: coord.Grant{History: cluster.History{Configuration: uuidN(configuration), Epoch: epoch}}}
	}
	mine := record.NormalVolume{Volume: uuidN(7), Configuration: uuidN(15), Epoch: 4}
	for name, found := range map[string]coord.Observation{
		"another hash, its own grant":      {Grant: grant(15, 4), Activation: namesAuthority(record.Hash{0xb})},
		"an empty hash":                    {Grant: grant(15, 4), Activation: &coord.ActivationRecord{}},
		"its own, the epoch before":        {Grant: grant(15, 3), Activation: namesAuthority(record.Hash{0xa})},
		"its own, another configuration":   {Grant: grant(14, 4), Activation: namesAuthority(record.Hash{0xa})},
		"nothing but an epoch that passed": {Grant: grant(15, 5)},
	} {
		if n := compareAuthority(found, mine, record.Hash{0xa}, true); n.authority == authoritySame || n.authority == authorityNone {
			t.Errorf("%s: %+v", name, n)
		}
	}
}
