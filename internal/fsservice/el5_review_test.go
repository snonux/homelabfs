//go:build linux

package fsservice

import (
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/storage"
)

// Attacks of the independent review of el5 (790eac20). TestReviewEl5F<N>_* are its
// findings, settled since; TestKnownGapFL5_* are finding F2, which
// is so without the key remove_old_workspaces; the others are
// guards.

// ext4Disk is an ext4 of size bytes: unlike tmpfs it charges directories and indirect blocks.
func ext4Disk(t *testing.T, size int64) string {
	t.Helper()
	image, dir := filepath.Join(t.TempDir(), "image"), t.TempDir()
	file, err := os.Create(image)
	if err != nil {
		t.Fatal(err)
	}
	if err = errors.Join(file.Truncate(size), file.Close()); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("mkfs.ext4", "-q", "-b", "4096", "-m", "0", "-N", "60000", "-O", "^has_journal", image).CombinedOutput(); err != nil {
		t.Skipf("no ext4: %v: %s", err, out)
	}
	if out, err := exec.Command("mount", "-o", "loop", image, dir).CombinedOutput(); err != nil {
		t.Skipf("no loop mount: %v: %s", err, out)
	}
	t.Cleanup(func() { _ = syscall.Unmount(dir, syscall.MNT_DETACH) })
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func (f *filled) startFits(when string) (need int64) {
	f.t.Helper()
	need, err := StartDisk(f.t.Context(), f.c)
	if err != nil {
		f.t.Fatal(err)
	}
	if free := freeIn(f.t, f.base); uint64(need) > free {
		f.t.Errorf("%s: a start needs %d bytes and %d are free: it would be refused", when, need, free)
	}
	return need
}

// One client cuts one byte at a time off one file of a full volume. Each cut is a "remove",
// may use the part that is kept for the next start, and gives nothing back.
func TestReviewEl5F1_TruncatesEatTheRoomOfTheNextStart(t *testing.T) {
	f := newFilled(t, smallDisk(t, 48<<20))
	f.start()
	f.fill("large", 300<<10)
	f.startFits("full")
	at := f.ok(fsapi.Command{Operation: fsapi.Lookup, Parent: f.c.Storage.Root, Name: "large0", Unreferenced: true})
	size, cuts := at.Attr.Size, 0
	for ; cuts < 14000; cuts++ {
		size--
		if code := f.request(fsapi.Command{Operation: fsapi.Truncate, Object: at.Attr.Object, Size: size}).Code; code != fsapi.OK {
			t.Logf("cut %d: %v, the service is %v", cuts, code, f.service.State())
			break
		}
	}
	t.Logf("%d cuts, %d bytes are free", cuts, freeIn(t, f.base))
	f.startFits(fmt.Sprintf("after %d cuts by the client alone", cuts))
}

// The two known gaps of a full volume without trim (review of el5, F2). They assert what the
// default gives. Only remove_old_workspaces removes old workspaces (task fl5; the same with the
// key on is in internal/daemoncli, TestReviewEl5F2_AFullVolumeStartsAgainAndAgain).

// Each start leaves a workspace, and the reserve has room for one. So a full volume starts once,
// and the second start is refused.
func TestKnownGapFL5_SecondStartOfAFullVolumeIsRefused(t *testing.T) {
	f := newFilled(t, smallDisk(t, 64<<20))
	f.start()
	f.fill("large", 300<<10)
	stop := func() {
		if err := f.service.Close(); err != nil {
			t.Fatal(err)
		}
		f.service = nil
	}
	stop()
	f.startFits("the first start of the full volume")
	f.again()
	f.holds("again", "")
	stop()
	need, err := StartDisk(t.Context(), f.c)
	if err != nil {
		t.Fatal(err)
	}
	free := freeIn(t, f.base)
	t.Logf("the second start needs %d bytes, %d are free", need, free)
	if uint64(need) <= free {
		t.Error("the second start has room: the gap is closed, so turn this test round (task fl5)")
	}
}

// The same, and the client empties the volume after the first start. The next start then fits,
// but a small write is still refused: the reserve follows the most that was ever held.
func TestKnownGapFL5_EmptiedVolumeRefusesAWrite(t *testing.T) {
	f := newFilled(t, smallDisk(t, 64<<20))
	f.start()
	f.fill("large", 300<<10)
	if err := f.service.Close(); err != nil {
		t.Fatal(err)
	}
	f.again()
	for name := range f.files {
		if code := f.remove(name); code != fsapi.OK {
			t.Fatal(code)
		}
	}
	reserve, _ := f.service.DiskReserve()
	t.Logf("empty: %d bytes are free, the reserve is %d", freeIn(t, f.base), reserve)
	if code := f.write("new", 1000); code != fsapi.NoSpace {
		t.Errorf("a write to the emptied volume: %v, and it was NO_SPACE: if the gap is closed, turn this test round (task fl5)", code)
	}
	if err := f.service.Close(); err != nil {
		t.Fatal(err)
	}
	f.service = nil
	f.startFits("the emptied volume")
}

// What a start takes against what it says, on ext4, for volumes that grew without the reserve.
func TestReviewEl5StartBoundOnExt4(t *testing.T) {
	for _, tc := range []struct {
		name        string
		files, size int
		churn       bool
	}{{"empty", 400, 0, false}, {"two bytes", 400, 2, false}, {"5000", 400, 5000, false}, {"129 KiB", 60, 129 << 10, false}, {"600 KiB", 20, 600 << 10, false}, {"made and removed", 60, 512 << 10, true}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFilled(t, ext4Disk(t, 512<<20))
			f.c.DiskReserve = false
			f.start()
			for i := range tc.files {
				name := fmt.Sprint("f", i)
				if code := f.write(name, tc.size); code != fsapi.OK {
					t.Fatal(i, code)
				}
				if tc.churn {
					if code := f.remove(name); code != fsapi.OK {
						t.Fatal(code)
					}
				}
			}
			if err := f.service.Close(); err != nil {
				t.Fatal(err)
			}
			f.service = nil
			need, err := StartDisk(t.Context(), f.c)
			if err != nil {
				t.Fatal(err)
			}
			before, stop, least := freeIn(t, f.base), make(chan struct{}), make(chan uint64)
			go func() {
				low := before
				for {
					select {
					case <-stop:
						least <- low
						return
					case <-time.After(200 * time.Microsecond):
						var st syscall.Statfs_t
						if syscall.Statfs(f.base, &st) == nil {
							low = min(low, st.Bavail*uint64(st.Bsize))
						}
					}
				}
			}()
			f.again()
			close(stop)
			took := int64(before - <-least)
			t.Logf(tc.name+": a start takes at most %d KiB and says %d KiB (%.1f times)", took>>10, need>>10, float64(need)/float64(took))
			if took > need {
				t.Errorf("a start took %d bytes and said %d", took, need)
			}
		})
	}
}

