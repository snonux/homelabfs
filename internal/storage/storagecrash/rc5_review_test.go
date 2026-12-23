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

// lostCommit returns a stopped volume whose journal starts after next_floor of the
// record that its index holds. first wants the very first trim: that record has no
// floor yet.
func lostCommit(t *testing.T, first bool) (volume, map[string][]byte) {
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
	n.v.Reuse = true
	if err := n.start(0); err != nil {
		t.Fatal(err)
	}
	indexDB := filepath.Join(workspaceDir(v.Base, 1), "data", "index.db")
	saved := filepath.Join(t.TempDir(), "index.db")
	anchor := func() uint64 { return storage.MarkSequence(n.service.Trim().Anchor) }

	// At each commit's C3 the record before it is the durable one, and nothing
	// writes the index. The first fitting record is copied. The commit after it
	// trims to its next_floor, and from the commit after that on no trim runs.
	type result struct {
		p   storage.Committed
		err error
	}
	done := make(chan result, 1)
	arm := func() (*failpoint.Activation, error) {
		return ctl.Enable(failpoint.StorageCommitFloorChosen, failpoint.Rule{Action: failpoint.Block})
	}
	held, err := arm()
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		var p *storage.Committed
		for {
			<-held.Triggered()
			rec, last := n.service.Status().Catalog, held
			switch f, next := storage.MarkSequence(rec.Floor), storage.MarkSequence(rec.NextFloor); {
			case p != nil:
				for end := time.Now().Add(20 * time.Second); anchor() < storage.MarkSequence(p.NextFloor) && time.Now().Before(end); {
					time.Sleep(time.Millisecond)
				}
				_, err := ctl.Enable(failpoint.StorageTrimBeforeUnlink, failpoint.Rule{Action: failpoint.ReturnError, Err: errors.New("test: no more trims")})
				last.Release()
				done <- result{*p, err}
				return
			case next > f && next > anchor() && (f == 0) == first:
				raw, err := os.ReadFile(indexDB)
				if err == nil {
					err = os.WriteFile(saved, raw, 0o600)
				}
				if err != nil {
					last.Release()
					done <- result{err: err}
					return
				}
				p = &rec
			}
			var err error
			if held, err = arm(); err != nil {
				last.Release()
				done <- result{err: err}
				return
			}
			last.Release()
		}
	}()
	var r result
	for i, got := 0, false; !got; i++ {
		select {
		case r = <-done:
			got = true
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
	if r.err != nil || at != next {
		t.Fatalf("fixture: %v; anchor %d, record P floor %d next_floor %d", r.err, at, floor, next)
	}
	copyFile(t, saved, indexDB) // every commit after record P is lost
	t.Logf("record P: epoch %d floor %d next_floor %d; journal %v", r.p.Epoch, floor, next, journalFiles(t, v))
	return v, want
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
