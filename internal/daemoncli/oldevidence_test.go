//go:build linux

package daemoncli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/oldspace"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The cures of the review of fl5 (77c9d83b), with remove_old_workspaces on.

// killedDaemon starts a daemon of its own, kills it while it serves, and returns its workspace.
func killedDaemon(t *testing.T, c Config) string {
	t.Helper()
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	before := workspacesOf(t, c)
	child := exec.Command(os.Args[0], "-test.run=^TestFullVolumeKilledChild$")
	child.Env = append(os.Environ(), fl5Env+"="+string(raw))
	if said := killed(t, child, true, 0); !strings.Contains(said, "started") {
		t.Fatal(said)
	}
	for _, id := range workspacesOf(t, c) {
		if !slices.Contains(before, id) {
			return id
		}
	}
	t.Fatal("it left nothing")
	return ""
}

func wantWorkspaces(t *testing.T, c Config, want ...string) {
	t.Helper()
	slices.Sort(want)
	if have := workspacesOf(t, c); !slices.Equal(have, want) {
		t.Fatalf("%q are there, want %q", have, want)
	}
}

// noRoomFor answers the first n questions for the space with none, and then with plenty.
func noRoomFor(t *testing.T, n int, wait time.Duration) {
	t.Helper()
	space, period, limit := startSpace, freedPeriod, freedWait
	t.Cleanup(func() { startSpace, freedPeriod, freedWait = space, period, limit })
	freedPeriod, freedWait = time.Millisecond, wait
	startSpace = func(context.Context, *vfs.OS) (vfs.Space, error) {
		if n--; n >= 0 {
			return vfs.Space{Total: 1}, nil
		}
		return vfs.Space{Total: plentyFree, Free: plentyFree}, nil
	}
}

// leapingClock lets the wait for space pass by its order and not by a sleep: each question for
// the time finds a tenth of freedWait gone. The removal keeps the limit that a daemon has,
// freedWait of real time, however loaded the machine is.
func leapingClock(t *testing.T) {
	t.Helper()
	now, period, begin, asked := roomNow, freedPeriod, time.Now(), 0
	t.Cleanup(func() { roomNow, freedPeriod = now, period })
	freedPeriod = time.Millisecond
	roomNow = func() time.Time {
		asked++
		return begin.Add(time.Duration(asked-1) * freedWait / 10)
	}
}

// slowPlace is a disk that does not get one file removed in time: the time of the removal is
// over when its first unlink is asked for.
type slowPlace struct {
	vfs.Place
	slow *atomic.Bool
	over *context.CancelFunc
}

func (p slowPlace) Enter(ctx context.Context, name string) (vfs.Place, error) {
	in, err := p.Place.Enter(ctx, name)
	if err != nil {
		return nil, err
	}
	return slowPlace{in, p.slow, p.over}, nil
}

func (p slowPlace) Unlink(ctx context.Context, name string) error {
	if p.slow.Load() {
		(*p.over)()
		return ctx.Err()
	}
	return p.Place.Unlink(ctx, name)
}

type slowDisk struct {
	oldspace.FS
	slow *atomic.Bool
	over *context.CancelFunc
}

func (f slowDisk) Place(ctx context.Context) (vfs.Place, error) {
	p, err := f.FS.Place(ctx)
	if err != nil {
		return nil, err
	}
	return slowPlace{p, f.slow, f.over}, nil
}

// What a kill left stays through the next daemon's life, and goes once that one stopped
// cleanly (F4).
func TestEvidenceOfAKillStaysUntilACleanStop(t *testing.T) {
	c := removingVolume(t)
	closeTrimVolume(t, swept(t, c))
	k := killedDaemon(t, c)
	l := swept(t, c)
	first := currentOf(l)
	wantWorkspaces(t, c, k, first)
	if _, kept := l.old.counts(); *kept != 1 {
		t.Fatalf("%d kept", *kept)
	}
	closeTrimVolume(t, l)
	l = swept(t, c)
	wantWorkspaces(t, c, currentOf(l))
	closeTrimVolume(t, l)
}

// A node that is killed again and again keeps the last evidence only (F4).
func TestEvidenceOfManyKillsIsBounded(t *testing.T) {
	c := removingVolume(t)
	k := ""
	for range 4 {
		k = killedDaemon(t, c)
	}
	if n := len(workspacesOf(t, c)); n > 4 {
		t.Fatalf("%d workspaces", n)
	}
	l := swept(t, c)
	wantWorkspaces(t, c, k, currentOf(l))
	closeTrimVolume(t, l)
}