// onDisk is the size of all payloads, as the running sum counts them, and their blocks.
func (f *filled) onDisk() (sum, blocks int64) {
	f.t.Helper()
	data := f.paths[len(f.paths)-3]
	if err := filepath.WalkDir(data, func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.Name() != "payload" {
			return err
		}
		i, err := e.Info()
		if err != nil {
			return err
		}
		sum += storage.PayloadDisk(i.Size())
		blocks += i.Sys().(*syscall.Stat_t).Blocks * 512
		return nil
	}); err != nil {
		f.t.Fatal(err)
	}
	return sum, blocks
}

// The running sum against the payload files, over random commands, failed ones, kills and starts.
func TestReviewEl5NoDrift(t *testing.T) {
	for _, trim := range []bool{false, true} {
		for seed := range uint64(3) {
			t.Run(fmt.Sprintf("trim %v seed %d", trim, seed), func(t *testing.T) {
				t.Parallel()
				r := rand.New(rand.NewPCG(seed, 5))
				f := newFilled(t, smallDisk(t, 256<<20))
				if trim {
					trimOn(&f.c)
				}
				f.start()
				root := f.c.Storage.Root
				var open []fsapi.OpenHandle
				check := func(when string) {
					t.Helper()
					sum, blocks := f.onDisk()
					use := f.service.applied.Store.PayloadUse()
					if use.Now != sum || use.Peak < use.Now {
						t.Fatalf("%s: the sum says %+v, the payloads have %d", when, use, sum)
					}
					if blocks > use.Now {
						t.Fatalf("%s: the payloads take %d, the sum says %d", when, blocks, use.Now)
					}
				}
				refused := 0
				for i := range 900 {
					name := fmt.Sprint(r.IntN(12))
					var c fsapi.Command
					switch r.IntN(9) {
					case 0, 1:
						c = fsapi.Command{Operation: fsapi.Create, Parent: root, Name: name, Mode: 0o600, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Truncate: r.IntN(2) == 0}}
					case 2, 3:
						if len(open) == 0 {
							continue
						}
						c = fsapi.Command{Operation: fsapi.Write, Handle: open[r.IntN(len(open))], Offset: r.Int64N(400 << 10), Data: make([]byte, 1+r.IntN(64<<10))}
					case 4:
						c = fsapi.Command{Operation: fsapi.RenameOp, Parent: root, Name: name, Destination: root, NewName: fmt.Sprint(r.IntN(12))}
					case 5:
						c = fsapi.Command{Operation: fsapi.Unlink, Parent: root, Name: name}
					case 6:
						if len(open) == 0 {
							continue
						}
						c = fsapi.Command{Operation: fsapi.Truncate, Handle: open[r.IntN(len(open))], Size: r.Int64N(500 << 10)}
					case 7:
						if len(open) == 0 {
							continue
						}
						n := r.IntN(len(open))
						c = fsapi.Command{Operation: fsapi.Release, Handle: open[n]}
						open = append(open[:n], open[n+1:]...)
					case 8:
						// Over the budget: refused after planning.
						if len(open) == 0 {
							continue
						}
						c = fsapi.Command{Operation: fsapi.Truncate, Handle: open[0], Size: 80 << 20}
					}
					got := f.request(c)
					if got.Code != fsapi.OK {
						refused++
					} else if c.Operation == fsapi.Create {
						open = append(open, got.Handle)
					}
					if i%25 == 0 {
						check(fmt.Sprint("command ", i))
					}
					if i%300 == 299 {
						before := f.service.applied.Store.PayloadUse()
						if trim {
							if err := f.service.Close(); err != nil {
								t.Fatal(err)
							}
							f.start()
						} else { // a kill: the old service is only closed at the end
							old := f.service
							f.again()
							defer func() { _ = old.Close() }()
						}
						open = nil
						check("after a start")
						after := f.service.applied.Store.PayloadUse()
						if !trim && after.Peak < before.Peak {
							t.Logf("the peak was %d and is %d after a start", before.Peak, after.Peak)
						}
						if !trim {
							f.startFits("in the middle")
						}
					}
				}
				t.Logf("%d refused", refused)
			})
		}
	}
}

