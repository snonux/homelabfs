//go:build linux

package csicommand

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// The end of the credentials is in the log at the start, as a warning on each of
// the last 14 days, and as an error from then on.
func TestCredentialsEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var log logBuffer
		ends := time.Now().Add(30 * 24 * time.Hour)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			watchExpiry(ctx, ends, slog.New(slog.NewTextHandler(&log, nil)))
		}()
		at := func(day int, want map[string]int) {
			t.Helper()
			time.Sleep(time.Until(ends.Add(time.Duration(day-30)*24*time.Hour + time.Minute)))
			synctest.Wait()
			for level, n := range want {
				if got := strings.Count(log.String(), "level="+level); got != n {
					t.Errorf("day %d: %d lines of %s, want %d:\n%s", day, got, level, n, log.String())
				}
			}
			if !strings.Contains(log.String(), ends.UTC().Format(time.RFC3339)) {
				t.Errorf("day %d: the log does not name the end", day)
			}
		}
		at(0, map[string]int{"INFO": 1, "WARN": 0, "ERROR": 0})
		at(15, map[string]int{"INFO": 1, "WARN": 0, "ERROR": 0})
		at(16, map[string]int{"INFO": 1, "WARN": 1, "ERROR": 0})
		at(20, map[string]int{"INFO": 1, "WARN": 5, "ERROR": 0})
		at(30, map[string]int{"INFO": 1, "WARN": 14, "ERROR": 1})
		at(32, map[string]int{"INFO": 1, "WARN": 14, "ERROR": 3})
		cancel()
		<-done
	})
}

// The service itself says it, and the metrics file has it.
func TestCredentialsEndIsShown(t *testing.T) {
	r := newNodeRig(t)
	r.config.metrics = t.TempDir()
	r.ends = time.Unix(4000000000, 0)
	_, stop := r.start(t)
	must(t, stop())
	raw, err := os.ReadFile(filepath.Join(r.config.metrics, "homelabfs-csi-worker-a.prom"))
	must(t, err)
	if !strings.Contains(string(raw), "\nhomelabfs_csi_credentials_expiry_timestamp_seconds 4000000000\n") &&
		!strings.Contains(string(raw), "\nhomelabfs_csi_credentials_expiry_timestamp_seconds 4e+09\n") {
		t.Errorf("metrics:\n%s", raw)
	}
	if !strings.Contains(r.log.String(), "2096-10-02T07:06:40Z") {
		t.Errorf("log:\n%s", r.log.String())
	}
	// The alert rule names this gauge and warns as early as the log.
	rules, err := os.ReadFile("../../docs/ops/alerts/homelabfs.rules.yml")
	must(t, err)
	if want := fmt.Sprintf("expr: %s - time() < %d\n", expiryMetric(r.ends).Name, expiryWarning/time.Second); !strings.Contains(string(rules), want) {
		t.Errorf("no rule has %q", want)
	}
}

func TestKubeletDirArgument(t *testing.T) {
	good := []string{"--endpoint=unix:///run/p/csi.sock", "--cluster=" + cluster, "--worker=worker-a", "--host-api=10.9.0.1:7443", "--credentials=/etc/c", "--state=/var/s"}
	if c, err := parseNode(good); err != nil || c.kubelet != "/var/lib/kubelet" {
		t.Error("default:", c.kubelet, err)
	}
	if c, err := parseNode(append(slices.Clone(good), "--kubelet-dir=/data/kubelet")); err != nil || c.kubelet != "/data/kubelet" {
		t.Error(c.kubelet, err)
	}
	for _, bad := range []string{"--kubelet-dir=", "--kubelet-dir=k", "--kubelet-dir=/", "--kubelet-dir=/a/../b", "--kubelet-dir=/var", "--kubelet-dir=/etc/c/k"} {
		if _, err := parseNode(append(slices.Clone(good), bad)); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
	launch := []string{"--node=n", "--nodes=/c/n", "--install-dir=/i"}
	for _, bad := range []string{"--kubelet-dir=k", "--kubelet-dir=/$HOME"} {
		if _, err := parseLaunch(append(slices.Clone(launch), bad)); err == nil {
			t.Errorf("node-launch: %s was accepted", bad)
		}
	}
	// The launcher hands it on, and the socket is below it.
	c, err := parseLaunch(append(launch, "--kubelet-dir=/data/kubelet"))
	if err != nil {
		t.Fatal(err)
	}
	argv := nodeArgv("NAME", parseID(t, cluster), nodeEntry{Node: "n", Worker: "worker-a", HostAPI: "10.9.0.1:7443"}, "", c.kubelet)
	n, err := parseNode(argv[2:])
	if err != nil || n.kubelet != "/data/kubelet" || n.socket != "/data/kubelet/plugins/csi.homelabfs.buetow.org/csi.sock" {
		t.Fatalf("%q: %+v %v", argv, n, err)
	}
}

func TestKubeletDirIsChecked(t *testing.T) {
	r := newNodeRig(t)
	must(t, os.Chmod(r.config.kubelet, 0o777))
	wantError(t, r.run(t)(), "can be changed")
	r.config.kubelet = filepath.Join(t.TempDir(), "none")
	wantError(t, r.run(t)(), "no such file")
}
