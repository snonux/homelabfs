package storagecrash

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/storage"
)

// Review of rc5, round 2: N1. A start now accepts a journal without its beginning
// although the kept record has no floor.

// moment is a copy of a volume between two commands, with nothing in flight (quiet).
type moment struct {
	name                 string
	v                    volume
	want                 map[string][]byte
	epoch                uint64
	floor, next, through uint64
}

func (m moment) firstTrimLost() bool { return m.floor == 0 && m.next != 0 }

// grow runs a workload on v, in step with its committer, and copies it after every
// step at which the record changed. want follows along. The seed alone decides which
// moments there are.
func grow(t *testing.T, name string, v volume, seed uint64, ops int, want map[string][]byte) []moment {
	t.Helper()
	return growSlowed(t, name, v, seed, ops, want, 0)
}

// growSlowed is grow on a disk that is slower by d (slowed).
func growSlowed(t *testing.T, name string, v volume, seed uint64, ops int, want map[string][]byte, d time.Duration) []moment {
	t.Helper()
	n, ctl := attachInStep(t, v)
	defer n.close()
	if d > 0 {
		slowed(t, ctl, d)
	}
	n.v.Reuse = true
	if err := n.start(0); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	var out []moment
	var epoch uint64
	for i, o := range script(seed, ops) {
		o.Name, o.To = name+o.Name, map[bool]string{true: name + o.To}[o.To != ""]
		if err := n.run(o, func(string) {}, func() {}); err != nil {
			t.Fatalf("%s op %d: %v", name, i, err)
		}
		o.applyTo(want)
		if err := quiet(n); err != nil {
			t.Fatalf("%s op %d: %v", name, i, err)
		}
		c := n.service.Status().Catalog
		if c.Epoch == epoch {
			continue
		}
		epoch = c.Epoch
		out = append(out, moment{fmt.Sprintf("%s%d", name, i), copyVolume(t, v), clone(want), c.Epoch,
			storage.MarkSequence(c.Floor), storage.MarkSequence(c.NextFloor), storage.MarkSequence(c.Through)})
	}
	if err := n.stop(); err != nil {
		t.Fatal(err)
	}
	return out
}

func lastOf(name string) (last uint64) {
	var first uint64
	if _, err := fmt.Sscanf(name, "%020d-%020d.hfj", &first, &last); err != nil {
		return 0
	}
	return last
}

