//go:build linux

package daemoncli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/oldspace"
	"git.buetow.org/homelabfs/internal/oldspace/oldspacetest"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Task fl5: nfs-serve without trim removes the workspaces of earlier starts.

// currentOf is the workspace that l serves from.
func currentOf(l *localService) string { return filepath.Base(filepath.Dir(l.paths[2])) }

// removingVolume is a volume with the key that lets nfs-serve remove.
func removingVolume(t *testing.T) Config {
	t.Helper()
	c := trimVolume(t)
	c.RemoveOldWorkspaces = true
	return c
}

// swept opens the volume as nfs-serve does and waits until the removal has ended.
func swept(t *testing.T, c Config) *localService {
	t.Helper()
	l := openVolumeWith(t, c, nfsDefault)
	l.old.work.Wait()
	return l
}

func bigFile(i int) []byte { return bytes.Repeat([]byte{byte(i + 1), byte(i >> 7)}, 150<<10) }

// fillBig writes files of 300 KiB until one is refused, and says how many are whole.
func fillBig(t *testing.T, l *localService) int {
	t.Helper()
	root := l.service.FrontendInfo().Root
	for i := range 2000 {
		r := request(t, l, fsapi.Command{Operation: fsapi.Create, Parent: root, Name: fmt.Sprintf("big%d", i), Mode: 0o600, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}})
		code, data, h := r.Code, bigFile(i), r.Handle
		for off := 0; off < len(data) && code == fsapi.OK; off += 60 << 10 {
			code = try(t, l, fsapi.Command{Operation: fsapi.Write, Handle: h, Generation: l.service.FrontendInfo().Generation, Offset: int64(off), Data: data[off:min(off+60<<10, len(data))]})
		}
		if r.Code == fsapi.OK { // else a pin would keep the payload for good
			send(t, l, fsapi.Command{Operation: fsapi.Release, Handle: h})
			send(t, l, fsapi.Command{Operation: fsapi.Forget, Object: r.Attr.Object, Count: 1})
		}
		if code == fsapi.OK {
			continue
		}
		if code != fsapi.NoSpace || l.service.State() != fsservice.Serving {
			t.Fatalf("file %d: %v", i, code)
		}
		return i
	}
	t.Fatal("the disk never ran short")
	return 0
}

