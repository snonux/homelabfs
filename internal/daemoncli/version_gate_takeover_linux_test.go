//go:build linux

package daemoncli

import (
	"encoding/binary"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/compat/simtest"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// firstBelow is a file of the control directory of c whose path has all of these parts.
func firstBelow(t *testing.T, c Config, parts ...string) string {
	t.Helper()
	found := ""
	err := filepath.WalkDir(c.ControlDir, func(name string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || found != "" {
			return err
		}
		for _, part := range parts {
			if !strings.Contains(strings.TrimPrefix(name, c.ControlDir), part) {
				return nil
			}
		}
		found = name
		return nil
	})
	if err != nil || found == "" {
		t.Fatalf("no file with %v: %v", parts, err)
	}
	return found
}

func rewritten(t *testing.T, name string, change func([]byte) []byte) {
	t.Helper()
	raw, err := os.ReadFile(name) //nolint:gosec // of this test
	if err == nil {
		err = os.WriteFile(name, change(raw), 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// The upgrade of docs/Upgrade.md with one build in both places: B and then C start again with --version-gate, one takeover follows, and A
// comes back with it too. Then a later format, a name that nobody knows and another volume are each refused before the start writes anything.
func TestVersionGateOverATakeover(t *testing.T) {
	l := newAgainLab(t)
	gated := func(m int) {
		t.Helper()
		l.p.ontoCopy(m)
		opts := l.opts()
		opts.versionGate = true
		l.startOne(m, opts)
		l.p.lives[m] = append(l.p.lives[m], launchOf(l.serves[m]))
		if !strings.Contains(l.logs[m].String(), "version gate: this build reads all") {
			t.Fatalf("daemon %d says nothing of the gate", m)
		}
	}
	l.stopOne(1)
	gated(1)
	l.moves() // A and C go on
	l.stopOne(2)
	gated(2)
	l.takesOver("--cold")
	l.servesFiles()
	l.stopOne(2)

	c := l.configs[2]
	// A frame that a stop of the guest cut is no matter of versions.
	frame := firstBelow(t, c, "origin-v3", ".hfsn")
	whole, err := os.ReadFile(frame) //nolint:gosec // of this test
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{0, 5, 9, 20, len(whole) - 1} {
		rewritten(t, frame, func([]byte) []byte { return whole[:n] })
		if err := gateSays(t, c); err != nil {
			t.Errorf("a frame that ends behind %d bytes: %v", n, err)
		}
	}
	rewritten(t, frame, func([]byte) []byte { return whole })
	if err := gateSays(t, c); err != nil {
		t.Fatal(err)
	}

	later := func(at int) func([]byte) []byte {
		return func(raw []byte) []byte { binary.BigEndian.PutUint16(raw[at:], 9); return raw }
	}
	for name, x := range map[string]struct {
		file   string
		change func([]byte) []byte
		reason string
	}{
		"frame":       {frame, later(8), "UNSUPPORTED_VERSION"},
		"cut frame":   {frame, func(raw []byte) []byte { return later(8)(raw)[:30] }, "CORRUPT"}, // no later format may pass as a cut end
		"answer":      {firstBelow(t, c, participant.Directory+"/"), later(8), "UNSUPPORTED_VERSION"},
		"ask":         {firstBelow(t, c, participant.AskDirectory+"/"), later(10), "UNSUPPORTED_VERSION"},
		"log":         {firstBelow(t, c, transition.Directory+"/"), later(8), "UNSUPPORTED_VERSION"},
		"seal":        {firstBelow(t, c, ".seal"), later(4 + 8), "UNSUPPORTED_VERSION"},
		"authority":   {firstBelow(t, c, "authority.successor-"), later(8), "UNSUPPORTED_VERSION"},
		"base":        {firstBelow(t, c, "authority.base-"), func(raw []byte) []byte { return append([]byte("HOMELABFS-SUCCESSOR-BASE/2\n"), raw...) }, "UNSUPPORTED_VERSION"},
		"cluster":     {filepath.Join(c.ControlDir, "cluster.json"), func([]byte) []byte { return []byte(`{"format_version":17}`) }, "UNSUPPORTED_VERSION"},
		"other":       {firstBelow(t, c, participant.JoinDirectory), func(raw []byte) []byte { return append([]byte("HFSNEWX\x00"), raw[8:]...) }, "UNSUPPORTED_VERSION"},
		"launch file": {firstBelow(t, c, "incarnations/"), func([]byte) []byte { return []byte(`{"format_version":2}`) }, "UNSUPPORTED_VERSION"},
	} {
		raw, err := os.ReadFile(x.file)
		if err != nil {
			t.Fatal(err)
		}
		rewritten(t, x.file, x.change)
		if err := gateSays(t, c); err == nil || !strings.Contains(err.Error(), x.reason) || !strings.Contains(err.Error(), filepath.Base(x.file)) {
			t.Errorf("a later %s: %v", name, err)
		}
		rewritten(t, x.file, func([]byte) []byte { return raw })
	}
	for _, name := range []string{"transition-v2", "normal-journal/origin-v4"} {
		if err := os.Mkdir(filepath.Join(c.ControlDir, name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := gateSays(t, c); err == nil || !strings.Contains(err.Error(), "UNSUPPORTED_VERSION: "+name) {
			t.Errorf("%s: %v", name, err)
		}
		if err := os.Remove(filepath.Join(c.ControlDir, name)); err != nil {
			t.Fatal(err)
		}
	}
	other := c
	other.VolumeID = uuidN(99).String()
	if err := gateSays(t, other); err == nil || !strings.Contains(err.Error(), "FOREIGN") {
		t.Errorf("another volume: %v", err)
	}
	if err := gateSays(t, c); err != nil {
		t.Fatal(err)
	}
}

// gateSays is what a start with the gate finds before it writes anything.
func gateSays(t *testing.T, c Config) error {
	t.Helper()
	before, err := simtest.Hashes(c.ControlDir)
	if err != nil {
		t.Fatal(err)
	}
	opts := defaultServeOptions
	opts.versionGate = true
	said := (&replicationServe{opts: opts, log: slog.New(slog.NewTextHandler(io.Discard, nil))}).versionInventory(c)(uuidN(1))
	after, err := simtest.Hashes(c.ControlDir)
	if err != nil {
		t.Fatal(err)
	}
	if diff := simtest.DiffHashes(before, after); len(diff) != 0 {
		t.Errorf("the gate changed %v", diff)
	}
	return said
}