// put replaces directory rel of v by the one of from.
func put(t *testing.T, v, from volume, rel string) {
	t.Helper()
	to := filepath.Join(v.Base, rel)
	if err := os.Rename(to, filepath.Join(t.TempDir(), "old")); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(to, os.DirFS(filepath.Join(from.Base, rel))); err != nil {
		t.Fatal(err)
	}
	if err := filepath.WalkDir(to, func(p string, d os.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			err = os.Chmod(p, 0o700)
		} else if err == nil {
			err = os.Chmod(p, 0o600)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

// TestRC5Review2MixedParts puts volumes together from parts of different moments: the
// index of one, the payloads of another, the journal of a third, and of the segments
// that ever existed below that journal's end any subset. That is every order of lost
// commits and lost or undone removals, a store older by many checkpoints, one side
// restored alone, and segments removed by hand; two histories that parted after a
// copy are mixed as well. A start may refuse. If it serves, it must serve exactly
// what the journal's moment had acknowledged.
func TestRC5Review2MixedParts(t *testing.T) {
	trials := 150 // the review ran 700, with the seeds 8, 11, 12 and 13
	if testing.Short() {
		trials = 50
	}
	for _, seed := range []uint64{8, 11} { // not every seed has a fitting moment
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			v := format(t, t.TempDir())
			v.Reuse, v.Trim = true, true
			want := map[string][]byte{}
			a := grow(t, "a", v, seed, 90, want)
			// Another history from the first moment that has a next_floor and no floor.
			var fork *moment
			for i := range a {
				if a[i].firstTrimLost() {
					fork = &a[i]
					break
				}
			}
			if fork == nil {
				// Not a skip: the seed alone decides it, and without it this tests nothing.
				t.Fatal("fixture: no record with a next_floor and no floor between two commands")
			}
			b := grow(t, "b", copyVolume(t, fork.v), seed+100, 60, clone(fork.want))
			// A volume that the new rule lets in, run on with the key off: many records
			// that carry the floor its first start took (N7; the review saw floor 0).
			off := copyVolume(t, fork.v)
			for _, name := range journalFiles(t, off) {
				if last := lastOf(name); last != 0 && last <= fork.next {
					if err := os.Remove(journalPath(off, name)); err != nil {
						t.Fatal(err)
					}
				}
			}
			off.Trim = false
			c := grow(t, "c", off, seed+200, 60, clone(fork.want))
			for _, m := range c {
				if m.floor != fork.next || m.next != fork.next {
					t.Fatalf("key off: record %d has floor %d, next_floor %d", m.epoch, m.floor, m.next)
				}
			}

			all := append(append(append([]moment(nil), a...), b...), c...)
			var lost []moment
			for _, m := range all {
				if m.firstTrimLost() {
					lost = append(lost, m)
				}
			}
			lines := map[byte][]moment{'a': a, 'b': b, 'c': c}
			rng := rand.New(rand.NewPCG(seed, 5))
			count := map[string]int{}
			reasons := map[string]int{}
			for trial := range trials {
				idx := all[rng.IntN(len(all))]
				if rng.IntN(4) != 0 {
					idx = lost[rng.IntN(len(lost))]
				}
				same := lines[idx.name[0]]
				jrn := all[rng.IntN(len(all))]
				if rng.IntN(3) != 0 {
					jrn = same[rng.IntN(len(same))]
				}
				if jrn.through < idx.through && rng.IntN(3) != 0 {
					jrn = idx
				}
				data := idx
				if rng.IntN(3) == 0 {
					data = same[rng.IntN(len(same))]
				}
				m := copyVolume(t, jrn.v)
				put(t, m, data.v, "ws-1")
				copyFile(t, filepath.Join(idx.v.Base, "ws-1", "data", "index.db"), filepath.Join(m.Base, "ws-1", "data", "index.db"))
				removed := shuffleSegments(t, rng, m, jrn, lines)
				m.Trim = rng.IntN(2) == 0
				m.Interval = 4 << 20 // the bound of the redo must not hide what the rest accepts
				what := fmt.Sprintf("trial %d: index %s (epoch %d floor %d next %d through %d), payloads %s, journal %s, %s, files %v, trim %v",
					trial, idx.name, idx.epoch, idx.floor, idx.next, idx.through, data.name, jrn.name, removed, journalFiles(t, m), m.Trim)
				first := firstOf(t, journalFiles(t, m)[0])
				half := copyVolume(t, m)
				n, err := reopenReuse(t, m, false)
				kind := "whole journal"
				if first != 1 {
					kind = "trimmed, floor"
					if idx.firstTrimLost() {
						kind = "trimmed, no floor"
					}
				}
				planned := idx.firstTrimLost() && trial%2 == 0
				if planned {
					// The repair of half a frame, over the same parts.
					last := lastFrame(t, half)
					next := bytes.Clone(last.data)
					binary.BigEndian.PutUint64(next[88:], last.seq+1)
					addTail(t, half, next[:len(next)/2])
					_, perr := repairer{v: half}.plan(t)
					planned = perr == nil
				}
				if planned {
					count[kind+": half a frame may be cut"]++
				}
				if err != nil {
					count[kind+": refused"]++
					for _, s := range []string{"gap/overlap", "stale index", "not a selected frame", "different frame", "foreign to the journal", "straddles", "at or below the journal anchor", "predecessor mismatch"} {
						if strings.Contains(err.Error(), s) {
							reasons[s]++
							if planned {
								t.Errorf("%s: the start says %v, and the repair would cut", what, err)
							}
						}
					}
					continue
				}
				got, err := n.snapshot()
				switch {
				case err != nil && (data.name != idx.name || newer(idx, jrn)):
					count[kind+": served, a read fails, payloads of another moment"]++
				case err != nil:
					count[kind+": SERVED, A READ FAILS"]++
					t.Errorf("%s: %v", what, err)
				case diff(got, jrn.want) == "":
					count[kind+": served, right"]++
				case jrn.through < idx.through || data.name != idx.name && data.name[0] == jrn.name[0] && data.through > jrn.through || newer(data, jrn) || newer(idx, jrn):
					// The store saw commands that this journal has not: its end is lost, not
					// its beginning.
					count[kind+": served, store newer than the journal"]++
				default:
					count[kind+": SERVED, WRONG"]++
					t.Errorf("%s: %s", what, diff(got, jrn.want))
				}
				n.close()
			}
			for _, k := range sortedKeys(count) {
				t.Logf("%4d %s", count[k], k)
			}
			for _, k := range sortedKeys(reasons) {
				t.Logf("  refused %3d %s", reasons[k], k)
			}
			if count["trimmed, no floor: served, right"] == 0 {
				t.Error("the attack never reached the new rule")
			}
		})
	}
}

// newer: a was taken later than b in the same history.
func newer(a, b moment) bool {
	var x, y int
	_, _ = fmt.Sscanf(a.name[1:], "%d", &x)
	_, _ = fmt.Sscanf(b.name[1:], "%d", &y)
	return a.name[0] != b.name[0] || x > y
}

func sortedKeys(m map[string]int) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// shuffleSegments brings back some closed segments that jrn's history had removed and
// removes some that it still has, but never the last one.
func shuffleSegments(t *testing.T, rng *rand.Rand, m volume, jrn moment, lines map[byte][]moment) string {
	t.Helper()
	have := journalFiles(t, m)
	end := firstOf(t, have[len(have)-1])
	if rng.IntN(2) == 0 {
		back := map[string]string{}
		for _, o := range lines[jrn.name[0]] {
			for _, name := range journalFiles(t, o.v) {
				if last := lastOf(name); last != 0 && last < end {
					back[name] = journalPath(o.v, name)
				}
			}
		}
		for name, from := range back {
			if _, err := os.Stat(journalPath(m, name)); err != nil && rng.IntN(2) == 0 {
				copyFile(t, from, journalPath(m, name))
			}
		}
	}
	have = journalFiles(t, m)
	switch how := rng.IntN(4); how {
	case 0:
		return "nothing removed"
	case 1:
		for _, name := range have[:len(have)-1] {
			if rng.IntN(3) == 0 {
				_ = os.Remove(journalPath(m, name))
			}
		}
		return "some removed"
	default:
		gone := rng.IntN(len(have))
		for _, name := range have[:gone] {
			_ = os.Remove(journalPath(m, name))
		}
		return fmt.Sprintf("first %d removed", gone)
	}
}

// TestRC5Review2EndLost: only segments at or below next_floor are left. The record
// names a frame that is gone, so no start may serve, make a journal, or start anew.
func TestRC5Review2EndLost(t *testing.T) {
	v, _ := lostCommit(t, true)
	files := journalFiles(t, v)
	begin := firstOf(t, files[0])
	for _, leftover := range []bool{true, false} {
		c := copyVolume(t, v)
		for _, name := range files {
			if err := os.Remove(journalPath(c, name)); err != nil {
				t.Fatal(err)
			}
		}
		if leftover {
			if err := os.WriteFile(journalPath(c, fmt.Sprintf("%020d-%020d.hfj", begin-3, begin-1)), []byte("leftover"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		for _, c.Trim = range []bool{true, false} {
			n, err := reopenReuse(t, c, false)
			if err == nil {
				n.close()
				t.Fatalf("leftover %v, trim %v: it serves a journal without an end", leftover, c.Trim)
			}
			t.Logf("leftover %v, trim %v: %v", leftover, c.Trim, err)
		}
	}
}

// TestRC5Review2AfterFirstTrimLostThenKill: the volume that lost the commit of its
// first trim serves again, and is then killed once, as any volume may be, after it
// rewrote part of a block. With a floor in the record the redo takes such a block
// (S6b); without one it relies on a rebuild from genesis, which this journal has not.
func TestRC5Review2AfterFirstTrimLostThenKill(t *testing.T) {
	for _, first := range []bool{true, false} {
		for _, on := range []bool{false, true} {
			t.Run(fmt.Sprintf("first trim %v, trim=%v", first, on), func(t *testing.T) {
				v, want := lostCommit(t, first)
				v.Trim = on
				n, ctl := attachInStep(t, v)
				defer n.close()
				n.v.Reuse = true
				if err := n.start(0); err != nil {
					t.Fatal(err)
				}
				run := func(o op) {
					t.Helper()
					if err := n.run(o, func(string) {}, func() {}); err != nil {
						t.Fatal(err)
					}
					o.applyTo(want)
				}
				run(op{Kind: "create", Name: "file"})
				run(op{Kind: "write", Name: "file", Data: []byte(strings.Repeat("a", 3000))})
				if !on { // with the key off this lasts for ever: let many records pass
					for i := range 200 {
						run(op{Kind: "create", Name: fmt.Sprintf("later%d", i)})
					}
				}
				// Killed between the write of the block and its checksum. The commit and
				// the trim of the open before it are over (attachInStep), so nothing else
				// changes the volume while it is copied.
				held, err := ctl.Enable(failpoint.StoragePayloadWritten, failpoint.Rule{Action: failpoint.Block})
				if err != nil {
					t.Fatal(err)
				}
				o := op{Kind: "write", Name: "file", Off: 100, Data: []byte("bbbb")}
				done := make(chan error, 1)
				go func() { done <- n.run(o, func(string) {}, func() {}) }()
				select {
				case <-held.Triggered():
				case err := <-done:
					t.Fatalf("the write did not get to its block: %v", err)
				}
				rec := n.service.Status().Catalog
				killed := copyVolume(t, v)
				held.Release()
				if err := <-done; err != nil {
					t.Fatal(err)
				}
				without := clone(want)
				o.applyTo(want)
				t.Logf("killed over record %d: floor %d, next_floor %d", rec.Epoch, storage.MarkSequence(rec.Floor), storage.MarkSequence(rec.NextFloor))
				for _, killed.Trim = range []bool{on, !on} {
					again, err := reopenReuse(t, killed, false)
					if err != nil {
						t.Errorf("after one ordinary kill, trim=%v: %v", killed.Trim, err)
						continue
					}
					got, err := again.snapshot()
					again.close()
					if err != nil || diff(got, want) != "" && diff(got, without) != "" {
						t.Fatal(errors.Join(err, errors.New(diff(got, want))))
					}
				}
			})
		}
	}
}