func request(t *testing.T, l *localService, cmd fsapi.Command) fsapi.Result {
	t.Helper()
	cmd.Mount = l.service.FrontendInfo().Volume
	r := fsapi.NewRequest(fsapi.Cred{UID: uint32(os.Geteuid()), GID: uint32(os.Getegid())})
	if err := l.service.Dispatch(t.Context(), r, cmd); err != nil {
		t.Fatal(err)
	}
	result, err := r.Completion().Wait(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func checkBig(t *testing.T, l *localService, n int) {
	t.Helper()
	for i := range n {
		o := send(t, l, fsapi.Command{Operation: fsapi.Lookup, Parent: l.service.FrontendInfo().Root, Name: fmt.Sprintf("big%d", i), Unreferenced: true})
		h := send(t, l, fsapi.Command{Operation: fsapi.Open, Object: o.Attr.Object, Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly}}).Handle
		want := bigFile(i)
		for off := 0; off < len(want); off += 60 << 10 {
			part := want[off:min(off+60<<10, len(want))]
			if got := send(t, l, fsapi.Command{Operation: fsapi.Read, Handle: h, Offset: int64(off), Size: int64(len(part))}).Data; !bytes.Equal(got, part) {
				t.Fatalf("file %d differs at %d", i, off)
			}
		}
		send(t, l, fsapi.Command{Operation: fsapi.Release, Handle: h})
	}
}

// A full volume opens again and again (review of el5, F2: it did once), also when each daemon
// ends before its removal does; and when the client has emptied it, a write goes on.
func TestReviewEl5F2_AFullVolumeStartsAgainAndAgain(t *testing.T) {
	for _, wait := range []bool{true, false} {
		t.Run(fmt.Sprintf("wait %v", wait), func(t *testing.T) {
			t.Parallel()
			c := removingVolume(t)
			onSmallDisk(t, c, "64m")
			l := openVolumeWith(t, c, nfsDefault)
			n := fillBig(t, l)
			closeTrimVolume(t, l)
			for range 5 {
				l = openVolumeWith(t, c, nfsDefault)
				if wait {
					l.old.work.Wait()
					if have := workspacesOf(t, c); !slices.Equal(have, []string{currentOf(l)}) {
						t.Fatalf("%q are there", have)
					}
				}
				checkBig(t, l, n)
				closeTrimVolume(t, l)
			}
			l = swept(t, c)
			for i := range n + 1 {
				if code := try(t, l, fsapi.Command{Operation: fsapi.Unlink, Parent: l.service.FrontendInfo().Root, Name: fmt.Sprintf("big%d", i)}); code != fsapi.OK && i < n {
					t.Fatal(code)
				}
			}
			// The payloads go a moment after the names.
			root := l.service.FrontendInfo().Root
			for end := time.Now().Add(5 * time.Second); try(t, l, fsapi.Command{Operation: fsapi.Mkdir, Parent: root, Name: "new", Mode: 0o700}) != fsapi.OK; time.Sleep(20 * time.Millisecond) {
				if time.Now().After(end) {
					t.Fatal("the emptied volume still refuses a directory")
				}
			}
			putTailFiles(t, l, 0, 2)
			closeTrimVolume(t, l)
			l = swept(t, c)
			checkTailFiles(t, l, 2)
			t.Logf("%d files of 300 KiB", n)
		})
	}
}

// Each start leaves one workspace, its own, and says how many it removed.
func TestReviewEl5F2_EachStartRemovesTheOlderWorkspace(t *testing.T) {
	c := removingVolume(t)
	for i := range 3 {
		l := swept(t, c)
		if have := workspacesOf(t, c); !slices.Equal(have, []string{currentOf(l)}) {
			t.Fatalf("start %d: %q are there", i, have)
		}
		if removed, kept := l.old.counts(); *removed != uint64(min(i, 1)) || *kept != 0 {
			t.Fatalf("start %d: %d removed, %d kept", i, *removed, *kept)
		}
		closeTrimVolume(t, l)
	}
}

// The daemon dies at each single change that the marker, LAST and the removal make, also of a
// removal before the start. The next start always serves all that was acknowledged. A workspace
// that served when its daemon died stays through that start, and goes once that one stopped
// cleanly; what is left then besides the present one is empty at the most.
func TestDeathAtEachChangeOfTheRemoval(t *testing.T) {
	const files = 3
	died, evidence := 0, 0
	for _, tc := range []struct{ before, full bool }{{false, false}, {true, false}, {false, true}, {true, true}} {
		before := tc.before
		for n := 0; ; n++ {
			c := removingVolume(t)
			l := openVolumeWith(t, c, nfsDefault)
			putTailFiles(t, l, 0, files)
			closeTrimVolume(t, l)
			if before { // a killed start, for the removal that makes room
				killedStart(t, c)
			}
			if !dieAt(t, c, n, before, tc.full) {
				break
			}
			died++
			for later := range 2 {
				l = swept(t, c)
				checkTailFiles(t, l, files)
				left := remains(t, c, currentOf(l))
				if len(left) > 1 || len(left) == 1 && (later > 0 || !present(filepath.Join(workspacesDir(c), left[0], oldspace.Marker))) {
					t.Fatalf("change %d, %+v: %q stay after start %d", n, tc, left, later+1)
				}
				evidence += len(left)
				closeTrimVolume(t, l)
			}
		}
	}
	t.Logf("%d deaths, %d of them left evidence", died, evidence)
	if died < 120 || evidence == 0 {
		t.Fatal("too few")
	}
}

// remains is the workspaces besides current that hold more than a marker that was cut.
func remains(t *testing.T, c Config, current string) (left []string) {
	t.Helper()
	for _, id := range workspacesOf(t, c) {
		in, err := os.ReadDir(filepath.Join(workspacesDir(c), id))
		if err != nil {
			t.Fatal(err)
		}
		if id != current && len(in) > 0 && in[0].Name() != oldspace.Starting+".tmp" {
			left = append(left, id)
		}
	}
	return left
}

// dieAt starts the volume and lets only n changes of workspaces through. It reports whether
// that was too few. With room the removal comes first, as for want of space. With full the disk
// refuses the rename with which a removal begins.
func dieAt(t *testing.T, c Config, n int, room, full bool) bool {
	t.Helper()
	var cut *oldspacetest.Cut
	// A start serves also on a disk that refuses its marker, so the death must end it.
	alive, die := context.WithCancel(t.Context())
	defer die()
	disk := func(f oldspace.FS) oldspace.FS {
		if full {
			return oldspacetest.Full{FS: f}
		}
		return f
	}
	oldSpaceFS = func(f oldspace.FS) oldspace.FS { cut = oldspacetest.New(disk(f), n); cut.Dead = die; return cut }
	defer func() { oldSpaceFS = func(f oldspace.FS) oldspace.FS { return f } }()
	l, err := openLocalWith(alive, c, func(v volumeIdentity) (fsservice.Config, error) {
		fc, err := nfsDefault(v)
		if o, oldErr := openOldWorkspaces(t.Context(), c, fc, keptStart{}); room && err == nil {
			if oldErr != nil {
				t.Fatal(oldErr)
			}
			if err := o.readJournal(t.Context()); err != nil {
				t.Fatal(err)
			}
			first := cut
			_ = o.sweep(t.Context(), func(context.Context, time.Duration) error { return nil })
			_ = o.close(nil, false)
			oldSpaceFS = func(f oldspace.FS) oldspace.FS { cut = first.Go(disk(f)); return cut }
		}
		return fc, err
	})
	if err == nil {
		l.old.work.Wait()
		err = l.close()
	}
	if err != nil && !errors.Is(err, oldspacetest.ErrCut) && (!cut.Off() || !errors.Is(err, context.Canceled)) {
		t.Fatal(err)
	}
	return cut.Off()
}

// killedStart leaves what a start leaves that is killed before it can serve.
func killedStart(t *testing.T, c Config) string {
	t.Helper()
	id, err := freshID()
	if err != nil {
		t.Fatal(err)
	}
	o, err := openOldWorkspaces(t.Context(), c, fsservice.Config{DiskReserve: true}, keptStart{})
	if err != nil {
		t.Fatal(err)
	}
	if err := createWorkspace(c, id.String(), func() error { return o.mark(t.Context(), id.String()) }); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.WriteFile(filepath.Join(workspacesDir(c), id.String(), "data", "part"), []byte("part"), 0o600), o.close(nil, false)); err != nil {
		t.Fatal(err)
	}
	return id.String()
}

