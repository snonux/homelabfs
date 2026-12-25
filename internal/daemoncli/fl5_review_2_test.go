//go:build linux

package daemoncli

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/oldspace"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Attacks of the second look at fl5 (849fa1c6). TestReviewFl5bG<N>_* are its findings, red until
// settled; the others are guards.

// markerOf is the name of the one marker in id, "" for none.
func markerOf(t *testing.T, c Config, id string) (have string) {
	t.Helper()
	for _, name := range []string{oldspace.Starting, oldspace.Marker, oldspace.Stopped, oldspace.Removing} {
		if present(filepath.Join(workspacesDir(c), id, name)) {
			have += name
		}
	}
	return have
}

// Ballast takes the last block while the last commit, or one that runs when the stop begins, is
// held at each of its points; or the journal fails: STOPPED is never written after a failed stop.
func TestReviewFl5bNoFailedStopSaysStopped(t *testing.T) {
	ran, failures := 0, 0
	for _, point := range []failpoint.Name{failpoint.StorageCommitPages, failpoint.StorageCommitMeta} {
		for _, underWay := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s under way %v", point, underWay), func(t *testing.T) {
				c := trimVolume(t)
				onSmallDisk(t, c, "64m")
				ran++ // not where a user may not mount: there the case is skipped
				registry, control := failpoint.NewForTesting()
				l := openVolumeWith(t, c, func(v volumeIdentity) (fsservice.Config, error) {
					fc, err := nfsDefault(v)
					fc.Storage.Failpoints = registry
					fc.Storage.IntervalBytes = 256 << 10 // a commit after some writes
					return fc, err
				})
				id := currentOf(l)
				a, err := control.Enable(point, failpoint.Rule{Action: failpoint.Sleep, Nth: 1, Duration: 300 * time.Millisecond})
				if err != nil {
					t.Fatal(err)
				}
				filled := make(chan int64, 1)
				go func() {
					<-a.Triggered()
					n := int64(0)
					f, err := os.Create(filepath.Join(c.VolumeDir, "ballast"))
					for err == nil {
						var m int
						m, err = f.Write(make([]byte, 4096))
						n += int64(m)
					}
					filled <- n
				}()
				for i := 0; i < 600 && (i < 100 || underWay && a.Hits() == 0); i++ {
					r := fsapi.NewRequest(fsapi.Cred{UID: uint32(os.Geteuid()), GID: uint32(os.Getegid())})
					cmd := fsapi.Command{Operation: fsapi.Mkdir, Mount: l.service.FrontendInfo().Volume, Parent: l.service.FrontendInfo().Root, Name: fmt.Sprintf("a-longer-name-for-the-index-%d", i), Mode: 0o700}
					if err := l.service.Dispatch(t.Context(), r, cmd); err != nil {
						break // the commit has failed already, before the stop: the same is asked of it
					}
					if _, err := r.Completion().Wait(t.Context()); err != nil {
						t.Fatal(err)
					}
				}
				closed := l.close()
				have := markerOf(t, c, id)
				t.Logf("hits %d, ballast %d, close: %.160v, marker %q", a.Hits(), <-filled, closed, have)
				if closed != nil {
					failures++
					if have == oldspace.Stopped {
						t.Error("a stop that failed says STOPPED")
					}
				}
			})
		}
	}
	if ran > 0 && failures == 0 {
		t.Error("no stop failed: this shows nothing")
	}
	t.Run("journal fails as the stop begins", func(t *testing.T) {
		c := trimVolume(t)
		c.EnableTestHooks = true
		for i := range 10 {
			l := openVolumeWith(t, c, nfsDefault)
			id := currentOf(l)
			l.faults.journalBeforeSync.Store(true)
			r := fsapi.NewRequest(fsapi.Cred{UID: uint32(os.Geteuid()), GID: uint32(os.Getegid())})
			cmd := fsapi.Command{Operation: fsapi.Mkdir, Mount: l.service.FrontendInfo().Volume, Parent: l.service.FrontendInfo().Root, Name: fmt.Sprint("late", i), Mode: 0o700}
			if err := l.service.Dispatch(t.Context(), r, cmd); err != nil {
				t.Fatal(err)
			}
			_ = l.close() // the command is in the queue or runs
			got, err := r.Completion().Wait(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if have := markerOf(t, c, id); got.Code == fsapi.OK || have != "" {
				t.Fatalf("round %d: %v, marker %q", i, got.Code, have)
			}
		}
	})
}