// Many clients at once, up to the end of the disk: nothing fails in the middle.
func TestReviewEl5ManyClients(t *testing.T) {
	f := newFilled(t, smallDisk(t, 64<<20))
	f.start()
	var wait sync.WaitGroup
	codes := make([]map[fsapi.Errno]int, 24)
	for n := range codes {
		codes[n] = map[fsapi.Errno]int{}
		wait.Go(func() {
			ask := func(c fsapi.Command) fsapi.Result {
				c.Mount, c.Generation = f.c.Storage.Volume, f.c.Workspace.ID
				r := fsapi.NewRequest(fsapi.Cred{UID: 1000, GID: 1001, Groups: []uint32{200, 300}})
				if err := f.service.Dispatch(t.Context(), r, c); err != nil {
					t.Error(err)
				}
				got, err := r.Completion().Wait(t.Context())
				if err != nil {
					t.Error(err)
				}
				codes[n][got.Code]++
				return got
			}
			for i := range 40 {
				made := ask(fsapi.Command{Operation: fsapi.Create, Parent: f.c.Storage.Root, Name: fmt.Sprint(n, "-", i), Mode: 0o600, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}})
				if made.Code != fsapi.OK {
					continue
				}
				for k := range 3 {
					ask(fsapi.Command{Operation: fsapi.Write, Handle: made.Handle, Offset: int64(k) * 64 << 10, Data: make([]byte, 64<<10)})
				}
			}
		})
	}
	wait.Wait()
	t.Log(codes[0])
	if f.service.State() != Serving {
		t.Fatal(f.service.State())
	}
	if err := f.service.Close(); err != nil {
		t.Fatal(err)
	}
	f.startFits("many clients")
}

