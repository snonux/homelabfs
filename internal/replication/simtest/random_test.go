package simtest

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"git.buetow.org/homelabfs/internal/sim"
)

// faultOpts is a small bounded run used by the runner's own tests.
func faultOpts(t *testing.T, seed uint64) FaultOptions {
	return FaultOptions{Seed: seed, Layout: -1, Calls: 6, Faults: 4, Dir: t.TempDir(), Runner: "test"}
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// A fixed seed reproduces the seed record and the trace byte for byte.
func TestSimFaultsReproducible(t *testing.T) {
	t.Parallel()
	for _, seed := range []uint64{1, 7} {
		a, b := faultOpts(t, seed), faultOpts(t, seed)
		ra, err := RunFaults(t, a)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := RunFaults(t, b); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"seed-" + strconv.FormatUint(seed, 10) + ".json", "trace-" + strconv.FormatUint(seed, 10) + ".json"} {
			if x, y := readFile(t, filepath.Join(a.Dir, name)), readFile(t, filepath.Join(b.Dir, name)); !bytes.Equal(x, y) {
				t.Fatalf("seed %d: %s differs between runs", seed, name)
			}
		}
		if ra.Verdict == VerdictFail {
			t.Fatalf("seed %d: unplanted run failed: %s %s", seed, ra.Class, ra.Reason)
		}
	}
}

// The record is canonical JSON in the documented format with every field.
func TestSimFaultsRecordCanonical(t *testing.T) {
	t.Parallel()
	opt := faultOpts(t, 3)
	r, err := RunFaults(t, opt)
	if err != nil {
		t.Fatal(err)
	}
	raw := readFile(t, filepath.Join(opt.Dir, "seed-3.json"))
	if !bytes.Equal(raw, r.Record) {
		t.Fatal("returned record differs from the written one")
	}
	var doc map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"format", "runner", "seed", "streams", "layout", "bounds", "families", "plan", "faults", "verdict", "reason", "checks", "oracle", "overlap", "trace", "epochs", "decisions"} {
		if _, ok := doc[k]; !ok {
			t.Fatalf("record lacks %q", k)
		}
	}
	if doc["format"] != RecordFormat {
		t.Fatalf("format %v", doc["format"])
	}
	again, _ := canonicalJSON(doc)
	if !bytes.Equal(again, raw) {
		t.Fatal("record is not canonical (sorted keys)")
	}
}

// A planted oracle bug fails, keeps its artefacts and is minimised to a
// history no longer than the original.
func TestSimFaultsPlantedBugMinimized(t *testing.T) {
	t.Parallel()
	opt := faultOpts(t, 5)
	opt.plant = func(tr *sim.ConcurrentTrace) {
		last := &tr.Reads[len(tr.Reads)-1].View
		for i := range last.Objects {
			if last.Objects[i].Kind == 1 { // regular file: fabricate one byte
				last.Objects[i].Data = append(last.Objects[i].Data, 'X')
				last.Objects[i].Size++
			}
		}
	}
	r, err := RunFaults(t, opt)
	if err != nil {
		t.Fatal(err)
	}
	if r.Verdict != VerdictFail || r.Class != "oracle" {
		t.Fatalf("planted bug: verdict %s class %s (%s)", r.Verdict, r.Class, r.Reason)
	}
	var orig sim.ConcurrentTrace
	if orig, err = sim.DecodeConcurrentTrace(bytes.NewReader(readFile(t, filepath.Join(opt.Dir, "trace-5.json")))); err != nil {
		t.Fatal(err)
	}
	var min minimizedRecord
	if err := json.Unmarshal(readFile(t, filepath.Join(opt.Dir, "minimized-5.json")), &min); err != nil {
		t.Fatal(err)
	}
	if min.Format != MinimizedFormat || min.Class != "oracle" {
		t.Fatalf("minimized %s class %s", min.Format, min.Class)
	}
	if len(min.Trace.Calls)+len(min.Trace.Reads) > len(orig.Calls)+len(orig.Reads) || len(min.Faults) > opt.Faults {
		t.Fatalf("minimized longer than original: %d+%d calls/reads vs %d+%d", len(min.Trace.Calls), len(min.Trace.Reads), len(orig.Calls), len(orig.Reads))
	}
	if len(min.Trace.Calls) >= len(orig.Calls) {
		t.Fatalf("no call removed: %d of %d", len(min.Trace.Calls), len(orig.Calls))
	}
	if rep := sim.CheckConcurrentHistory(t.Context(), min.Trace, sim.ConcurrentLimits{States: 500000}); rep.Verdict != sim.ConcurrentFail {
		t.Fatalf("minimized trace no longer fails: %s", rep.Verdict)
	}
}

