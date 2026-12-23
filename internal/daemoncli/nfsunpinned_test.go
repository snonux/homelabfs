package daemoncli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

// serveOnce runs nfs-serve until its ready line and returns that line and the log.
func serveOnce(t *testing.T, config string) (ready map[string]any, log string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	var line, logs bytes.Buffer
	started := writerFunc(func(p []byte) (int, error) { cancel(); return line.Write(p) })
	err := Run(ctx, []string{"nfs-serve", "--config", config, "--disposable-validation"}, started, &logs)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.NewDecoder(&line).Decode(&ready); err != nil {
		t.Fatalf("no ready line: %v; log %s", err, logs.String())
	}
	return ready, logs.String()
}

// wantUnpinnedShown: the ready line and the log name nfs_unpinned_reads if it
// is on, and neither does if it is off.
func wantUnpinnedShown(t *testing.T, config string, on bool) {
	t.Helper()
	ready, log := serveOnce(t, config)
	value, named := ready["unpinned_reads"]
	if named != on || on && value != true {
		t.Errorf("set to %v, the ready line is %v", on, ready)
	}
	if strings.Contains(log, `"nfs_unpinned_reads":true`) != on || strings.Contains(log, "unpinned") != on {
		t.Errorf("set to %v, the log is %s", on, log)
	}
}

// A run shows whether its reads were measured without pins (task 3d5, review N2).
func TestNFSServeShowsUnpinnedReads(t *testing.T) {
	withTestLoopback(t)
	for _, on := range []bool{false, true} {
		_, config := nfsFixture(t, func(c *Config) {
			loopbackNFS(t, "127.0.0.1")(c)
			c.NFSUnpinnedReads = on
		})
		wantUnpinnedShown(t, config, on)
	}
}

func TestCSIServeShowsUnpinnedReads(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	for _, on := range []bool{false, true} {
		r.c.NFSUnpinnedReads = on
		raw, err := json.Marshal(r.c)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(r.config, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		wantUnpinnedShown(t, r.config, on)
	}
}
