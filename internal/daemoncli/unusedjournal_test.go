package daemoncli

import (
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// Cure of N8 (review of rc5, round 2). TestRC5Review2RefusedReplicationLeavesMark has
// the case that must start, TestRC5ReviewReplicationStartsDuringFirstTrimStart the
// race that must stay closed.

// TestUnusedJournalOnlyIfEmpty: everything but an empty directory without a recorded
// lifetime refuses trim, and stays as it is.
func TestUnusedJournalOnlyIfEmpty(t *testing.T) {
	for name, make := range map[string]func(control, journal string) error{
		"a file in it": func(_, j string) error {
			return errors.Join(os.Mkdir(j, 0o700), os.WriteFile(filepath.Join(j, "x"), nil, 0o600))
		},
		"a directory in it": func(_, j string) error { return os.MkdirAll(filepath.Join(j, "origin-v3"), 0o700) },
		"incarnations": func(c, j string) error {
			return errors.Join(os.Mkdir(j, 0o700), os.Mkdir(filepath.Join(c, "incarnations"), 0o700))
		},
		"a file": func(_, j string) error { return os.WriteFile(j, nil, 0o600) },
		"a link": func(c, j string) error {
			return errors.Join(os.Mkdir(filepath.Join(c, "away"), 0o700), os.Symlink("away", j))
		},
		"a bad link": func(_, j string) error { return os.Symlink("nothing", j) },
		"unreadable": func(_, j string) error { return os.Mkdir(j, 0) },
	} {
		t.Run(name, func(t *testing.T) {
			if name == "unreadable" && os.Geteuid() == 0 {
				t.Skip("root reads it")
			}
			c := trimVolume(t)
			c.Trim = true
			journal := filepath.Join(c.ControlDir, "normal-journal")
			if err := make(c.ControlDir, journal); err != nil {
				t.Fatal(err)
			}
			if err := startError(t, c); err == nil || !strings.Contains(err.Error(), "holds the data of a replication") {
				t.Errorf("the start: %v", err)
			}
			if !present(journal) {
				t.Error("it is gone")
			}
		})
	}
}

// TestUnusedJournalLook: the check of the configuration accepts an empty one and
// removes nothing. Only the start does.
func TestUnusedJournalLook(t *testing.T) {
	c := trimVolume(t)
	c.Trim = true
	journal := filepath.Join(c.ControlDir, "normal-journal")
	if err := os.Mkdir(journal, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := checkTrimKey(t.Context(), c, 3); err != nil || !present(journal) {
		t.Fatalf("%v, there %v", err, present(journal))
	}
	if err := startError(t, c); err != nil || present(journal) {
		t.Fatalf("%v, there %v", err, present(journal))
	}
}

// TestRunningReplicationKeepsJournal: a replication that runs has perhaps written
// nothing yet. It holds the directory, so a start with trim neither takes it for
// unused nor removes it, and it lets go when it stops.
func TestRunningReplicationKeepsJournal(t *testing.T) {
	s := newServeCluster(t)
	c := s.configs[0]
	journal := filepath.Join(c.ControlDir, "normal-journal")
	serve, err := startReplicationServe(t.Context(), c, slog.New(slog.NewJSONHandler(io.Discard, nil)), defaultServeOptions)
	if err != nil {
		t.Fatal(err)
	}
	c.Trim = true
	if err := dropUnusedJournal(c); err == nil || !errors.Is(err, unix.EWOULDBLOCK) || !present(journal) {
		t.Errorf("beside a running replication: %v, there %v", err, present(journal))
	}
	if err := serve.closeJournal(serve.node.Close()); err != nil {
		t.Fatal(err)
	}
	f, err := lockJournalDir(journal, unix.LOCK_EX)
	if err != nil {
		t.Fatalf("after its stop: %v", err)
	}
	// The other way round: it does not start while a start with trim removes it.
	if lock, root, err := openServedJournal(t.Context(), journal); err == nil {
		t.Error(errors.Join(errors.New("replication opened a journal that is being removed"), root.Close(), lock.Close()))
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}
