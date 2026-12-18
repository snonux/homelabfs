package storagecrash

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"git.buetow.org/homelabfs/internal/failpoint"
)

// d65F3 is d65's seed for finding F3 (task f65): a kill inside
// fsservice.reserve, after its O_EXCL create and before its 104 bytes are
// written, leaves an empty or short allocation-*.hfr. The kill lands on
// another goroutine, so the torn file shows in some runs only (d65: about
// 3 in 20); TestTornReservationSeed repeats the case.
var d65F3 = crashCase{Hook: failpoint.StorageLayerDropped, Nth: 1 + 236*7%30, Arm: armLive, Seed: 236, Ops: 40 + 236%40}

// TestTornReservationSeed runs d65's F3 seed (layer-dropped#3/live/seed236)
// several times: a volume that confirmed saves must reopen every time.
// HFS_F3_RUNS overrides the 10 runs (0 under -short).
func TestTornReservationSeed(t *testing.T) {
	runs := 10
	if testing.Short() {
		runs = 0
	}
	if v := os.Getenv("HFS_F3_RUNS"); v != "" {
		var err error
		if runs, err = strconv.Atoi(v); err != nil {
			t.Fatalf("HFS_F3_RUNS=%q: %v", v, err)
		}
	}
	if runs == 0 {
		t.Skip("no runs")
	}
	for i := range runs {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			t.Parallel()
			if r := runCase(t, d65F3, false); r.outcome == outFailed {
				t.Fatalf("%s: %v", d65F3.name(), r.err)
			}
		})
	}
}

// TestTornReservationReopens pins F3 deterministically on the real os
// backend: a reservation file torn by a kill (empty, or cut inside its 104
// bytes) next to a served volume. Its create never reached the journal, so
// the volume reopens, the file is gone and the data reads back.
func TestTornReservationReopens(t *testing.T) {
	for _, size := range []int{0, 50} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			t.Parallel()
			v := format(t, t.TempDir())
			n := attach(t, v, nil)
			if err := n.start(1); err != nil {
				t.Fatal(err)
			}
			if err := n.run(op{Kind: "create", Name: "kept"}, func(string) {}, func() {}); err != nil {
				t.Fatal(err)
			}
			err := n.stop()
			n.close()
			if err != nil {
				t.Fatal(err)
			}
			torn := filepath.Join(v.Base, "reservations", "allocation-"+uid(4242).String()+".hfr")
			if err = os.WriteFile(torn, make([]byte, size), 0o600); err != nil {
				t.Fatal(err)
			}
			m := attach(t, v, nil)
			defer m.close()
			if err = m.start(latestWorkspace(v.Base) + 1); err != nil {
				t.Fatalf("reopen with a torn reservation file: %v", err)
			}
			if fileExists(torn) {
				t.Fatal("the torn reservation file is still there")
			}
			got, err := m.snapshot()
			if err != nil || diff(got, map[string][]byte{"kept": {}}) != "" {
				t.Fatalf("read back %v: %v", got, err)
			}
		})
	}
}
