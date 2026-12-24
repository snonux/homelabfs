package storagecrash

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/storage"
)

// Review of rc5. The index lost its newest commit after the trim that the commit
// allowed (D4, R2; TestTrimLostCommitAndStaleIndex has the case with Trim on). With
// Trim on the volume starts from the record's next_floor, again and again. These
// tests start it with the key off, as an operator may, and then once more.

// lostRecord is the record that lostCommit's index is put back to.
type lostRecord struct {
	p   storage.Committed
	err error
}

func copyIndex(from, to string) error {
	raw, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	return os.WriteFile(to, raw, 0o600)
}

// trimOnce runs save while commit is held, lets the commit go and waits until its
// trim has unlinked every segment up to next. No later trim unlinks one.
func trimOnce(t *testing.T, v volume, ctl *failpoint.Control, commit *failpoint.Activation, save func() error, anchor func() uint64, next uint64) error {
	defer commit.Release()
	if err := save(); err != nil {
		return err
	}
	var files uint64
	for _, name := range journalFiles(t, v) {
		var from, to uint64
		if n, _ := fmt.Sscanf(name, "%020d-%020d", &from, &to); n == 2 && to <= next {
			files++
		}
	}
	if files == 0 {
		return fmt.Errorf("no segment ends at or before %d", next)
	}
	synced, err := ctl.Enable(failpoint.StorageTrimDirSynced, failpoint.Rule{Action: failpoint.Block, Nth: files})
	if err != nil {
		return err
	}
	defer synced.Release()
	commit.Release()
	select {
	case <-synced.Triggered():
	case <-time.After(20 * time.Second):
		return fmt.Errorf("the trim did not unlink %d segments in 20 s", files)
	}
	if _, err = ctl.Enable(failpoint.StorageTrimBeforeUnlink, failpoint.Rule{Action: failpoint.ReturnError, Err: errors.New("test: no more trims")}); err != nil {
		return err
	}
	synced.Release()
	for end := time.Now().Add(20 * time.Second); anchor() < next && time.Now().Before(end); {
		time.Sleep(time.Millisecond)
	}
	return nil
}

// lostCommit returns a stopped volume whose journal starts after next_floor of the
// record that its index holds. first wants the very first trim: that record has no
// floor yet.
//
// Trims run off the committer, so the trim of a later commit can run before the
// expected one (seen in 3 of some 600 on a loaded machine). Its floor is higher:
// another volume than the tests ask for, so it is made again.
func lostCommit(t *testing.T, first bool) (volume, map[string][]byte) {
	t.Helper()
	for range 5 {
		if v, want, ok := tryLostCommit(t, first); ok {
			return v, want
		}
	}
	t.Fatal("fixture: a later trim ran first, five times")
	return volume{}, nil
}

