//go:build linux

package csicommand

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunRefusesWithoutAMode(t *testing.T) {
	for _, args := range [][]string{nil, {""}, {"--help"}, {"serve"}} {
		wantError(t, Run(t.Context(), args, io.Discard), "usage")
	}
}

// Until the services are wired, every mode refuses after its checks have passed.
func TestRunRefusesByDefault(t *testing.T) {
	config := file(t, goodNodes)
	install := t.TempDir()
	for _, args := range [][]string{
		{"controller", "--endpoint=unix://" + filepath.Join(t.TempDir(), "s"), "--views=" + file(t, goodViews)},
		{"node-launch", "--node=worker-a.example.invalid", "--nodes=" + config, "--install-dir=" + install},
	} {
		wantError(t, Run(t.Context(), args, io.Discard), "not built yet")
	}
	if os.Geteuid() == 0 {
		wantError(t, Run(t.Context(), nodeArgs(t, "worker-a"), io.Discard), "not built yet")
	}
	if left, err := os.ReadDir(install); err != nil || len(left) != 0 {
		t.Fatal(left, err)
	}
}

func nodeArgs(t *testing.T, certificate string) []string {
	t.Helper()
	state := t.TempDir()
	must(t, os.Chmod(state, 0o700))
	return []string{"node", "--endpoint=unix://" + filepath.Join(t.TempDir(), "s"), "--cluster=" + cluster, "--worker=worker-a", "--host-api=10.9.0.1:7443",
		"--credentials=" + credentials(t, newAuthority(t), nodeCertificate(t, certificate)), "--state=" + state}
}

func TestRunChecks(t *testing.T) {
	config := file(t, goodNodes)
	wantError(t, Run(t.Context(), []string{"node-launch", "--node=other", "--nodes=" + config, "--install-dir=" + t.TempDir()}, io.Discard), "is not in the file")
	open := t.TempDir()
	must(t, os.Chmod(open, 0o777))
	wantError(t, Run(t.Context(), []string{"node-launch", "--node=worker-a.example.invalid", "--nodes=" + config, "--install-dir=" + open}, io.Discard), "can be changed")
	twice := strings.Replace(goodViews, "music-reader", "music-writer", 1)
	wantError(t, Run(t.Context(), []string{"controller", "--endpoint=unix:///x/s", "--views=" + file(t, twice)}, io.Discard), "twice")
	if os.Geteuid() != 0 {
		wantError(t, Run(t.Context(), nodeArgs(t, "worker-a"), io.Discard), "root")
		return
	}
	// The certificate of another worker.
	args := nodeArgs(t, "worker-b")
	wantError(t, Run(t.Context(), args, io.Discard), "certificate is not worker worker-a's")
	if left, err := os.ReadDir(strings.TrimPrefix(args[len(args)-1], "--state=")); err != nil || len(left) != 0 {
		t.Fatal("a refused start made something:", left, err)
	}
}