// For a start without room the evidence goes too, but not that of the last daemon that served.
func TestEvidenceGoesForAStartWithoutRoom(t *testing.T) {
	c := removingVolume(t)
	older := killedDaemon(t, c)
	last := killedDaemon(t, c)
	if !slices.Contains(workspacesOf(t, c), older) {
		t.Fatal("the older evidence is gone already")
	}
	// Not a short freedWait: the evidence goes in its last three tenths, and 15 ms of 50 were too
	// little for a removal on a loaded machine (1 of 300 runs).
	noRoomFor(t, 1<<30, freedWait)
	leapingClock(t)
	begin := time.Now()
	if _, err := openLocalWith(t.Context(), c, nfsDefault); !errors.Is(err, errStartRoom) || strings.Contains(err.Error(), "The time ended a removal") {
		t.Fatal(err)
	}
	if took := time.Since(begin); took > freedWait/2 {
		t.Errorf("the start waited %v: the clock did not leap", took)
	}
	wantWorkspaces(t, c, last)
}

// On a disk that is too slow for the time that the evidence has, the start is refused and says
// that a removal was cut. What it began stays marked, and the next start goes on with it.
func TestARemovalThatTheTimeCutsGoesOnAtTheNextStart(t *testing.T) {
	c := removingVolume(t)
	older := killedDaemon(t, c)
	last := killedDaemon(t, c)
	var slow atomic.Bool
	var over context.CancelFunc
	oldSpaceFS = func(f oldspace.FS) oldspace.FS { return slowDisk{f, &slow, &over} }
	roomLimit = func(ctx context.Context, _ time.Time) (context.Context, context.CancelFunc) {
		limited, cancel := context.WithCancel(ctx)
		over = cancel
		return limited, cancel
	}
	defer func() {
		oldSpaceFS = func(f oldspace.FS) oldspace.FS { return f }
		roomLimit = context.WithDeadline
	}()
	slow.Store(true)
	noRoomFor(t, 1<<30, freedWait)
	leapingClock(t)
	if _, err := openLocalWith(t.Context(), c, nfsDefault); !errors.Is(err, errStartRoom) || !strings.Contains(err.Error(), "The time ended a removal that had begun; the next start goes on with it") {
		t.Fatal(err)
	}
	wantWorkspaces(t, c, older, last)
	if have := markerOf(t, c, older); have != oldspace.Removing {
		t.Fatalf("the cut removal left %q", have)
	}
	if have := markerOf(t, c, last); have != oldspace.Marker {
		t.Fatalf("the last daemon's has %q", have)
	}
	slow.Store(false)
	roomLimit = context.WithDeadline
	leapingClock(t)
	if _, err := openLocalWith(t.Context(), c, nfsDefault); !errors.Is(err, errStartRoom) || strings.Contains(err.Error(), "The time ended a removal") {
		t.Fatal(err)
	}
	wantWorkspaces(t, c, last)
}

// placeCut is a disk on which the time of the removal is over when it is asked for the place of a
// workspace: after the comparison with the journal, and before the first name of it changes.
type placeCut struct {
	oldspace.FS
	over *context.CancelFunc
}

func (f placeCut) Place(ctx context.Context) (vfs.Place, error) {
	(*f.over)()
	return f.FS.Place(ctx)
}

// The refusal speaks of a removal that the time cut only if there was one (E1 of the review of
// fl5's pair). Under a snapshot nothing may go and the whole wait is over, or the time ends in the
// look before the first name goes: then nothing began, and no start goes on with it.
func TestARefusalSpeaksOnlyOfARemovalThatBegan(t *testing.T) {
	c := removingVolume(t)
	older := killedDaemon(t, c)
	last := killedDaemon(t, c)
	noRoomFor(t, 1<<30, freedWait)
	var over context.CancelFunc
	roomLimit = func(ctx context.Context, _ time.Time) (context.Context, context.CancelFunc) {
		limited, cancel := context.WithCancel(ctx)
		over = cancel
		return limited, cancel
	}
	defer func() {
		oldSpaceFS = func(f oldspace.FS) oldspace.FS { return f }
		roomLimit = context.WithDeadline
	}()
	refused := func(removed string) {
		t.Helper()
		_, err := openLocalWith(t.Context(), c, nfsDefault)
		if !errors.Is(err, errStartRoom) || !strings.Contains(err.Error(), "With remove_old_workspaces "+removed+" workspaces") || strings.Contains(err.Error(), "The time ended a removal") {
			t.Fatal(err)
		}
	}
	leapingClock(t)
	oldSpaceFS = func(f oldspace.FS) oldspace.FS { return placeCut{f, &over} }
	refused("0")
	wantWorkspaces(t, c, older, last)
	if have := markerOf(t, c, older); have != oldspace.Marker {
		t.Fatalf("the look alone left %q", have)
	}
	oldSpaceFS = func(f oldspace.FS) oldspace.FS { return f }
	leapingClock(t)
	refused("1")
	wantWorkspaces(t, c, last)
	// Now only the workspace of LAST is there, and the limit is over before the wait ends.
	leapingClock(t)
	over = nil
	leap := roomNow
	roomNow = func() time.Time {
		if over != nil {
			over()
		}
		return leap()
	}
	refused("0")
	wantWorkspaces(t, c, last)
}