// What a failure left stays through later starts: a start that failed, and a volume that
// stopped serving. A start that was only told to stop is no failure.
func TestEvidenceOfAFailureStays(t *testing.T) {
	c := removingVolume(t)
	closeTrimVolume(t, swept(t, c))
	broken := errors.New("broken")
	fails := func(answer func(cancel func(error)) error) {
		t.Helper()
		ctx, cancel := context.WithCancelCause(t.Context())
		defer cancel(nil)
		_, err := openLocalWith(ctx, c, func(v volumeIdentity) (fsservice.Config, error) {
			fc, err := nfsDefault(v)
			fc.WorkspaceReady = func(context.Context) error { return answer(cancel) }
			return fc, err
		})
		if err == nil {
			t.Fatal("the start did not fail")
		}
	}
	before := workspacesOf(t, c)
	fails(func(func(error)) error { return broken })
	evidence := slices.DeleteFunc(workspacesOf(t, c), func(id string) bool { return slices.Contains(before, id) })
	if len(evidence) != 1 {
		t.Fatalf("the failed start left %q", evidence)
	}
	fails(func(cancel func(error)) error { cancel(nil); return context.Canceled })
	if n := len(workspacesOf(t, c)); n != 3 {
		t.Fatalf("%d workspaces", n)
	}
	hooked := c
	hooked.EnableTestHooks = true
	l := swept(t, hooked)
	blocked := currentOf(l)
	l.faults.journalBeforeSync.Store(true)
	if code := request(t, l, fsapi.Command{Operation: fsapi.Mkdir, Parent: l.service.FrontendInfo().Root, Name: "lost", Mode: 0o700}).Code; code == fsapi.OK {
		t.Fatal("the fault did nothing")
	}
	_ = l.close()
	for range 2 {
		l = swept(t, c)
		want := []string{evidence[0], blocked, currentOf(l)}
		slices.Sort(want)
		if have := workspacesOf(t, c); !slices.Equal(have, want) {
			t.Fatalf("%q are there, want %q", have, want)
		}
		if _, kept := l.old.counts(); *kept != 2 {
			t.Fatalf("%d kept", *kept)
		}
		closeTrimVolume(t, l)
	}
}