// Negative: a held message that is never released leaves the world stuck,
// which the runner reports as FAIL (eventual progress), not as BLOCKED.
func TestSimFaultsUnhealedHoldIsStuck(t *testing.T) {
	t.Parallel()
	opt := faultOpts(t, 2)
	opt.Faults, opt.only, opt.noHeal = 1, "hold", true
	r, err := RunFaults(t, opt)
	if err != nil {
		t.Fatal(err)
	}
	if r.Verdict != VerdictFail || r.Class != "stuck" {
		t.Fatalf("unhealed hold: verdict %s class %s (%s)", r.Verdict, r.Class, r.Reason)
	}
}

// Negative: out-of-bound options are refused before anything runs.
func TestSimFaultsBounds(t *testing.T) {
	t.Parallel()
	for name, mut := range map[string]func(*FaultOptions){
		"calls":  func(o *FaultOptions) { o.Calls = 13 },
		"few":    func(o *FaultOptions) { o.Calls = 1 },
		"faults": func(o *FaultOptions) { o.Faults = 9 },
		"layout": func(o *FaultOptions) { o.Layout = Rotations },
		"dir":    func(o *FaultOptions) { o.Dir = "" },
	} {
		opt := faultOpts(t, 1)
		mut(&opt)
		if _, err := RunFaults(t, opt); err == nil {
			t.Fatalf("%s: out-of-bound options accepted", name)
		}
	}
}

// TestSimFaultsRun is the mage simFaults entry point: HOMELABFS_SIM_SEED
// (default 1) and HOMELABFS_SIM_RUNS (default 2, maximum 64) select the
// seeds, HOMELABFS_SIM_OUT the run-owned output directory (default a test
// temporary directory). Any FAIL verdict fails the test after its record,
// trace and minimised history are written.
func TestSimFaultsRun(t *testing.T) {
	t.Parallel()
	seed, runs := envUint(t, "HOMELABFS_SIM_SEED", 1), envUint(t, "HOMELABFS_SIM_RUNS", 2)
	if runs < 1 || runs > 64 {
		t.Fatalf("HOMELABFS_SIM_RUNS %d outside 1..64", runs)
	}
	dir := os.Getenv("HOMELABFS_SIM_OUT")
	if dir == "" {
		dir = t.TempDir()
	}
	for s := seed; s < seed+runs; s++ {
		opt := FaultOptions{Seed: s, Layout: -1, Calls: 8, Faults: MaxFaults, Dir: dir, Runner: os.Getenv("HOMELABFS_SIM_RUNNER")}
		r, err := RunFaults(t, opt)
		if err != nil {
			t.Fatalf("seed %d: %v", s, err)
		}
		t.Logf("seed %d: %s %s %s", s, r.Verdict, r.Class, r.Reason)
		if r.Verdict == VerdictFail {
			t.Errorf("seed %d failed (%s): %s; artefacts in %s", s, r.Class, r.Reason, dir)
		}
	}
}

func envUint(t *testing.T, name string, def uint64) uint64 {
	v := os.Getenv(name)
	if v == "" {
		return def
	}
	n, err := strconv.ParseUint(v, 10, 64)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return n
}
