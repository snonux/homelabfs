package daemoncli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"testing"
)

// Leaked references (task q55, N3; review 555): references the front end
// failed to drop count against the service's lookup and handle limits, so
// nfs-status reports them and the lifetime logs the count when it closes.
// The new key is additive: every earlier key of the nfs observation stays.
func TestNFSServeReportsLeakedReferences(t *testing.T) {
	withTestLoopback(t)
	c, file := nfsFixture(t, loopbackNFS(t, "127.0.0.1"))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	pr, pw := io.Pipe()
	var logs bytes.Buffer // read only after Run returned
	done := make(chan error, 1)
	go func() {
		err := Run(ctx, []string{"nfs-serve", "--config", file, "--disposable-validation"}, pw, &logs)
		_ = pw.CloseWithError(io.EOF)
		done <- err
	}()
	var ready map[string]any
	if err := json.NewDecoder(pr).Decode(&ready); err != nil {
		cancel()
		t.Fatal("no ready line:", err, <-done)
	}
	go func() { _, _ = io.Copy(io.Discard, pr) }()
	client := dialRPC(t, c.NFSListen)
	client.mountRoot(t)

	var out strings.Builder
	if err := Run(t.Context(), []string{"nfs-status", "--config", file}, &out, io.Discard); err != nil {
		t.Fatal("nfs-status:", err)
	}
	var status map[string]any
	if err := json.Unmarshal([]byte(out.String()), &status); err != nil {
		t.Fatal(err)
	}
	keys := make([]string, 0, len(status))
	for k := range status {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	// binary_sha256 comes a moment after the start; checkRootAndBinary waits for it.
	// So do the answers of the disk and the look at old workspaces; TestSelfReportOfNFSServe waits for them.
	keys = slices.DeleteFunc(keys, func(k string) bool {
		return slices.Contains([]string{"binary_sha256", "disk_bytes", "history_disk_bytes", "disk_age_seconds", "old_workspaces_removed", "old_workspaces_kept"}, k)
	})
	want := []string{"accepted_connections", "calls", "client", "domain_closed", "dropped_replies", "enabled", "epoch", "host", "jukebox_replies",
		"leaked_references", "limited_connections", "listen", "logical_bytes", "max_connections", "open_connections", "refused_connections", "reserve_bytes", "root_file_id", "serving", "used_bytes"}
	if !slices.Equal(keys, want) || status["leaked_references"] != float64(0) {
		t.Fatalf("nfs-status keys %v (want %v), leaked_references %v", keys, want, status["leaked_references"])
	}

	go func() { _, _ = client.r.ReadByte(); _ = client.conn.Close() }()
	cancel()
	if err := <-done; err != nil {
		t.Fatal("stop:", err)
	}
	var closed map[string]any
	for sc := bufio.NewScanner(&logs); sc.Scan(); {
		var line map[string]any
		if json.Unmarshal(sc.Bytes(), &line) == nil && line["msg"] == "NFS front end closed" {
			closed = line
		}
	}
	if closed == nil || closed["leaked_references"] != float64(0) || closed["level"] != "INFO" {
		t.Fatalf("close log line %v in\n%s", closed, logs.String())
	}
}