func tryLostCommit(t *testing.T, first bool) (volume, map[string][]byte, bool) {
	t.Helper()
	var v volume
	want := map[string][]byte{}
	if first {
		v = format(t, t.TempDir())
		v.Reuse, v.Trim = true, true
	} else {
		v, want = trimmedVolume(t, 1, 120)
	}
	reg, ctl := failpoint.NewForTesting()
	n := attach(t, v, reg)
	defer n.close()
	// With a free committer the first record that names a next_floor could be a later
	// one, whose floor leaves a single file (4 of 120 with commits up to 20 ms late).
	// Not quiet between the commands: that would wait for the trims stopped below.
	stepApplies(t, n, ctl)
	n.v.Reuse = true
	if err := n.start(0); err != nil {
		t.Fatal(err)
	}
	indexDB := filepath.Join(workspaceDir(v.Base, 1), "data", "index.db")
	saved := filepath.Join(t.TempDir(), "index.db")
	anchor := func() uint64 { return storage.MarkSequence(n.service.Trim().Anchor) }

	// At each commit's C3 the record before it is the durable one, and nothing
	// writes the index. The first fitting record P is copied there. The commit held
	// then allows the trim to P's next_floor; that trim is held at its last file, and
	// from there on none unlinks anything. Nothing holds the commit after it: the
	// writer would wait for that one under the source lock, which the trim needs, and
	// the test would hold up its own trim (about one fixture in five on a loaded
	// machine, 2026-12-24). No command is sent after P, so the journal behind it stays
	// as short as a start accepts.
	done, found := make(chan lostRecord, 1), make(chan struct{})
	held, err := ctl.Enable(failpoint.StorageCommitFloorChosen, failpoint.Rule{Action: failpoint.Block})
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			<-held.Triggered()
			rec, last := n.service.Status().Catalog, held
			f, next := storage.MarkSequence(rec.Floor), storage.MarkSequence(rec.NextFloor)
			// The trim to rec's own floor is over, so the files up to next are counted right.
			if next > f && anchor() == f && (f == 0) == first {
				close(found)
				done <- lostRecord{rec, trimOnce(t, v, ctl, last, func() error { return copyIndex(indexDB, saved) }, anchor, next)}
				return
			}
			var err error
			held, err = ctl.Enable(failpoint.StorageCommitFloorChosen, failpoint.Rule{Action: failpoint.Block})
			last.Release()
			if err != nil {
				close(found)
				done <- lostRecord{err: err}
				return
			}
		}
	}()
	var r lostRecord
	for i, got := 0, false; !got; i++ {
		select {
		case <-found:
			r, got = <-done, true
		default:
			if i > 10000 {
				t.Fatal("fixture: no fitting commit")
			}
			o := op{Kind: "create", Name: fmt.Sprintf("pad%05d", i)}
			if err := n.run(o, func(string) {}, func() {}); err != nil {
				t.Fatalf("pad %d: %v", i, err)
			}
			o.applyTo(want)
		}
	}
	floor, next, at := storage.MarkSequence(r.p.Floor), storage.MarkSequence(r.p.NextFloor), anchor()
	if err := n.stop(); err != nil {
		t.Fatal(err)
	}
	if r.err == nil && at > next {
		t.Logf("a later trim ran first: anchor %d, next_floor %d", at, next)
		return volume{}, nil, false
	}
	if r.err != nil || at != next {
		t.Fatalf("fixture: %v; anchor %d, record P floor %d next_floor %d", r.err, at, floor, next)
	}
	copyFile(t, saved, indexDB) // every commit after record P is lost
	t.Logf("record P: epoch %d floor %d next_floor %d; journal %v", r.p.Epoch, floor, next, journalFiles(t, v))
	return v, want, true
}

func startsAndServes(t *testing.T, v volume, trim bool, want map[string][]byte, name string) {
	t.Helper()
	v.Trim = trim
	n, err := reopenReuse(t, v, false)
	if err != nil {
		t.Fatalf("%s (trim=%v): %v", name, trim, err)
	}
	defer n.close()
	if got, err := n.snapshot(); err != nil || diff(got, want) != "" {
		t.Fatalf("%s (trim=%v): %v %s", name, trim, err, diff(got, want))
	}
	if err := n.stop(); err != nil {
		t.Fatal(err)
	}
}

// TestRC5ReviewLostCommitThenKeyOff: every sequence of keys must keep the volume
// startable. "on, on, on" is the control.
func TestRC5ReviewLostCommitThenKeyOff(t *testing.T) {
	for _, keys := range [][]bool{{true, true, true}, {true, false, false}, {false, false}, {false, true}} {
		t.Run(fmt.Sprint(keys), func(t *testing.T) {
			v, want := lostCommit(t, false)
			for i, on := range keys {
				startsAndServes(t, v, on, want, fmt.Sprintf("start %d", i+1))
			}
		})
	}
}

// TestRC5ReviewLostCommitOfFirstTrim is the same for the very first trim: the
// record has a next_floor and no floor.
func TestRC5ReviewLostCommitOfFirstTrim(t *testing.T) {
	for _, on := range []bool{true, false} {
		t.Run(fmt.Sprintf("trim=%v", on), func(t *testing.T) {
			v, want := lostCommit(t, true)
			startsAndServes(t, v, on, want, "the first start")
		})
	}
}
