//go:build linux

package csicommand

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/metrics"
	"git.buetow.org/homelabfs/internal/nodemount"
)

func TestMetricsArgument(t *testing.T) {
	good := []string{"--endpoint=unix:///run/p/csi.sock", "--cluster=" + cluster, "--worker=worker-a", "--host-api=10.9.0.1:7443", "--credentials=/etc/c", "--state=/var/s"}
	if c, err := parseNode(good); err != nil || c.metrics != "" {
		t.Fatal("metrics are not off by default:", c.metrics, err)
	}
	if c, err := parseNode(append(slices.Clone(good), "--metrics-dir=/var/m")); err != nil || c.metrics != "/var/m" {
		t.Fatal(c.metrics, err)
	}
	for _, bad := range []string{"--metrics-dir=", "--metrics-dir=m", "--metrics-dir=/var/s/m", "--metrics-dir=/etc/c"} {
		if _, err := parseNode(append(slices.Clone(good), bad)); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
	// The launcher hands it on, and adds nothing without it.
	launch := []string{"--node=n", "--nodes=/c/n", "--install-dir=/i"}
	c, err := parseLaunch(launch)
	if err != nil || c.metrics != "" {
		t.Fatal(c, err)
	}
	c, err = parseLaunch(append(launch, "--metrics-dir=/var/m"))
	must(t, err)
	entry := nodeEntry{Node: "n", Worker: "worker-a", HostAPI: "10.9.0.1:7443"}
	argv := nodeArgv("NAME", parseID(t, cluster), entry, c.metrics, "")
	if argv[len(argv)-1] != "--metrics-dir=/var/m" {
		t.Fatal(argv)
	}
	if _, err := parseNode(argv[2:]); err != nil {
		t.Fatal(err)
	}
}

func TestMetricsFile(t *testing.T) {
	r := newNodeRig(t)
	r.every, r.config.metrics = 20*time.Millisecond, t.TempDir()
	name := filepath.Join(r.config.metrics, "homelabfs-csi-worker-a.prom")
	// What a kill left is no obstacle, and a link there is not followed.
	target := filepath.Join(t.TempDir(), "target")
	must(t, os.Symlink(target, filepath.Join(r.config.metrics, metricsTemp)))
	_, stop := r.start(t)
	eventually(t, "the first file", func() bool { _, err := os.Stat(name); return err == nil })
	r.guest.observe(nodemount.Record{ID: nodemount.Identity{Volume: volume, View: "music-writer"}}, nodemount.Wait{Attempts: 3, Outcome: nodemount.OutcomeUnmounted, Done: 2 * time.Second})
	const want = `homelabfs_csi_umount_attempts_total{outcome="unmounted",view="music-writer",volume="` + volume + `"} 3`
	eventually(t, "the wait is in the file", func() bool { raw, err := os.ReadFile(name); return err == nil && strings.Contains(string(raw), want) })
	must(t, stop())
	// The next driver counts from zero, and writes once more when it stops.
	r.every = time.Hour
	_, stop = r.start(t)
	r.guest.observe(nodemount.Record{ID: nodemount.Identity{Volume: volume, View: "music-writer"}}, nodemount.Wait{Attempts: 1, Outcome: nodemount.OutcomeUnmounted})
	must(t, stop())
	raw, err := os.ReadFile(name)
	must(t, err)
	if !strings.Contains(string(raw), strings.TrimSuffix(want, "3")+"1") {
		t.Fatalf("%s", raw)
	}
	if _, err := metrics.Parse(raw); err != nil {
		t.Fatal(err)
	}
	files, err := os.ReadDir(r.config.metrics)
	if st, statErr := os.Lstat(name); err != nil || statErr != nil || len(files) != 1 || st.Mode() != 0o644 {
		t.Fatal(files, err, statErr)
	}
	if _, err := os.Lstat(target); err == nil {
		t.Fatal("a link was followed")
	}
}

func TestMetricsDirectoryOfOthers(t *testing.T) {
	r := newNodeRig(t)
	r.config.metrics = t.TempDir()
	must(t, os.Chmod(r.config.metrics, 0o777))
	wantError(t, r.run(t)(), "can be changed")
	if _, err := os.Lstat(r.config.socket); err == nil {
		t.Fatal("the service started all the same")
	}
}