// Only a stop without any failure frees a workspace. One of a volume that was blocked does not,
// also when the reason is none of the workspace.
func TestOnlyACleanStopIsWrittenDown(t *testing.T) {
	c := removingVolume(t)
	state := func(id string) (have []string) {
		for _, name := range []string{oldspace.Starting, oldspace.Marker, oldspace.Stopped} {
			if present(filepath.Join(workspacesDir(c), id, name)) {
				have = append(have, name)
			}
		}
		return have
	}
	for reason, want := range map[string][]string{"": {oldspace.Stopped}, "watchdog": {oldspace.Marker}, "nfs-domain-not-closed": {oldspace.Marker}, "failure": nil} {
		l := swept(t, c)
		id := currentOf(l)
		if have := state(id); !slices.Equal(have, []string{oldspace.Marker}) {
			t.Fatalf("while it serves: %q", have)
		}
		if reason != "" {
			l.service.BlockAdmission(reason)
		}
		_ = l.close()
		if have := state(id); !slices.Equal(have, want) {
			t.Errorf("after %q: %q, want %q", reason, have, want)
		}
	}
	l := swept(t, c)
	index := filepath.Join(l.paths[2], "index.db")
	if err := os.Rename(index, index+".away"); err != nil { // so that it cannot be synced
		t.Fatal(err)
	}
	id := currentOf(l)
	_ = l.close()
	if have := state(id); !slices.Equal(have, []string{oldspace.Marker}) {
		t.Errorf("without a durable index: %q", have)
	}
}

// The journal lost only a write to an older file, so no object tells it but the index (F3).
// Of a killed daemon too, and with room or without.
func TestAJournalWithoutTheLastWrite(t *testing.T) {
	for _, tc := range []struct {
		name                string
		killed, room, begun bool // begun: a removal on a full disk had begun, and was cut
	}{{"stopped", false, true, false}, {"killed", true, true, false}, {"stopped, no room", false, false, false}, {"begun", false, true, true}} {
		t.Run(tc.name, func(t *testing.T) {
			c := removingVolume(t)
			l := swept(t, c)
			putTailFiles(t, l, 0, 2)
			closeTrimVolume(t, l)
			older := filepath.Join(t.TempDir(), "source")
			if out, err := exec.Command("cp", "-a", sourcePath(c), older).CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			l = swept(t, c)
			name, _ := tailFile(1)
			o := send(t, l, fsapi.Command{Operation: fsapi.Lookup, Parent: l.service.FrontendInfo().Root, Name: name, Unreferenced: true})
			h := send(t, l, fsapi.Command{Operation: fsapi.Open, Object: o.Attr.Object, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite}}).Handle
			send(t, l, fsapi.Command{Operation: fsapi.Write, Handle: h, Generation: l.service.FrontendInfo().Generation, Data: []byte("acknowledged")})
			ahead := currentOf(l)
			closeTrimVolume(t, l)
			if tc.killed {
				dir := filepath.Join(workspacesDir(c), ahead)
				if err := os.Rename(filepath.Join(dir, oldspace.Stopped), filepath.Join(dir, oldspace.Marker)); err != nil {
					t.Fatal(err)
				}
			}
			if tc.begun {
				dir := filepath.Join(workspacesDir(c), ahead)
				if err := errors.Join(os.Remove(filepath.Join(dir, "progress")), os.RemoveAll(filepath.Join(dir, "data", "objects"))); err != nil {
					t.Fatal(err)
				}
			}
			if err := errors.Join(os.Rename(sourcePath(c), sourcePath(c)+".lost"), os.Rename(older, sourcePath(c))); err != nil {
				t.Fatal(err)
			}
			if !tc.room {
				noRoomFor(t, 3, time.Second)
			}
			for range 3 { // the later ones stop cleanly, and it stays
				l = swept(t, c)
				if err := l.old.compare(t.Context(), oldspace.Workspace{ID: ahead, State: oldspace.Stopped}); !errors.Is(err, errAhead) || !strings.Contains(err.Error(), "operation") {
					t.Fatal(err)
				}
				wantWorkspaces(t, c, ahead, currentOf(l))
				closeTrimVolume(t, l)
			}
		})
	}
}

