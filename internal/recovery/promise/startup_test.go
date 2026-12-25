package promise

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

var l1 = Lineage{cluster1, gen1, vol1}

// TestRestartRejectsOldEpoch: the floor accepted by one lifetime binds the
// next one, loaded before any authority or promise is admitted.
func TestRestartRejectsOldEpoch(t *testing.T) {
	sim := newSim(t, vfs.Lose, 1)
	pred := authority(5, vol1)
	s := openReady(t, sim, noGrants(), vol1)
	mustPromise(t, s, pred, promiseFor(t, pred, 9, 6, 6, 1), nil, Accepted)
	sim.Crash()
	s2, err := Open(context.Background(), sim, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := s2.Closed(authority(6, vol1)); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("authority admitted before startup floor: %v", err)
	}
	if st, err := s2.Startup(context.Background(), l1, nil, noGrants()); err != nil || st != StartupReady {
		t.Fatalf("startup %v %v", st, err)
	}
	if err := s2.Closed(pred); !errors.Is(err, ErrClosed) {
		t.Fatalf("old epoch admitted after restart: %v", err)
	}
	mustPromise(t, s2, pred, promiseFor(t, pred, 8, 6, 5, 1), nil, Superseded)
	mustPromise(t, s2, pred, promiseFor(t, pred, 9, 6, 6, 1), nil, Duplicate)
}

