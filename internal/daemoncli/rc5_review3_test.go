package daemoncli

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/keptstore"
)

// Review of rc5, round 3: the cure of N8, and the smaller fills.

// TestRC5Review3JournalLockRace runs the two sides against each other without order.
// Whoever holds the lock for a replication must have the directory that is at the
// path, for as long as it holds it, and a file it makes there must stay.
func TestRC5Review3JournalLockRace(t *testing.T) {
	c := trimVolume(t)
	c.Trim = true
	path := filepath.Join(c.ControlDir, "normal-journal")
	var wg sync.WaitGroup
	stop := make(chan struct{})
	removed := make([]int, 2)
	for i := range removed {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				there := present(path)
				if dropUnusedJournal(c) == nil && there {
					removed[i]++
				}
			}
		})
	}
	served := 0
	for i := range 6000 {
		lock, root, err := openServedJournal(t.Context(), path)
		if err != nil {
			if root != nil || lock != nil {
				t.Fatalf("an error and an open directory: %v", err)
			}
			continue
		}
		served++
		held, err := lock.Stat()
		if err != nil {
			t.Fatal(err)
		}
		name := filepath.Join(path, fmt.Sprint(i))
		if err := os.WriteFile(name, nil, 0o600); err != nil {
			t.Errorf("round %d: a running replication lost its directory: %v", i, err)
			break
		}
		if now, err := os.Lstat(path); err != nil || !os.SameFile(held, now) {
			t.Errorf("round %d: another directory is at the path: %v", i, err)
			break
		}
		if _, err := root.Stat(t.Context(), fmt.Sprint(i)); err != nil {
			t.Errorf("round %d: the root is of another directory: %v", i, err)
			break
		}
		if err := os.Remove(name); err != nil {
			t.Fatal(err)
		}
		if root.Close() != nil || lock.Close() != nil {
			t.Fatal("close")
		}
	}
	close(stop)
	wg.Wait()
	t.Logf("%d served, removed %v", served, removed)
	if served == 0 || removed[0]+removed[1] == 0 {
		t.Error("one side never won: the race was not run")
	}
}

// TestRC5Review3BothOrders stops each side at each of its steps, where a crash would
// leave it, and runs the other. At most one may go on, and after both stopped, trim or
// the replication must be possible again.
func TestRC5Review3BothOrders(t *testing.T) {
	journalOf := func(c Config) string { return filepath.Join(c.ControlDir, "normal-journal") }
	t.Run("replication killed after mkdir", func(t *testing.T) {
		c := trimVolume(t)
		c.Trim = true
		if err := os.Mkdir(journalOf(c), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := startError(t, c); err != nil || present(journalOf(c)) {
			t.Errorf("trim: %v, directory there %v", err, present(journalOf(c)))
		}
	})
	t.Run("replication holds the lock", func(t *testing.T) {
		c := trimVolume(t)
		c.Trim = true
		lock, root, err := openServedJournal(t.Context(), journalOf(c))
		if err != nil {
			t.Fatal(err)
		}
		if err := startError(t, c); err == nil {
			t.Error("trim starts beside it")
		}
		if present(filepath.Join(workspacesDir(c), keptstore.Pointer)) {
			t.Error("the refused start left REUSE")
		}
		if err := checkTrimData(t.Context(), replicated(c)); err != nil {
			t.Errorf("the replication cannot go on: %v", err)
		}
		if root.Close() != nil || lock.Close() != nil { // it stops, or is killed
			t.Fatal("close")
		}
		if err := startError(t, c); err != nil {
			t.Errorf("trim after it: %v", err)
		}
	})
	for _, killed := range []bool{false, true} {
		t.Run(fmt.Sprintf("replication starts behind the removal, killed %v", killed), func(t *testing.T) {
			c := trimVolume(t)
			c.Trim = true
			if err := os.Mkdir(journalOf(c), 0o700); err != nil {
				t.Fatal(err)
			}
			reg, ctl := failpoint.NewForTesting()
			held, err := ctl.Enable(failpoint.NFSDevReusePointer, failpoint.Rule{Action: failpoint.Block})
			if err != nil {
				t.Fatal(err)
			}
			trimFailpoints = reg
			t.Cleanup(func() { trimFailpoints = nil })
			done := make(chan error, 1)
			go func() {
				l, err := openLocal(t.Context(), c)
				if err == nil {
					err = l.close()
				}
				done <- err
			}()
			<-held.Triggered()
			if present(journalOf(c)) {
				t.Error("the empty directory is still there")
			}
			lock, root, err := openServedJournal(t.Context(), journalOf(c))
			if err != nil {
				t.Fatal(err)
			}
			if err := checkTrimData(t.Context(), replicated(c)); err != nil {
				t.Fatalf("no REUSE yet: %v", err)
			}
			if killed && (root.Close() != nil || lock.Close() != nil) {
				t.Fatal("close")
			}
			held.Release()
			if err := <-done; err == nil {
				t.Error("both run")
			}
			if !present(journalOf(c)) {
				t.Error("the replication's directory is gone")
			}
			if !killed && (root.Close() != nil || lock.Close() != nil) {
				t.Fatal("close")
			}
			trimFailpoints = nil
			// REUSE stays from the start that was refused. Trim goes on from it; and one
			// start without a key frees the volume for the replication.
			off := c
			off.Trim = false
			if err := startError(t, off); err != nil {
				t.Fatal(err)
			}
			if err := checkTrimData(t.Context(), replicated(c)); err != nil {
				t.Errorf("replication refused for good: %v", err)
			}
			if err := startError(t, c); err != nil {
				t.Errorf("trim refused for good: %v", err)
			}
		})
	}
}

// TestRC5Review3SmallHistoryTrims: the smaller fill of TestTrimKilledAtEachStep must
// still have kills on both sides of the first trim, or half of its cases are the same.
func TestRC5Review3SmallHistoryTrims(t *testing.T) {
	c, last := runWithoutTrim(t, smallHistory, 425)
	c.Trim = true
	genesis := filepath.Base(firstSegment(t, c))
	for _, at := range []failpoint.Name{failpoint.StorageCut, failpoint.StorageCommitFlushed, failpoint.StorageCommitFloorChosen,
		failpoint.StorageCommitPages, failpoint.StorageCommitMeta, failpoint.StorageCommitReread} {
		for nth, trimmed := range map[uint64]bool{1: false, 5: true} {
			killed := copyVolume(t, c)
			killTrimming(t, trimChild{Config: killed, At: at, Nth: nth, Last: last, Small: true})
			if first := filepath.Base(firstSegment(t, killed)); (first != genesis) != trimmed {
				t.Errorf("%s/%d: the journal starts at %s, trimmed should be %v", at, nth, first, trimmed)
			}
		}
	}
}