// Nothing goes before a start whose journal does not read to its end, or not from its first
// frame, although its beginning is there.
func TestNoRemovalBeforeAJournalThatDoesNotRead(t *testing.T) {
	c := removingVolume(t)
	l := swept(t, c)
	putTailFiles(t, l, 0, 2)
	closeTrimVolume(t, l)
	old := killedStart(t, c)
	before := workspacesOf(t, c)
	var file string
	if err := filepath.WalkDir(sourcePath(c), func(path string, e os.DirEntry, err error) error {
		if err == nil && e.Type().IsRegular() && strings.HasSuffix(path, ".hfj") {
			file = path
		}
		return err
	}); err != nil || file == "" {
		t.Fatal("no segment", err)
	}
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(file, info.Size()-3); err != nil {
		t.Fatal(err)
	}
	noRoomFor(t, 1<<30, 20*time.Millisecond)
	if l, err := openLocalWith(t.Context(), c, nfsDefault); err == nil {
		_ = l.close()
		t.Fatal("it started")
	} else {
		t.Logf("%.200v", err)
	}
	for _, id := range before {
		if !slices.Contains(workspacesOf(t, c), id) {
			t.Errorf("%s is gone, the killed start's is %s", id, old)
		}
	}
}

// A start that has nothing to remove waits too: on ZFS the space of what the daemon before
// removed comes back some seconds later (F5, and the run on ZFS of 77c9d83b). The whole wait
// has a limit, and the refusal says that the space can still come.
func TestStartWaitsForTheRemovalOfTheDaemonBefore(t *testing.T) {
	if freedWait > 10*time.Second {
		t.Fatalf("%v and the start itself do not fit into the 15 s of tools/lab/nfs7-serve.sh", freedWait)
	}
	c := removingVolume(t)
	closeTrimVolume(t, swept(t, c))
	noRoomFor(t, 5, 5*time.Second)
	l := swept(t, c)
	closeTrimVolume(t, l)
	noRoomFor(t, 1<<30, 100*time.Millisecond)
	begin := time.Now()
	_, err := openLocalWith(t.Context(), c, nfsDefault)
	if took := time.Since(begin); !errors.Is(err, errStartRoom) || !strings.Contains(err.Error(), "It can still come") || took > 5*time.Second {
		t.Fatal(took, err)
	}
	wantWorkspaces(t, c, currentOf(l))
}

// An old workspace whose index is damaged stays, stopped or killed, and the daemon goes on (G3).
func TestADamagedIndexStays(t *testing.T) {
	for _, state := range []string{oldspace.Starting, oldspace.Marker, oldspace.Stopped} {
		t.Run(state, func(t *testing.T) {
			c := removingVolume(t)
			l := swept(t, c)
			putTailFiles(t, l, 0, 2)
			old, index := currentOf(l), filepath.Join(l.paths[2], "index.db")
			closeTrimVolume(t, l)
			raw, err := os.ReadFile(index)
			if err != nil {
				t.Fatal(err)
			}
			for at := 2 * 4096; at < len(raw); at += 4096 {
				raw[at] ^= 0x55 // the number of each page
			}
			dir := filepath.Join(workspacesDir(c), old)
			if err := errors.Join(os.WriteFile(index, raw, 0o600), os.Rename(filepath.Join(dir, oldspace.Stopped), filepath.Join(dir, state))); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				l = swept(t, c)
				checkTailFiles(t, l, 2)
				wantWorkspaces(t, c, old, currentOf(l))
				closeTrimVolume(t, l)
			}
		})
	}
}

// refusing answers each change of a marker that match names as a full disk does.
type refusing struct {
	oldspace.FS
	match func(op, name string) bool
}