// With trim, and for serve and mount, nothing is marked and nothing goes. A volume that was
// trimmed keeps the one workspace that opens it, also with trim off again.
func TestNoRemovalWithTrimOrForMount(t *testing.T) {
	c := removingVolume(t)
	for range 2 {
		closeTrimVolume(t, openVolumeWith(t, c, serviceConfig))
	}
	if n := len(workspacesOf(t, c)); n != 2 {
		t.Fatalf("%d workspaces after two starts of serve", n)
	}
	closeTrimVolume(t, swept(t, c))
	old := workspacesOf(t, c)
	on := c
	on.Trim, on.RemoveOldWorkspaces = true, false
	for range 2 {
		l := openVolumeWith(t, on, nfsDefault)
		if l.old != nil {
			t.Fatal("a removal with trim")
		}
		closeTrimVolume(t, l)
	}
	if n := len(workspacesOf(t, c)); n != len(old)+1 {
		t.Fatalf("%d workspaces, %d before trim", n, len(old))
	}
	// Off again, and nothing was dropped: the pointer goes, and what was marked before trim.
	l := swept(t, c)
	if present(filepath.Join(workspacesDir(c), "REUSE")) {
		t.Fatal("REUSE stays")
	}
	if n := len(workspacesOf(t, c)); n != 4 { // two of serve, one of trim, the present one
		t.Fatalf("%d workspaces", n)
	}
	closeTrimVolume(t, l)
}

const fl5Env = "HFS_FL5_KILLED"

// TestFullVolumeKilledChild is the daemon that is killed.
func TestFullVolumeKilledChild(t *testing.T) {
	raw := os.Getenv(fl5Env)
	if raw == "" {
		t.Skip("child: run only by TestFullVolumeKilledAtAnyMoment")
	}
	var c Config
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		t.Fatal(err)
	}
	freedPeriod, freedWait = 10*time.Millisecond, time.Second // a tmpfs gives space back at once
	if _, err := openLocalWith(t.Context(), c, nfsDefault); err != nil {
		fmt.Printf("refused %v\n", err)
		os.Exit(3)
	}
	fmt.Println("started")
	select {}
}

// killed kills child after a while, which with serving begins when the volume is open, and
// returns what it said.
func killed(t *testing.T, child *exec.Cmd, serving bool, after time.Duration) string {
	t.Helper()
	out, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	lines, said := bufio.NewReader(out), ""
	if serving {
		said, _ = lines.ReadString('\n')
		after /= 20 // the removal takes some milliseconds
	}
	time.Sleep(after)
	_ = child.Process.Kill()
	rest, _ := io.ReadAll(lines)
	_ = child.Wait()
	return said + string(rest)
}

