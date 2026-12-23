package daemoncli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/reuseptr"
)

// Review of rc5: replication beside trim, a volume whose pointer or index is gone,
// and the runbook's section on a volume that removes filled, with nfs-serve's limits.

// trimmedByKey is a stopped volume whose journal has lost its beginning.
func trimmedByKey(t *testing.T) (Config, string, uint64) {
	t.Helper()
	c, config := nfsFixture(t, func(*Config) {})
	c.Trim = true
	l := openTrimVolume(t, c)
	h := numbered(t, l, true)
	last := writeUntilTrim(t, l, h, 0)
	closeTrimVolume(t, l)
	return c, config, last
}

func replicated(c Config) Config {
	c.Trim, c.AllOrigin, c.AllOriginAuthority = false, true, filepath.Join(c.ControlDir, "authority")
	return c
}

// TestRC5ReviewReplicationStartsDuringFirstTrimStart: replication-serve looks for
// REUSE only when it reads its configuration, and takes no lock of the volume. The
// first start with trim has looked for replication's data by then, and has not yet
// written REUSE. Both then run.
func TestRC5ReviewReplicationStartsDuringFirstTrimStart(t *testing.T) {
	c, config := nfsFixture(t, func(*Config) {})
	reg, ctl := failpoint.NewForTesting()
	held, err := ctl.Enable(failpoint.NFSDevReusePointer, failpoint.Rule{Action: failpoint.Block})
	if err != nil {
		t.Fatal(err)
	}
	trimFailpoints = reg
	t.Cleanup(func() { trimFailpoints = nil })
	c.Trim = true
	type opened struct {
		l   *localService
		err error
	}
	done := make(chan opened, 1)
	go func() { l, err := openLocal(t.Context(), c); done <- opened{l, err} }()
	<-held.Triggered()
	writeAllOrigin(t, config, replicated(c))
	_, loadErr := loadConfig(t.Context(), config) // all that replication-serve checks
	if loadErr == nil {
		root, err := openJournalRoot(t.Context(), filepath.Join(c.ControlDir, "normal-journal"))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = root.Close() }()
	}
	held.Release()
	o := <-done
	if o.err == nil {
		defer func() { _ = o.l.close() }()
	}
	if loadErr == nil && o.err == nil {
		t.Errorf("both run: replication-serve made its journal, and the volume trims (%+v)", o.l.service.Trim().Enabled)
	}
}

// TestRC5ReviewReplicationWithoutPointer: whether a volume may be replicated is read
// from REUSE, not from the journal. An operator who removed the pointer against the
// runbook has a trimmed journal that all_origin accepts.
func TestRC5ReviewReplicationWithoutPointer(t *testing.T) {
	c, config, _ := trimmedByKey(t)
	writeAllOrigin(t, config, replicated(c))
	if _, err := loadConfig(t.Context(), config); err == nil {
		t.Fatal("all_origin is accepted for a volume with REUSE")
	}
	if err := os.Remove(filepath.Join(workspacesDir(c), reuseptr.Name)); err != nil {
		t.Fatal(err)
	}
	if _, err := loadConfig(t.Context(), config); err == nil {
		t.Errorf("all_origin is accepted; the journal starts at %s", filepath.Base(firstSegment(t, c)))
	}
}

// TestRC5ReviewLostPointerOrIndex: a trimmed volume without its pointer, or with a
// damaged index, is refused with both keys, nothing is rebuilt or changed, and with
// the file back it serves. The messages are what an operator would look up.
func TestRC5ReviewLostPointerOrIndex(t *testing.T) {
	for _, what := range []string{"pointer", "index"} {
		t.Run(what, func(t *testing.T) {
			c, _, last := trimmedByKey(t)
			name := filepath.Join(workspacesDir(c), reuseptr.Name)
			if what == "index" {
				name = filepath.Join(workspacesDir(c), pointerOf(t, c), "data", "index.db")
			}
			saved, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			if what == "pointer" {
				err = os.Remove(name)
			} else {
				err = os.WriteFile(name, make([]byte, len(saved)), 0o600)
			}
			if err != nil {
				t.Fatal(err)
			}
			page, err := os.ReadFile(filepath.Join("..", "..", "docs", "Trim-runbook.md"))
			if err != nil {
				t.Fatal(err)
			}
			first := firstSegment(t, c)
			for _, on := range []bool{true, false} {
				c.Trim = on
				l, err := openLocal(t.Context(), c)
				if err == nil {
					_ = l.close()
					t.Fatalf("trim=%v: it started", on)
				}
				t.Logf("trim=%v: %v", on, err)
				if !strings.Contains(err.Error(), "Trim-runbook") && !strings.Contains(string(page), "segment gap") {
					t.Logf("the message names no page, and the runbook does not have it")
				}
			}
			if firstSegment(t, c) != first {
				t.Fatal("a refused start changed the journal")
			}
			if err := os.WriteFile(name, saved, 0o600); err != nil {
				t.Fatal(err)
			}
			l := openTrimVolume(t, c)
			if got := readNumber(t, l, numbered(t, l, false)); got != last {
				t.Fatalf("read %d, want %d", got, last)
			}
		})
	}
}

// TestRC5ReviewFilledByRemovesOverNFS: "Deletes have used the room that the first
// checkpoint needs, so no change is admitted and no trim comes."
func TestRC5ReviewFilledByRemovesOverNFS(t *testing.T) {
	c, _ := nfsFixture(t, func(c *Config) { validNFS(c); c.Metrics = true })
	l := openNFSVolume(t, c)
	names := 0
	for ; names < 1500/nfsShare() && makeFile(t, l, fmt.Sprint(names)) == fsapi.OK; names++ {
	}
	h := numbered(t, l, true)
	for try(t, l, fsapi.Command{Operation: fsapi.Write, Handle: h, Generation: l.service.FrontendInfo().Generation, Data: []byte{1}}) == fsapi.OK {
	}
	removed := 0
	for ; removed < names && removeFile(t, l, fmt.Sprint(removed)) == fsapi.OK; removed++ {
	}
	for chmodRoot(t, l) == fsapi.OK {
	}
	closeTrimVolume(t, l)
	c.Trim = true
	said := serviceLog(t)
	l = openNFSVolume(t, c)
	never := said("may never come")
	changes := 0
	for ; changes < 100/nfsShare() && chmodRoot(t, l) == fsapi.OK; changes++ {
	}
	create := makeFile(t, l, "more")
	t.Logf("%d of %d removed; the start says %q; then %d changes, a create: %v, trim removed %d segments", removed, names, never, changes, create, l.service.Trim().Removed)
	// Whether it gets free depends on what the replay drops, and so on the size: with
	// the daemon's own it does, as the runbook says since this review (N5). At any
	// size, a volume that stays full has said so at its start.
	if free := create == fsapi.OK; removed == names || !free && never == "" || rc5Long() && (!free || never != "") {
		t.Errorf("removes did not fill the volume, or it does not do what the runbook says")
	}
	send(t, l, fsapi.Command{Operation: fsapi.Getattr, Object: l.service.FrontendInfo().Root})
}