func (f refusing) refuse(op, name string) error {
	if f.match(op, filepath.Base(name)) {
		return &os.PathError{Op: op, Path: name, Err: syscall.EDQUOT}
	}
	return nil
}

func (f refusing) Rename(ctx context.Context, from, to string) error {
	if err := f.refuse("rename", to); err != nil {
		return err
	}
	return f.FS.Rename(ctx, from, to)
}

func (f refusing) Unlink(ctx context.Context, name string) error {
	if err := f.refuse("unlink", name); err != nil {
		return err
	}
	return f.FS.Unlink(ctx, name)
}

// A disk that refuses the marker refuses no start, with the key or without. The workspace then
// has none and never goes, unless a clean stop can mark it (G1).
func TestAStartWithoutItsMarker(t *testing.T) {
	for _, tc := range []struct {
		name            string
		at              string // the marker that cannot be written
		key, stop, kept bool   // kept: also the unlink fails until the volume serves
	}{
		{"made, key off", oldspace.Starting, false, false, false},
		{"made", oldspace.Starting, true, false, false},
		{"serves", oldspace.Marker, true, false, false},
		{"serves, and stays for a while", oldspace.Marker, true, false, true},
		{"serves, marked at the stop", oldspace.Marker, true, true, false},
		{"made, marked at the stop", oldspace.Starting, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := removingVolume(t)
			c.RemoveOldWorkspaces = tc.key
			l := swept(t, c)
			putTailFiles(t, l, 0, 2)
			closeTrimVolume(t, l)
			var serving atomic.Bool
			oldSpaceFS = func(f oldspace.FS) oldspace.FS {
				return refusing{f, func(op, name string) bool {
					switch {
					case op == "unlink":
						return tc.kept && !serving.Load() && name == oldspace.Starting
					case name == oldspace.Stopped:
						return !tc.stop
					}
					return name == tc.at
				}}
			}
			defer func() { oldSpaceFS = func(f oldspace.FS) oldspace.FS { return f } }()
			l = openVolumeWith(t, c, nfsDefault)
			bare := currentOf(l)
			if tc.kept && markerOf(t, c, bare) != oldspace.Starting {
				t.Fatal("the unlink did not fail: this shows nothing")
			}
			serving.Store(true)
			checkTailFiles(t, l, 2)
			l.old.work.Wait() // also for the next try to take the marker away
			if have := markerOf(t, c, bare); have != "" {
				t.Fatalf("while it serves: %q", have)
			}
			closeTrimVolume(t, l)
			want := ""
			if tc.stop {
				want = oldspace.Stopped
			}
			if have := markerOf(t, c, bare); have != want {
				t.Fatalf("after the stop: %q, want %q", have, want)
			}
			oldSpaceFS = func(f oldspace.FS) oldspace.FS { return f }
			for range 2 {
				l = swept(t, c)
				checkTailFiles(t, l, 2)
				closeTrimVolume(t, l)
			}
			if have := slices.Contains(workspacesOf(t, c), bare); have == tc.stop {
				t.Errorf("it is there: %v", have)
			}
		})
	}
}

// When the free ones have what the start needs, their space only comes late, and the evidence
// of a kill does not go for that. When it never comes the next start decides again (G2).
func TestEvidenceStaysWhenTheFreeOnesAreEnough(t *testing.T) {
	c := removingVolume(t)
	k := killedDaemon(t, c)
	l := swept(t, c)
	last := currentOf(l)
	l.service.BlockAdmission("failure") // so that no clean stop frees k
	_ = l.close()
	free := killedStart(t, c)
	if err := os.WriteFile(filepath.Join(workspacesDir(c), free, "progress", "large"), make([]byte, 64<<10), 0o600); err != nil {
		t.Fatal(err)
	}
	// Not a short freedWait: the free one has to go within it, and k within its last three tenths.
	noRoomFor(t, 1<<30, freedWait)
	fc := sourceConfig(t, c)
	look, err := readSource(t.Context(), c, fc)
	if err != nil {
		t.Fatal(err)
	}
	startSpace = func(context.Context, *vfs.OS) (vfs.Space, error) {
		return vfs.Space{Total: plentyFree, Free: uint64(look.StartDisk) - 32<<10}, nil
	}
	for _, want := range [][]string{{k, last}, {last}} {
		leapingClock(t)
		if _, err := openLocalWith(t.Context(), c, nfsDefault); !errors.Is(err, errStartRoom) {
			t.Fatal(err)
		}
		wantWorkspaces(t, c, want...)
	}
}