// TestRestoredOlderDisk: a disk restored to before the promise cannot lower
// the floor: the etcd grant raises it again through a counter file.
func TestRestoredOlderDisk(t *testing.T) {
	pred := authority(5, vol1)
	g := noGrants()
	g.set(vol1, id(0x50), 6, 6) // the allocation of the lost promise
	restored := newSim(t, vfs.Lose, 2)
	s := openReady(t, restored, noGrants(), vol1) // older disk: nothing promised
	_ = s
	s2, err := Open(context.Background(), restored, cfg)
	if err != nil {
		t.Fatal(err)
	}
	st, err := s2.Startup(context.Background(), l1, nil, g)
	if err != nil || st != StartupRecoveryOnly {
		t.Fatalf("startup %v %v", st, err)
	}
	if err := s2.Closed(pred); !errors.Is(err, ErrClosed) {
		t.Fatalf("old authority admitted on a restored disk: %v", err)
	}
	f, err := s2.Floor(l1)
	if err != nil || f.Counter == nil || f.Promise != nil {
		t.Fatalf("floor %+v %v", f, err)
	}
	// The counter file is durable: a later restart without etcd still refuses.
	restored.Crash()
	s3, err := Open(context.Background(), restored, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := s3.Startup(context.Background(), l1, nil, &grants{err: coord.ErrUnavailable}); st != StartupWaiting {
		t.Fatalf("startup without etcd: %v", st)
	}
	if e, term := effective(t, s3, vol1); e != 6 || term != 6 {
		t.Fatalf("counter floor lost: (%d,%d)", e, term)
	}
	if err := s3.Closed(pred); err == nil {
		t.Fatal("incomplete floor admitted an authority")
	}
}

func TestStartupStreamAboveRoot(t *testing.T) {
	pred := authority(5, vol1)
	for name, stream := range map[string]record.TransitionPromise{
		"higher":        promiseFor(t, pred, 9, 7, 7, 1),
		"epoch higher":  promiseFor(t, pred, 9, 7, 6, 1),
		"same counters": promiseFor(t, pred, 8, 6, 6, 1),
	} {
		t.Run(name, func(t *testing.T) {
			sim := newSim(t, vfs.Lose, 3)
			s := openReady(t, sim, noGrants(), vol1)
			mustPromise(t, s, pred, promiseFor(t, pred, 9, 6, 6, 1), nil, Accepted)
			s2, err := Open(context.Background(), sim, cfg)
			if err != nil {
				t.Fatal(err)
			}
			if st, err := s2.Startup(context.Background(), l1, []record.TransitionPromise{stream}, noGrants()); st != StartupQuarantined || !isQuarantined(err) {
				t.Fatalf("startup %v %v", st, err)
			}
			if err := s2.Closed(authority(6, vol1)); !isQuarantined(err) {
				t.Fatalf("quarantined volume admitted: %v", err)
			}
		})
	}
	// Evidence at or below the root is fine.
	sim := newSim(t, vfs.Lose, 4)
	s := openReady(t, sim, noGrants(), vol1)
	mustPromise(t, s, pred, promiseFor(t, pred, 9, 6, 6, 1), nil, Accepted)
	s2, _ := Open(context.Background(), sim, cfg)
	if st, err := s2.Startup(context.Background(), l1, []record.TransitionPromise{promiseFor(t, pred, 9, 6, 6, 1), promiseFor(t, pred, 7, 5, 5, 1)}, noGrants()); err != nil || st != StartupReady {
		t.Fatalf("startup %v %v", st, err)
	}
}

func TestStartupGrantRules(t *testing.T) {
	pred := authority(5, vol1)
	for name, c := range map[string]struct {
		e, term uint64
		want    StartupState
	}{
		"equal": {6, 6, StartupReady}, "lower": {5, 5, StartupReady},
		"crossed": {7, 5, StartupQuarantined}, "higher": {7, 7, StartupRecoveryOnly},
	} {
		t.Run(name, func(t *testing.T) {
			// A fresh root per case: "higher" writes a counter file.
			sim := newSim(t, vfs.Lose, 5)
			s := openReady(t, sim, noGrants(), vol1)
			mustPromise(t, s, pred, promiseFor(t, pred, 9, 6, 6, 1), nil, Accepted)
			s2, err := Open(context.Background(), sim, cfg)
			if err != nil {
				t.Fatal(err)
			}
			g := noGrants()
			g.set(vol1, id(0x50), c.e, c.term)
			if st, _ := s2.Startup(context.Background(), l1, nil, g); st != c.want {
				t.Fatalf("startup %v, want %v", st, c.want)
			}
		})
	}
}

// TestLoadQuarantinesDamage: a partial, undecodable or misnamed file and a
// crossed pair quarantine only their volume; nothing is repaired.
func TestLoadQuarantinesDamage(t *testing.T) {
	ctx := context.Background()
	pred := authority(5, vol1)
	dir := lineageDir(l1)
	for name, damage := range map[string]func(t *testing.T, sim *vfs.Simulator){
		"truncated": func(t *testing.T, sim *vfs.Simulator) {
			f, err := sim.Open(ctx, dir+"/"+promiseName(6, 6), 2, 0)
			if err != nil {
				t.Fatal(err)
			}
			if err := f.Truncate(ctx, 30); err != nil {
				t.Fatal(err)
			}
			_ = f.Close()
		},
		"misnamed": func(t *testing.T, sim *vfs.Simulator) {
			if err := sim.Rename(ctx, dir+"/"+promiseName(6, 6), dir+"/"+promiseName(7, 7)); err != nil {
				t.Fatal(err)
			}
		},
		"stray": func(t *testing.T, sim *vfs.Simulator) { writeRaw(t, sim, dir+"/junk", []byte("x")) },
		"crossed": func(t *testing.T, sim *vfs.Simulator) {
			b, err := encodeCounterFile(Counter{Lineage: l1, Configuration: id(0x50), Epoch: 7, Term: 5, GrantRevision: 1})
			if err != nil {
				t.Fatal(err)
			}
			writeRaw(t, sim, dir+"/"+counterName(7, 5), b)
		},
	} {
		t.Run(name, func(t *testing.T) {
			sim := newSim(t, vfs.Lose, 6)
			s := openReady(t, sim, noGrants(), vol1, vol2)
			mustPromise(t, s, pred, promiseFor(t, pred, 9, 6, 6, 1), nil, Accepted)
			damage(t, sim)
			s2, err := Open(ctx, sim, cfg)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s2.Floor(l1); !isQuarantined(err) {
				t.Fatalf("damaged volume not quarantined: %v", err)
			}
			if st, err := s2.Startup(ctx, Lineage{cluster1, gen1, vol2}, nil, noGrants()); err != nil || st != StartupReady {
				t.Fatalf("other volume affected: %v %v", st, err)
			}
		})
	}
}

func writeRaw(t *testing.T, sim *vfs.Simulator, name string, b []byte) {
	t.Helper()
	ctx := context.Background()
	f, err := sim.Open(ctx, name, 0x42, 0o600) // O_RDWR|O_CREATE
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(ctx, b, 0); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
}

// TestStrayTemporaryQuarantines: only a regular file whose name is a valid
// entry name plus ".tmp" is skipped (review round 1, NON-BLOCKING 4).
func TestStrayTemporaryQuarantines(t *testing.T) {
	ctx := context.Background()
	pred := authority(5, vol1)
	dir := lineageDir(l1)
	for name, damage := range map[string]func(t *testing.T, sim *vfs.Simulator){
		"unparsable": func(t *testing.T, sim *vfs.Simulator) {
			writeRaw(t, sim, dir+"/x0000000000000000000000000000000000000000000000.tmp", []byte("x"))
		},
		"directory": func(t *testing.T, sim *vfs.Simulator) {
			if err := sim.Mkdir(ctx, dir+"/"+promiseName(7, 7)+tmpSuffix, 0o700); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			sim := newSim(t, vfs.Lose, 6)
			s := openReady(t, sim, noGrants(), vol1)
			mustPromise(t, s, pred, promiseFor(t, pred, 9, 6, 6, 1), nil, Accepted)
			damage(t, sim)
			s2, err := Open(ctx, sim, cfg)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s2.Floor(l1); !isQuarantined(err) {
				t.Fatalf("stray entry not quarantined: %v", err)
			}
		})
	}
	// A genuine leftover temporary is still ignored.
	sim := newSim(t, vfs.Lose, 7)
	s := openReady(t, sim, noGrants(), vol1)
	mustPromise(t, s, pred, promiseFor(t, pred, 9, 6, 6, 1), nil, Accepted)
	writeRaw(t, sim, dir+"/"+promiseName(7, 7)+tmpSuffix, []byte("partial"))
	s2, _ := Open(ctx, sim, cfg)
	if _, err := s2.Floor(l1); err != nil {
		t.Fatalf("leftover temporary quarantined: %v", err)
	}
}