// SIGKILL at random moments of a start and of the removal, on a full disk. No start is refused,
// and at the end all acknowledged bytes are there.
func TestFullVolumeKilledAtAnyMoment(t *testing.T) {
	c := removingVolume(t)
	onSmallDisk(t, c, "64m")
	l := openVolumeWith(t, c, nfsDefault)
	n := fillBig(t, l)
	closeTrimVolume(t, l)
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	r := rand.New(rand.NewPCG(1, 5))
	started, most := 0, 0
	for i := range 30 {
		child := exec.Command(os.Args[0], "-test.run=^TestFullVolumeKilledChild$")
		child.Env = append(os.Environ(), fl5Env+"="+string(raw))
		said := killed(t, child, i%2 == 0, time.Duration(r.IntN(400))*time.Millisecond)
		if strings.Contains(said, "refused") {
			t.Fatalf("start %d: %s", i, said)
		}
		if strings.Contains(said, "started") {
			started++
		}
		most = max(most, len(workspacesOf(t, c)))
	}
	l = swept(t, c)
	checkBig(t, l, n)
	t.Logf("%d of 30 were killed while they served, at most %d workspaces, %d at the end", started, most, len(workspacesOf(t, c)))
	if started == 0 || started == 30 {
		t.Error("the kills were not in both phases")
	}
}

// A start without room waits for the space of what it removed, which ZFS gives back later. If
// it does not come, the refusal says what was removed.
func TestStartWaitsForTheRemovedSpace(t *testing.T) {
	space, period, wait := startSpace, freedPeriod, freedWait
	t.Cleanup(func() { startSpace, freedPeriod, freedWait = space, period, wait })
	// The clock leaps, and freedWait stays: it also ends the removal, and a loaded machine needs
	// more than the 50 ms that it once was here.
	c := removingVolume(t)
	closeTrimVolume(t, swept(t, c))
	late := func(after int) {
		asked := 0
		startSpace = func(context.Context, *vfs.OS) (vfs.Space, error) {
			if asked++; asked <= after {
				return vfs.Space{Total: 1}, nil
			}
			return vfs.Space{Total: plentyFree, Free: plentyFree}, nil
		}
	}
	killedStart(t, c)
	late(5)
	leapingClock(t)
	closeTrimVolume(t, swept(t, c))
	id := killedStart(t, c)
	late(1 << 30)
	leapingClock(t)
	_, err := openLocalWith(t.Context(), c, nfsDefault)
	if !errors.Is(err, errStartRoom) || !strings.Contains(err.Error(), "1 workspaces of earlier starts were removed") {
		t.Fatal(err)
	}
	if slices.Contains(workspacesOf(t, c), id) || len(workspacesOf(t, c)) != 1 {
		t.Fatalf("%q are there", workspacesOf(t, c))
	}
}

// Without the key nothing goes, also not for a start without room. The markers and LAST are
// written all the same, and with the key on the next start removes what is there.
func TestNothingGoesWithoutTheKey(t *testing.T) {
	c := trimVolume(t)
	for i := range 3 {
		l := swept(t, c)
		if removed, kept := l.old.counts(); *removed != 0 || *kept != uint64(i) || len(workspacesOf(t, c)) != i+1 {
			t.Fatalf("start %d: %d removed, %d kept, %q", i, *removed, *kept, workspacesOf(t, c))
		}
		closeTrimVolume(t, l)
	}
	before := workspacesOf(t, c)
	space := startSpace
	startSpace = func(context.Context, *vfs.OS) (vfs.Space, error) { return vfs.Space{Total: 1}, nil }
	_, err := openLocalWith(t.Context(), c, nfsDefault)
	startSpace = space
	if !errors.Is(err, errStartRoom) || !slices.Equal(before, workspacesOf(t, c)) {
		t.Fatalf("%v; %q", err, workspacesOf(t, c))
	}
	c.RemoveOldWorkspaces = true
	l := swept(t, c)
	if have := workspacesOf(t, c); !slices.Equal(have, []string{currentOf(l)}) {
		t.Fatalf("%q are there", have)
	}
	closeTrimVolume(t, l)
}
