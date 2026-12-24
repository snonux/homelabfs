package daemoncli

import (
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/keptstore"
)

// Cures of the review of rc5: N3, replication beside trim, and the one reader of REUSE.

// TestReplicationSeesTrimStartedMeanwhile is the other half of the race of
// TestRC5ReviewReplicationStartsDuringFirstTrimStart: REUSE comes after
// replication-serve read its configuration. It looks again once its own journal is
// there, and starts no node.
func TestReplicationSeesTrimStartedMeanwhile(t *testing.T) {
	s := newServeCluster(t)
	c := s.configs[0]
	loaded, err := loadConfig(t.Context(), filepath.Join(filepath.Dir(c.ControlDir), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(workspacesDir(c), 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(workspacesDir(c), keptstore.Pointer), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	serve, err := startReplicationServe(t.Context(), loaded, slog.New(slog.NewJSONHandler(io.Discard, nil)), defaultServeOptions)
	if err == nil {
		t.Fatal(errors.Join(errors.New("replication started beside trim"), serve.node.Close()))
	}
	if !strings.Contains(err.Error(), "this volume ran with trim") {
		t.Fatal(err)
	}
	if !present(filepath.Join(c.ControlDir, "normal-journal")) {
		t.Fatal("it looked before a start with trim could see it")
	}
}

// TestReplicationNeedsWholeJournal: a volume with its whole journal is accepted, and
// so is a node without the volume. Without REUSE the journal decides, and one that
// cannot be read is refused.
func TestReplicationNeedsWholeJournal(t *testing.T) {
	c, config, _ := trimmedByKey(t)
	whole := trimVolume(t)
	wholeConfig := filepath.Join(filepath.Dir(whole.VolumeDir), "config.json")
	load := func(name string, c Config) error {
		writeAllOrigin(t, name, replicated(c))
		_, err := loadConfig(t.Context(), name)
		return err
	}
	if err := load(wholeConfig, whole); err != nil {
		t.Fatalf("a whole journal: %v", err)
	}
	none := whole
	none.VolumeDir = filepath.Join(filepath.Dir(whole.VolumeDir), "none")
	if err := load(wholeConfig, none); err != nil {
		t.Fatalf("no volume: %v", err)
	}
	if err := os.Rename(filepath.Join(whole.VolumeDir, "volume.json"), filepath.Join(whole.VolumeDir, "away")); err != nil {
		t.Fatal(err)
	}
	err := load(wholeConfig, whole)
	if err == nil {
		t.Fatal("no volume.json, and accepted")
	}
	said, _, _ := strings.Cut(err.Error(), ": ")
	inTrimRunbook(t, strings.ReplaceAll(said, filepath.Dir(whole.ControlDir), "DIR"))
	if err := os.Remove(filepath.Join(workspacesDir(c), keptstore.Pointer)); err != nil {
		t.Fatal(err)
	}
	err = load(config, c)
	if err == nil {
		t.Fatal("a trimmed journal without REUSE is accepted")
	}
	inTrimRunbook(t, strings.ReplaceAll(err.Error(), filepath.Dir(c.ControlDir), "DIR"))
}

// TestDanglingPointerRefusedAtOnce: a REUSE that is a link to nothing is refused by
// name, with both keys, over a whole journal too, before the start makes a workspace.
func TestDanglingPointerRefusedAtOnce(t *testing.T) {
	c := trimVolume(t)
	c.Trim = true
	closeTrimVolume(t, openTrimVolume(t, c))
	away, _ := linkPointer(t, c)
	away()
	before, err := os.ReadDir(workspacesDir(c))
	if err != nil {
		t.Fatal(err)
	}
	for _, c.Trim = range []bool{true, false} {
		l, err := openLocal(t.Context(), c)
		if err == nil {
			t.Fatal(errors.Join(errors.New("started over a link to nothing"), l.close()))
		}
		inTrimRunbook(t, strings.ReplaceAll(err.Error(), filepath.Dir(c.ControlDir), "DIR"))
	}
	if now, err := os.ReadDir(workspacesDir(c)); err != nil || len(now) != len(before) {
		t.Fatalf("%d entries in workspaces, before %d: %v", len(now), len(before), err)
	}
}

// TestRunbookTrimmedDoesNotStart: what a trimmed volume says without its pointer is
// in the runbook.
func TestRunbookTrimmedDoesNotStart(t *testing.T) {
	c, _, _ := trimmedByKey(t)
	if err := os.Remove(filepath.Join(workspacesDir(c), keptstore.Pointer)); err != nil {
		t.Fatal(err)
	}
	l, err := openLocal(t.Context(), c)
	if err == nil {
		t.Fatal(errors.Join(errors.New("started without its workspace"), l.close()))
	}
	_, said, _ := strings.Cut(err.Error(), "journal stream corruption")
	said = strings.ReplaceAll("journal stream corruption"+said, filepath.Base(firstSegment(t, c)), "SEGMENT")
	inTrimRunbook(t, said)
}

// TestRunbookStaleIndex: an index of an earlier run was put back.
func TestRunbookStaleIndex(t *testing.T) {
	c, _, last := trimmedByKey(t)
	c.Trim = true
	indexDB := filepath.Join(workspacesDir(c), pointerOf(t, c), "data", "index.db")
	old, err := os.ReadFile(indexDB)
	if err != nil {
		t.Fatal(err)
	}
	first := firstSegment(t, c)
	l := openTrimVolume(t, c)
	h := numbered(t, l, false)
	for range 1500 {
		last++
		writeNumber(t, l, h, last)
	}
	closeTrimVolume(t, l)
	if firstSegment(t, c) == first {
		t.Fatal("fixture: no trim")
	}
	if err = os.WriteFile(indexDB, old, 0o600); err != nil {
		t.Fatal(err)
	}
	l, err = openLocal(t.Context(), c)
	if err == nil {
		t.Fatal(errors.Join(errors.New("started over an old index"), l.close()))
	}
	_, said, _ := strings.Cut(err.Error(), "the journal starts at")
	inTrimRunbook(t, "the journal starts at"+said)
}

// TestOnlyCopyWithoutFloor (N1): the repair warns also where the first trim is ahead
// of the record's floor.
func TestOnlyCopyWithoutFloor(t *testing.T) {
	if said := onlyCopy(Config{}, &fsservice.TailRecord{NextFloor: 11, Anchor: 11}); !strings.Contains(said, "This volume was trimmed") {
		t.Fatalf("no warning: %q", said)
	}
	if said := onlyCopy(Config{}, &fsservice.TailRecord{NextFloor: 11}); said != "" {
		t.Fatalf("the journal is whole: %q", said)
	}
}