// Only what can pass by itself is a wait. What etcd refuses, and a grant that
// is damaged, has a name, at the start and at the counter-floor row. The name stays
// until a read is answered: etcd that is away afterwards answers nothing.
func TestGrantReadsHaveNames(t *testing.T) {
	pred := authority(1, vol1)
	for name, c := range map[string]struct{ err, want error }{
		"unreachable": {fmt.Errorf("%w: no leader", coord.ErrUnavailable), nil},
		"gave up":     {context.Canceled, nil},
		"too late":    {context.DeadlineExceeded, nil},
		"denied":      {fmt.Errorf("%w: role", coord.ErrDenied), ErrGrantDenied},
		"certificate": {fmt.Errorf("%w: %w", coord.ErrUnavailable, coord.RefusedTLS("expired")), ErrGrantDenied},
		"damaged":     {errors.New("invalid stored grant"), ErrGrantUnreadable},
	} {
		named := func(where string, err error) {
			t.Helper()
			for _, e := range []error{ErrGrantDenied, ErrGrantUnreadable} {
				if errors.Is(err, e) != (e == c.want) {
					t.Errorf("%s, %s: %v", name, where, err)
				}
			}
			if c.want != nil && !errors.Is(err, c.err) {
				t.Errorf("%s, %s: the cause is gone: %v", name, where, err)
			}
		}
		g := noGrants()
		s, err := Open(t.Context(), newSim(t, 0, 1), cfg)
		if err != nil {
			t.Fatal(err)
		}
		start := func() error {
			t.Helper()
			st, err := s.Startup(t.Context(), l1, nil, g)
			if want := map[bool]StartupState{true: StartupReady, false: StartupWaiting}[g.err == nil]; st != want {
				t.Fatalf("%s: state %d", name, st)
			}
			return err
		}
		p := promiseFor(t, pred, 9, 5, 5, 1)
		incomplete := func(why string) {
			t.Helper()
			_, err := s.Promise(t.Context(), pred, p, g)
			for _, err := range []error{err, s.Closed(pred)} {
				if !errors.Is(err, ErrIncomplete) {
					t.Fatalf("%s, %s: %v", name, why, err)
				}
				named("incomplete, "+why, err)
			}
			named("Unread, "+why, s.Unread(l1))
		}
		g.err = c.err
		named("Startup", start())
		incomplete("named")
		g.err = coord.ErrUnavailable // now it is only away
		if err := start(); err != nil {
			t.Fatal(err)
		}
		incomplete("away")
		g.err = nil
		if err := errors.Join(start(), s.Closed(pred)); err != nil {
			t.Fatalf("%s: repaired: %v", name, err)
		}
		if err := s.Unread(l1); err != nil {
			t.Fatalf("%s: an old cause: %v", name, err)
		}

		g = noGrants()
		g.set(vol1, id(0x50), 5, 5)
		s = openReady(t, newSim(t, 0, 1), g, vol1)
		g.err = c.err
		r, err := s.Promise(t.Context(), pred, p, g)
		if (c.want == nil) != (err == nil && r.Outcome == WaitingCoordination) {
			t.Errorf("%s: %+v, %v", name, r, err)
		}
		named("counter floor", err)
		g.err = nil
		mustPromise(t, s, pred, p, g, Accepted)
	}
}

// What the control root alone closes is known while etcd is away, and what it does not close
// is still not open.
func TestShutNeedsNoEtcd(t *testing.T) {
	sim := newSim(t, 0, 1)
	s, err := Open(t.Context(), sim, cfg)
	if err != nil {
		t.Fatal(err)
	}
	old, next := authority(1, vol1), authority(9, vol1)
	if err := s.Shut(old); err != nil {
		t.Fatalf("an empty floor: %v", err)
	}
	if st, err := s.Startup(t.Context(), l1, nil, noGrants()); st != StartupReady || err != nil {
		t.Fatal(st, err)
	}
	if r, err := s.Promise(t.Context(), old, promiseFor(t, old, 9, 5, 5, 1), noGrants()); err != nil || r.Outcome != Accepted {
		t.Fatal(r, err)
	}
	again, err := Open(t.Context(), sim, cfg)
	if err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]*Store{"complete": s, "after a restart": again} {
		if err := s.Shut(old); !errors.Is(err, ErrClosed) {
			t.Errorf("%s: the old authority: %v", name, err)
		}
		if err := s.Shut(next); err != nil {
			t.Errorf("%s: the next one: %v", name, err)
		}
	}
	if err := again.Closed(next); !errors.Is(err, ErrIncomplete) {
		t.Errorf("not shut is not open: %v", err)
	}
	foreign := old
	foreign.RecoveryGeneration = l1.Volume
	if err := again.Shut(foreign); !errors.Is(err, ErrForeignGeneration) {
		t.Errorf("another generation: %v", err)
	}
}