// Two clients at the edge, one with large writes and one with small: the log gets two lines
// for each pair, though only for the few that fit there.
func TestReviewEl5TheLogAtTheEdge(t *testing.T) {
	f := newFilled(t, smallDisk(t, 48<<20))
	lines := 0
	f.c.Logf = func(string, ...any) { lines++ }
	f.start()
	made := f.ok(fsapi.Command{Operation: fsapi.Create, Parent: f.c.Storage.Root, Name: "f", Mode: 0o600, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true}})
	large := func() fsapi.Errno {
		return f.request(fsapi.Command{Operation: fsapi.Write, Handle: made.Handle, Offset: 0, Data: make([]byte, 64<<10)}).Code
	}
	for large() == fsapi.OK {
	}
	before, pairs := lines, 0
	for ; pairs < 200; pairs++ {
		if f.request(fsapi.Command{Operation: fsapi.Write, Handle: made.Handle, Offset: 0, Data: []byte{1}}).Code != fsapi.OK {
			break
		}
		_ = large()
	}
	t.Logf("%d pairs of a small and a large write, %d lines", pairs, lines-before)
	if lines-before > 100 {
		t.Errorf("%d lines for %d pairs", lines-before, pairs)
	}
}

// The smallest disk on which a new volume of the reserve takes a file of 1 KiB, and one without.
func TestReviewEl5SmallestDisk(t *testing.T) {
	for _, reserve := range []bool{false, true} {
		for size := 1 << 20; size <= 16<<20; size += 512 << 10 {
			f := newFilled(t, smallDisk(t, size))
			f.c.DiskReserve = reserve
			s, err := New(t.Context(), f.c)
			if err != nil {
				continue
			}
			f.service = s
			code := f.write("a", 1000)
			_ = s.Close()
			f.service = nil
			if code == fsapi.OK {
				t.Logf("reserve %v: %d KiB", reserve, size>>10)
				break
			}
		}
	}
}

// What a full volume answers to the commands that make no byte and no name more.
func TestReviewEl5F4_WhatAFullVolumeRefuses(t *testing.T) {
	f := newFilled(t, smallDisk(t, 48<<20))
	f.start()
	f.fill("large", 300<<10)
	root := f.c.Storage.Root
	for i := 0; f.write(fmt.Sprint("tiny", i), 0) == fsapi.OK; i++ { // to the end, also for the smallest command
	}
	leaveIn(t, f.base, freeIn(t, f.base)-(512<<10))
	at := f.ok(fsapi.Command{Operation: fsapi.Lookup, Parent: root, Name: "large3", Unreferenced: true})
	h := f.request(fsapi.Command{Operation: fsapi.Open, Object: at.Attr.Object, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite}})
	t.Logf("open for writing: %v", h.Code)
	for _, tc := range []struct {
		name string
		c    fsapi.Command
	}{
		{"rename of an open file, what an NFS client makes of its unlink", fsapi.Command{Operation: fsapi.RenameOp, Parent: root, Name: "large0", Destination: root, NewName: ".nfs0001"}},
		{"rename over a file", fsapi.Command{Operation: fsapi.RenameOp, Parent: root, Name: "large1", Destination: root, NewName: "large2"}},
		{"overwrite in place", fsapi.Command{Operation: fsapi.Write, Handle: h.Handle, Data: []byte{1}}},
	} {
		if code := f.request(tc.c).Code; code != fsapi.OK {
			t.Errorf("%s: %v (5.3: only what raises the bytes or the names is growing)", tc.name, code)
		}
	}
}

