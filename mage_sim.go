//go:build mage

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/magefile/mage/sh"
)

// SimHistory checks the external oracle and bounded seeded real local-service
// scenarios. HOMELABFS_SIM_SEED (default 1) and HOMELABFS_SIM_CASES (default 8,
// maximum 64) select replay. This opens no lab, VM, FUSE mount or remote service.
func SimHistory() error {
	return sh.RunWithV(map[string]string{"GOMAXPROCS": "2"}, "go", "test", "./internal/sim", "-run", "^(TestHistory.*|TestScenario.*|TestSeededLocalHistoryScenarios|TestLocalHistory.*)$", "-count=1", "-timeout=120s", "-v")
}

// SimTransactions checks the real transaction ledger against an external namespace
// oracle on three disposable simulator nodes. Seed/count select 1..32 bounded
// scenarios; this target opens no OS sockets, lab, VM or FUSE mount.
func SimTransactions() error {
	return sh.RunWithV(map[string]string{"GOMAXPROCS": "2"}, "go", "test", "./internal/sim", "-run", "^TestTransaction", "-count=1", "-timeout=120s", "-v")
}

// simSuitePackages registers the deterministic R/F simulator suites: the
// simtest world (R01-R10, F01, F02, F04 and the runner's own tests) and the
// pure recovery fixtures (R08, R09). A later suite registers by adding its
// package here.
var simSuitePackages = []string{"./internal/replication/simtest", "./internal/recovery/loss", "./internal/recovery/fullrestart"}

// SimSuites runs the deterministic R/F simulator set (SN07). The bounded
// random runner's seeded entry point is left to SimFaults. This opens no lab,
// VM, FUSE mount or OS socket.
func SimSuites() error {
	args := append([]string{"test"}, simSuitePackages...)
	args = append(args, "-skip", "^TestSimFaultsRun$", "-count=1", "-timeout=900s")
	return sh.RunWithV(map[string]string{"GOMAXPROCS": "2"}, "go", args...)
}

// SimFaults runs the bounded random-fault runner (SN07, Simulation.md
// "Random fault runner"). HOMELABFS_SIM_SEED (default 1) and
// HOMELABFS_SIM_RUNS (default 8, maximum 64) select the seeds;
// HOMELABFS_SIM_OUT names the run-owned output directory, which must lie
// outside the repository (default: a new temporary directory). Records,
// traces and minimised histories stay there; nothing is deleted on failure.
func SimFaults() error {
	out, err := simFaultsDir()
	if err != nil {
		return err
	}
	runner, err := sh.Output("git", "rev-parse", "HEAD")
	if err != nil {
		runner = "unknown"
	}
	runs := os.Getenv("HOMELABFS_SIM_RUNS")
	if runs == "" {
		runs = "8"
	}
	fmt.Println("sim faults output:", out)
	env := map[string]string{"GOMAXPROCS": "2", "HOMELABFS_SIM_OUT": out, "HOMELABFS_SIM_RUNNER": runner, "HOMELABFS_SIM_RUNS": runs}
	return sh.RunWithV(env, "go", "test", "./internal/replication/simtest", "-run", "^TestSimFaultsRun$", "-count=1", "-timeout=900s", "-v")
}

// simFaultsDir returns the absolute run-owned output directory and refuses
// one inside the repository.
func simFaultsDir() (string, error) {
	out := os.Getenv("HOMELABFS_SIM_OUT")
	if out == "" {
		return os.MkdirTemp("", "homelabfs-sim-faults-")
	}
	abs, err := filepath.Abs(out)
	if err != nil {
		return "", err
	}
	repo, err := filepath.Abs(".")
	if err != nil {
		return "", err
	}
	if abs == repo || strings.HasPrefix(abs, repo+string(filepath.Separator)) {
		return "", fmt.Errorf("HOMELABFS_SIM_OUT %s lies inside the repository", abs)
	}
	return abs, nil
}