// fullAtServes has no room for the rename that says that the workspace serves.
type fullAtServes struct {
	oldspace.FS
	hits *atomic.Int64
}

func (f fullAtServes) Rename(ctx context.Context, from, to string) error {
	if filepath.Base(to) == oldspace.Marker {
		f.hits.Add(1)
		return &fs.PathError{Op: "rename", Path: from, Err: syscall.EDQUOT}
	}
	return f.FS.Rename(ctx, from, to)
}

// Without the key nothing is ever removed, so the marker is of no use to this start. All the
// same a start that has built everything and could serve is refused for it, also the one with
// --start-with-less-space, and each try leaves one more workspace that takes room.
func TestReviewFl5bG1_AFullDiskRefusesAStartForTheMarker(t *testing.T) {
	c := trimVolume(t)
	l := swept(t, c)
	putTailFiles(t, l, 0, 2)
	closeTrimVolume(t, l)
	var hits atomic.Int64
	oldSpaceFS = func(f oldspace.FS) oldspace.FS { return fullAtServes{f, &hits} }
	defer func() { oldSpaceFS = func(f oldspace.FS) oldspace.FS { return f } }()
	c.tightStart = true
	before := len(workspacesOf(t, c))
	for range 3 {
		l, err := openLocalWith(t.Context(), c, nfsDefault)
		if err == nil {
			checkTailFiles(t, l, 2)
			_ = l.close()
			continue
		}
		t.Errorf("the key is off, and the start is refused: %.260v", err)
	}
	t.Logf("%d renames refused; %d workspaces before, %d after", hits.Load(), before, len(workspacesOf(t, c)))
}

// noStopped has no room for the rename at a clean stop.
type noStopped struct{ oldspace.FS }

func (f noStopped) Rename(ctx context.Context, from, to string) error {
	if filepath.Base(to) == oldspace.Stopped {
		return syscall.EDQUOT
	}
	return f.FS.Rename(ctx, from, to)
}

// A stop on a full disk is a stop all the same.
func TestReviewFl5bAStopWithoutRoomForItsMarker(t *testing.T) {
	c := trimVolume(t)
	oldSpaceFS = func(f oldspace.FS) oldspace.FS { return noStopped{f} }
	defer func() { oldSpaceFS = func(f oldspace.FS) oldspace.FS { return f } }()
	l := swept(t, c)
	id := currentOf(l)
	putTailFiles(t, l, 0, 1)
	closeTrimVolume(t, l)
	if have := markerOf(t, c, id); have != oldspace.Marker {
		t.Fatalf("marker %q", have)
	}
	l = swept(t, c)
	checkTailFiles(t, l, 1)
	closeTrimVolume(t, l)
}

// A daemon was killed, and the next one failed, so LAST names a workspace without a marker. Beside a
// daemon the evidence of the kill would stay. Before a start without room it goes after a fifth of
// the wait, although the space of the free one comes at half of it: ZFS takes 5 s and more, a
// fifth is 2 s.
func TestReviewFl5bG2_EvidenceGoesThoughTheFreeOneWasEnough(t *testing.T) {
	c := removingVolume(t)
	killed := killedDaemon(t, c)
	l := swept(t, c)
	failure := currentOf(l)
	l.service.BlockAdmission("failure")
	_ = l.close()
	free := killedStart(t, c)
	noRoomFor(t, 0, time.Second)
	begin := time.Now()
	startSpace = func(context.Context, *vfs.OS) (vfs.Space, error) {
		if time.Since(begin) < 500*time.Millisecond {
			return vfs.Space{Total: 1}, nil
		}
		return vfs.Space{Total: plentyFree, Free: plentyFree}, nil
	}
	l = swept(t, c)
	have := workspacesOf(t, c)
	if slices.Contains(have, free) || !slices.Contains(have, failure) {
		t.Fatalf("%q", have)
	}
	if !slices.Contains(have, killed) {
		t.Error("the evidence of the kill is gone, and the space of the free one was enough")
	}
	closeTrimVolume(t, l)
}

