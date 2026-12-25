package daemoncli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The configuration that tools/lab/nfs7-serve.sh writes (volume-init), taken
// from the tool's own text: its printf format, and what it adds for a run of
// the kind canary (task rk5, CN3 of docs/design/Canary-plan.md).
var (
	serveToolFormat = regexp.MustCompile(`printf '(\{"format_version":1,[^']*\}\\n)'`)
	serveToolCanary = regexp.MustCompile(`canary-\*\) MORE_KEYS='([^']*)'`)
)

// serveToolConfig fills the tool's format as the tool does, with more as its
// last argument, and returns the file.
func serveToolConfig(t *testing.T, more string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "tools", "lab", "nfs7-serve.sh"))
	if err != nil {
		t.Fatal(err)
	}
	format := serveToolFormat.FindSubmatch(raw)
	if format == nil {
		t.Fatal("nfs7-serve.sh: the printf of its configuration was not found")
	}
	if n := strings.Count(string(format[1]), "%s"); n != 9 {
		t.Fatalf("nfs7-serve.sh: its configuration takes %d values, this test fills 9", n)
	}
	text := fmt.Sprintf(strings.ReplaceAll(string(format[1]), `\n`, "\n"),
		"0f0e0d0c-0b0a-4908-8706-050403020100", "1f0e0d0c-0b0a-4908-8706-050403020100", "w6", "w6", "w6",
		"127.0.0.1:32049", "127.0.0.2", "67108864", more)
	file := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

// The daemon reads what the tool writes for a canary, with every key known
// to it (the loader refuses an unknown one), and metrics is on. For any other
// run the tool adds nothing and metrics stays off.
func TestServeToolConfigOfACanaryTurnsMetricsOn(t *testing.T) {
	withTestLoopback(t) // the lab's addresses stay out of this file
	raw, err := os.ReadFile(filepath.Join("..", "..", "tools", "lab", "nfs7-serve.sh"))
	if err != nil {
		t.Fatal(err)
	}
	more := serveToolCanary.FindSubmatch(raw)
	if more == nil {
		t.Fatal("nfs7-serve.sh: what a canary's configuration has more was not found")
	}
	if string(more[1]) != `,"metrics":true` {
		t.Fatalf("a canary's configuration has more than metrics: %s", more[1])
	}
	for _, tc := range []struct {
		name, more string
		metrics    bool
	}{{"window", "", false}, {"canary", string(more[1]), true}} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := loadExportConfig(context.Background(), serveToolConfig(t, tc.more))
			if err != nil {
				t.Fatalf("the daemon refuses the tool's configuration: %v", err)
			}
			if c.Metrics != tc.metrics || c.Trim || c.NFSLogicalBytes != 67108864 {
				t.Fatalf("metrics %v (want %v), trim %v, logical bytes %d", c.Metrics, tc.metrics, c.Trim, c.NFSLogicalBytes)
			}
		})
	}
	if _, err := loadExportConfig(context.Background(), serveToolConfig(t, `,"metricz":true`)); err == nil {
		t.Fatal("the loader took a key that it does not know: this test proves nothing")
	}
}