// The cost of the question for one command, with a long history and with many files held.
func TestReviewEl5CostOfTheQuestion(t *testing.T) {
	f := newFilled(t, smallDisk(t, 256<<20))
	f.start()
	cost := func(what string) {
		const n = 1000
		begin := time.Now()
		for range n {
			if err := f.service.admitDisk(t.Context(), growingLine, diskCost{bytes: 1}); err != nil {
				t.Fatal(err)
			}
			f.service.publishDisk(t.Context())
		}
		u := f.service.writer.Usage()
		t.Logf("%s, %d frames in %d segments: %v for each command", what, u.Frames, u.Segments, time.Since(begin)/n)
	}
	cost("new")
	h := f.create(f.c.Storage.Root, "f")
	for range 6 {
		for range 500 {
			f.ok(fsapi.Command{Operation: fsapi.Write, Handle: h.Handle, Data: []byte{1}})
		}
		cost("history")
	}
	for i := range 1000 {
		f.create(f.c.Storage.Root, fmt.Sprint(i))
	}
	cost("1000 held")
}

// A volume that was filled without the reserve and that opens on what is free, but whose
// start the bound refuses. Nothing overrides that but more space.
func TestReviewEl5F3_AStartThatFitsIsRefused(t *testing.T) {
	for _, tc := range []struct{ files, size int }{{60, 129 << 10}} {
		t.Run(fmt.Sprint(tc.size), func(t *testing.T) {
			t.Parallel()
			f := newFilled(t, ext4Disk(t, 128<<20))
			f.c.DiskReserve = false
			f.start()
			for i := range tc.files {
				if code := f.write(fmt.Sprint(i), tc.size); code != fsapi.OK {
					t.Fatal(code)
				}
			}
			if err := f.service.Close(); err != nil {
				t.Fatal(err)
			}
			f.service = nil
			need, err := StartDisk(t.Context(), f.c)
			if err != nil {
				t.Fatal(err)
			}
			leaveIn(t, f.base, uint64(need)*7/10)
			had := freeIn(t, f.base)
			f.again()
			f.holds("after the start", "")
			if err := f.service.Close(); err != nil {
				t.Fatal(err)
			}
			f.service = nil
			// Settled: it fits, and nfs-serve --start-with-less-space lets it through
			// (TestStartWithLessSpace in internal/daemoncli).
			t.Logf("%d files of %d bytes: the start, all reads and the stop fit into %d KiB, %d are left; the bound is %d and refuses it", tc.files, tc.size, had>>10, freeIn(t, f.base)>>10, need>>10)
		})
	}
}

// With trim there is no second way in: the disk ends in the middle of commands, commits and
// the stop, and then the kept workspace must open with room.
func TestReviewEl5TrimDiskEndsAtEachStep(t *testing.T) {
	for part := range 4 {
		t.Run(fmt.Sprint(part), func(t *testing.T) {
			t.Parallel()
			blocked := 0
			for step := part; step < 48; step += 4 {
				f := newFilled(t, smallDisk(t, 32<<20))
				trimOn(&f.c)
				f.c.DiskReserve = false
				f.start()
				for i := range 3 {
					if code := f.write(fmt.Sprint("kept", i), 100<<10); code != fsapi.OK {
						t.Fatal(code)
					}
				}
				leaveIn(t, f.base, uint64(step)*(12<<10))
				unsure := f.commands()
				if f.service.State() != Serving {
					blocked++
				}
				_ = f.service.Close()
				f.service = nil
				leaveIn(t, f.base, 32<<20)
				f.start()
				f.holds(fmt.Sprintf("%d bytes were left", step*12<<10), unsure)
				if err := f.service.Close(); err != nil {
					t.Fatal(err)
				}
				f.service = nil
			}
			t.Logf("%d blocked", blocked)
		})
	}
}