// The evidence of the last kill stays beside a daemon, and before a start that never gets room.
func TestReviewFl5bWhatFreesEvidence(t *testing.T) {
	c := removingVolume(t)
	first := killedDaemon(t, c)
	second := killedDaemon(t, c)
	l := swept(t, c)
	have := workspacesOf(t, c)
	t.Logf("two kills, beside the third daemon: the first stays %v, the second stays %v", slices.Contains(have, first), slices.Contains(have, second))
	if !slices.Contains(have, second) {
		t.Error("the evidence of the last kill is gone")
	}
	closeTrimVolume(t, l)
	// A start without room and without anything else: only the evidence before LAST can go.
	third := killedDaemon(t, c)
	noRoomFor(t, 1<<30, 50*time.Millisecond)
	_, err := openLocalWith(t.Context(), c, nfsDefault)
	if !errors.Is(err, errStartRoom) {
		t.Fatal(err)
	}
	have = workspacesOf(t, c)
	t.Logf("no room for ever: %q, the third kill is %s", have, third)
	if !slices.Contains(have, third) {
		t.Error("the evidence of the last kill is gone")
	}
}

// The notes of 77c9d83b, which had no number, in all workspaces and LAST, and this build on them.
func TestReviewFl5bNotesOfTheFirstVersion(t *testing.T) {
	c := removingVolume(t)
	var old []string
	for range 3 {
		k := killedDaemon(t, c)
		old = append(old, k)
	}
	for _, id := range workspacesOf(t, c) {
		if !slices.Contains(old, id) {
			t.Fatal(id)
		}
		text := fmt.Sprintf(`{"format_version":1,"kind":"homelabfs-workspace","volume_id":%q,"workspace_id":%q}`+"\n", c.VolumeID, id)
		if err := os.WriteFile(filepath.Join(workspacesDir(c), id, oldspace.Marker), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	last := workspacesOf(t, c)[0]
	text := fmt.Sprintf(`{"format_version":1,"kind":"homelabfs-last-workspace","volume_id":%q,"workspace_id":%q}`+"\n", c.VolumeID, last)
	if err := os.WriteFile(filepath.Join(workspacesDir(c), oldspace.Pointer), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	before := workspacesOf(t, c)
	noRoomFor(t, 1<<30, 50*time.Millisecond)
	if _, err := openLocalWith(t.Context(), c, nfsDefault); !errors.Is(err, errStartRoom) {
		t.Fatal(err)
	}
	if have := workspacesOf(t, c); !slices.Equal(have, before) {
		t.Fatalf("before a start: %q, want %q", have, before)
	}
	noRoomFor(t, 0, time.Second)
	for range 2 {
		l := swept(t, c)
		wantWorkspaces(t, c, append(slices.Clone(before), currentOf(l))...)
		closeTrimVolume(t, l)
	}
}

// How long a write to an older file is not known to the index, so that rule 6 cannot see it: the
// workspace of a daemon that serves is copied, as a kill would leave it, and compared.
func TestReviewFl5bHowLongAWriteIsNotSeen(t *testing.T) {
	c := removingVolume(t)
	l := swept(t, c)
	putTailFiles(t, l, 0, 1)
	closeTrimVolume(t, l)
	journal, err := readSource(t.Context(), c, sourceConfig(t, c))
	if err != nil {
		t.Fatal(err)
	}
	l = swept(t, c) // its journal is the one above and what follows
	name, _ := tailFile(0)
	root := l.service.FrontendInfo().Root
	o := send(t, l, fsapi.Command{Operation: fsapi.Lookup, Parent: root, Name: name, Unreferenced: true})
	h := send(t, l, fsapi.Command{Operation: fsapi.Open, Object: o.Attr.Object, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite}}).Handle
	look := &oldWorkspaces{c: c, journal: &journal}
	seen := func() bool {
		id, err := freshID()
		if err != nil {
			t.Fatal(err)
		}
		to := filepath.Join(workspacesDir(c), id.String())
		if out, err := exec.Command("cp", "-a", filepath.Join(workspacesDir(c), currentOf(l)), to).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		err = look.compare(t.Context(), oldspace.Workspace{ID: id.String(), State: oldspace.Marker})
		if err != nil && !errors.Is(err, errAhead) {
			t.Fatal(err)
		}
		return err != nil
	}
	data := make([]byte, 32<<10)
	const most = 400
	for i := 1; i <= most; i++ {
		binary.BigEndian.PutUint64(data, uint64(i))
		send(t, l, fsapi.Command{Operation: fsapi.Write, Handle: h, Data: data})
		if (i == 1 || i%50 == 0) && seen() {
			t.Logf("after %d acknowledged writes of 32 KiB the index knows of them", i)
			break
		} else if i == most {
			t.Logf("%d acknowledged writes of 32 KiB (%d MiB): the index knows of none", most, most*32>>10)
		}
	}
	closeTrimVolume(t, l)
}

func sourceConfig(t *testing.T, c Config) fsservice.Config {
	t.Helper()
	v, err := inspectVolume(c)
	if err != nil {
		t.Fatal(err)
	}
	fc, err := nfsDefault(v)
	if err != nil {
		t.Fatal(err)
	}
	return fc
}

const damagedEnv = "HFS_FL5_DAMAGED"

// A damaged index in an old workspace must not end the daemon that looks at it. Pages are zeros,
// stale or cut off, as a power cut can leave them, or have wrong bytes. bbolt maps the file, and a
// page number that points behind the map is a fault, which recover does not catch.
func TestReviewFl5bG3_ADamagedIndexEndsTheDaemon(t *testing.T) {
	if dir := os.Getenv(damagedEnv); dir != "" {
		damagedIndexes(t, dir, os.Getenv(damagedEnv+"_KIND"))
		return
	}
	c := removingVolume(t)
	l := swept(t, c)
	for i := range 150 {
		send(t, l, fsapi.Command{Operation: fsapi.Mkdir, Parent: l.service.FrontendInfo().Root, Name: fmt.Sprintf("dir%d", i), Mode: 0o700})
	}
	old := currentOf(l)
	index := filepath.Join(l.paths[2], "index.db")
	closeTrimVolume(t, l)
	good, err := os.ReadFile(index)
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"zero", "stale", "short", "wrong"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "good"), good, 0o600); err != nil {
				t.Fatal(err)
			}
			child := exec.Command(os.Args[0], "-test.run=^TestReviewFl5bG3_ADamagedIndexEndsTheDaemon$", "-test.timeout=30s")
			child.Env = append(os.Environ(), damagedEnv+"="+dir, damagedEnv+"_KIND="+kind)
			out, err := child.CombinedOutput()
			if err == nil {
				t.Logf("%.200s", out)
				return
			}
			t.Errorf("the process that looked at it ended: %v: %.200s", err, out)
			// The same index in the old workspace of a volume, and a daemon with the key.
			bad, err := os.ReadFile(filepath.Join(dir, "index.db"))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(index, bad, 0o600); err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(workspacesOf(t, c), old) {
				t.Fatal("the old workspace is gone already")
			}
			raw, err := json.Marshal(c)
			if err != nil {
				t.Fatal(err)
			}
			for i := range 3 {
				ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
				daemon := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestFullVolumeKilledChild$")
				daemon.Env = append(os.Environ(), fl5Env+"="+string(raw))
				out, err := daemon.CombinedOutput()
				if ctx.Err() == nil {
					t.Errorf("daemon %d: served: %v, and ended by itself: %v, fault: %v", i, strings.Contains(string(out), "started"), err, strings.Contains(string(out), "fatal error: fault"))
				} else {
					t.Logf("daemon %d runs", i)
				}
				cancel()
			}
		})
	}
}

func damagedIndexes(t *testing.T, dir, kind string) {
	good, err := os.ReadFile(filepath.Join(dir, "good"))
	if err != nil {
		t.Fatal(err)
	}
	data, err := vfs.NewOS(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = data.Close() }()
	r := rand.New(rand.NewPCG(5, 2))
	const page = 4096
	pages := len(good) / page
	refused, read := 0, 0
	for range 1500 {
		raw := slices.Clone(good)
		for range 1 + r.IntN(4) {
			p := (2 + r.IntN(pages-2)) * page // the metas have a checksum
			switch kind {
			case "zero":
				clear(raw[p : p+page])
			case "stale":
				copy(raw[p:p+page], good[(2+r.IntN(pages-2))*page:])
			case "wrong":
				for range 1 + r.IntN(8) {
					raw[p+r.IntN(200)] = byte(r.Uint32())
				}
			case "short":
				raw = raw[:min(len(raw), p)]
			}
		}
		if err := os.WriteFile(filepath.Join(dir, "index.db"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := storage.LastOperation(t.Context(), data); err != nil {
			refused++
		} else {
			read++
		}
	}
	fmt.Printf("%d refused, %d read\n", refused, read)
}
