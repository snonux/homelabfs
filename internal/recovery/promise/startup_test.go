package promise

import (
	"context"
	"errors"
	"testing"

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
	if st, _ := s3.Startup(context.Background(), l1, nil, &grants{err: errors.New("down")}); st != StartupWaiting {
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
