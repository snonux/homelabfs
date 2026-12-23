package fsservice

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/apply"
	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Task ac5: an object with more released pins than one RECLAIM cites is
// reclaimed (docs/spec/Durability part 2, "Reclaim of an object with many
// released pins"). A small segment shortens the list like the array maximum
// does, with 100 pins instead of 4,100.

// checkCited requires that the last RECLAIM of id cites a gapless tail of
// its retained releases, as long as an array and a segment allow.
func checkCited(f *fixture, id fsapi.ObjectID) {
	f.t.Helper()
	s := f.service
	got, found, err := lastReclaim(f.t.Context(), s, id)
	if err != nil || !found {
		f.t.Fatalf("no reclaim of the object: %v", err)
	}
	all, err := scannedReleases(f.t.Context(), s, id)
	if err != nil {
		f.t.Fatal(err)
	}
	n := len(all) - len(got)
	if n < 0 || !slices.Equal(got, all[n:]) {
		f.t.Fatalf("the reclaim cites %d releases, not the newest of %d", len(got), len(all))
	}
	if n == 0 || len(got) == record.MaxArray {
		return
	}
	longer := record.Reclaim{Object: id, ExpectedObjectRevision: 1, ExpectedLedgerRevision: 1, Retention: all[0], PinsReleased: all[n-1:]}
	size, err := s.encodedSize(uid(60000), longer)
	if err != nil {
		f.t.Fatal(err)
	}
	if size+segment.RotationBytes <= s.writer.Usage().SegmentBytes {
		f.t.Fatalf("the reclaim cites %d of %d releases, one more fits", len(got), len(all))
	}
}

// smallWorn configures a volume whose segments hold far fewer citations than
// smallPins.
func smallWorn(t *testing.T, f *fixture, trim bool) {
	wornConfig(t, f, trim)
	f.c.Segment.MaximumBytes = 8 << 10
}

const smallPins = 100

// wearSmall makes the file "kept" with data and the worn file.
func wearSmall(f *fixture) fsapi.ObjectID {
	f.t.Helper()
	k := f.create(f.c.Storage.Root, "kept")
	f.ok(fsapi.Command{Operation: fsapi.Write, Handle: k.Handle, Data: []byte("kept data")})
	f.ok(fsapi.Command{Operation: fsapi.Release, Handle: k.Handle})
	f.ok(fsapi.Command{Operation: fsapi.Forget, Object: k.Attr.Object, Count: 1})
	id := makeWorn(f, fsapi.Unlink)
	wearPins(f, "worn", smallPins)
	return id
}

func removeWornFile(f *fixture) fsapi.Errno {
	return f.request(fsapi.Command{Operation: fsapi.Unlink, Parent: f.c.Storage.Root, Name: "worn"}).Code
}

// resume starts f, whose service is gone, on its journal: with Trim in the
// kept workspace, else in a new one.
func resume(f *fixture) {
	f.t.Helper()
	if f.c.Storage.Trim {
		f.counter++
		f.c.Workspace.ID = uid(f.counter)
	} else {
		f.workspace()
	}
	f.start()
}

// settled requires, now and after one more start, that the worn object is
// gone with its orphan and that the other file is whole.
func settled(f *fixture, id fsapi.ObjectID) {
	f.t.Helper()
	for _, when := range []string{"first start", "second start"} {
		if n := orphanCount(f); n != 0 {
			f.t.Fatalf("%s: %d orphans", when, n)
		}
		if _, err := f.service.applied.Store.Stat(f.t.Context(), id); !errors.Is(err, fsapi.NotFound) {
			f.t.Fatalf("%s: the worn object: %v", when, err)
		}
		h, code := openFile(f, "kept")
		if code != fsapi.OK {
			f.t.Fatalf("%s: open kept: %v", when, code)
		}
		f.data(h, []byte("kept data"))
		f.ok(fsapi.Command{Operation: fsapi.Release, Handle: h})
		f.stop()
		resume(f)
	}
}

// TestOldOrphanWithManyReleases: a journal that an earlier binary left with
// such an orphan (its removal journaled no reclaim) is healed by the start
// sweep, with Trim off, and when Trim is first switched on over the
// complete journal.
func TestOldOrphanWithManyReleases(t *testing.T) {
	worn := &wornVolume{base: t.TempDir(), op: fsapi.Unlink}
	for _, trim := range []bool{false, true} {
		t.Run(fmt.Sprintf("trim=%v", trim), func(t *testing.T) {
			t.Parallel()
			worn.make(t)
			f := worn.copied(t)
			wornConfig(t, f, false)
			policy := f.c.Reclamation
			f.c.Reclamation = nil
			f.start()
			f.ok(fsapi.Command{Operation: fsapi.Unlink, Parent: f.c.Storage.Root, Name: "worn"})
			if n := orphanCount(f); n != 1 {
				t.Fatalf("fixture: %d orphans", n)
			}
			f.stop()
			f.c.Reclamation = policy
			f.c.Storage.Reuse, f.c.Storage.Trim = trim, trim
			f.workspace()
			f.start()
			if n := orphanCount(f); n != 0 {
				t.Fatalf("%d orphans after the start sweep", n)
			}
			if !trim { // a trim may be unlinking what the check reads
				checkCited(f, worn.id)
			}
			f.stop()
			resume(f)
			if n := orphanCount(f); n != 0 {
				t.Fatalf("%d orphans after the next start", n)
			}
			orphanOf(f, "last")
		})
	}
}

// TestPowerCutAroundShortReclaim cuts power at each stage of the removal's
// batch and of the reclaim's batch. Whatever was not synced is lost; the
// next start, or the removal done again, ends without the object.
func TestPowerCutAroundShortReclaim(t *testing.T) {
	for _, stage := range []string{"appended", "synced", "read-back", "advanced"} {
		for batch := 1; batch <= 2; batch++ {
			t.Run(fmt.Sprintf("%s/batch=%d", stage, batch), func(t *testing.T) {
				f := setup(t, "sim")
				smallWorn(t, f, false)
				f.start()
				id := wearSmall(f)
				hits := 0
				f.service.tail.stage = func(s string) error {
					if s == stage {
						if hits++; hits == batch {
							return errInjected
						}
					}
					return nil
				}
				if code := removeWornFile(f); code != fsapi.IO || hits != batch {
					t.Fatalf("the cut at batch %d of %d: %v", batch, hits, code)
				}
				_ = f.service.Close()
				f.service = nil
				for _, root := range f.roots {
					root.(*vfs.Simulator).Crash()
				}
				resume(f)
				if code := removeWornFile(f); code != fsapi.NotFound && (code != fsapi.OK || batch != 1) {
					t.Fatalf("the removal after the cut: %v", code)
				}
				checkCited(f, id)
				settled(f, id)
			})
		}
	}
}

const wornChildEnv = "HFS_WORN_CHILD"

// wornChild is one process that removes the worn file and dies at the nth
// hit of a stage of the commit or of a point of the store.
type wornChild struct {
	Paths     []string
	Selection apply.Selection
	Trim      bool
	Stage     string
	Hook      failpoint.Name
	Nth       uint64
}

func (c wornChild) name() string {
	return fmt.Sprintf("%s%s/hit=%d/trim=%v", c.Stage, c.Hook, c.Nth, c.Trim)
}

func wornChildren() []wornChild {
	var out []wornChild
	for _, trim := range []bool{false, true} {
		for nth := uint64(1); nth <= 2; nth++ { // the removal, the reclaim
			for _, stage := range []string{"appended", "synced", "read-back", "advanced"} {
				out = append(out, wornChild{Trim: trim, Stage: stage, Nth: nth})
			}
			for _, hook := range []failpoint.Name{failpoint.StorageOverlayBuilt, failpoint.StorageApplyMerged} {
				out = append(out, wornChild{Trim: trim, Hook: hook, Nth: nth})
			}
		}
		// The payload's removal, and the commit at the clean stop.
		for _, hook := range []failpoint.Name{failpoint.StoragePayloadUnlinked, failpoint.StorageCommitPages, failpoint.StorageCommitMeta} {
			out = append(out, wornChild{Trim: trim, Hook: hook, Nth: 1})
		}
	}
	return out
}

// TestKillAroundShortReclaim kills the process at every step of the removal
// and the reclaim; the next start, with Trim on in the kept workspace, ends
// without the object.
func TestKillAroundShortReclaim(t *testing.T) {
	for _, c := range wornChildren() {
		t.Run(c.name(), func(t *testing.T) {
			t.Parallel()
			f := &fixture{t: t, backend: "os", counter: 20000, base: t.TempDir()}
			setupIn(t, f)
			smallWorn(t, f, c.Trim)
			f.start()
			id := wearSmall(f)
			f.stop()
			// The child starts on the journal and workspace left here.
			if !c.Trim {
				f.workspace()
			}
			c.Paths, c.Selection = append(f.paths[:2:2], f.paths[len(f.paths)-3:]...), f.c.Selection
			runWornChild(t, c)
			resume(f)
			if code := removeWornFile(f); code != fsapi.NotFound {
				t.Fatalf("the acknowledged journal still has the name: %v", code)
			}
			settled(f, id)
		})
	}
}

func runWornChild(t *testing.T, c wornChild) {
	t.Helper()
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestWornChild$", "-test.count=1")
	cmd.Env = append(os.Environ(), wornChildEnv+"="+string(raw))
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != opidChildExit {
		t.Fatalf("the child did not die: %v\n%s", err, out)
	}
}

// TestWornChild is the child process of TestKillAroundShortReclaim. It does
// nothing in a normal run.
func TestWornChild(t *testing.T) {
	raw := os.Getenv(wornChildEnv)
	if raw == "" {
		t.Skip("child: run only by TestKillAroundShortReclaim")
	}
	var c wornChild
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, backend: "os", c: fixtureConfig("os")}
	var roots []*vfs.OS
	for _, dir := range c.Paths {
		root, err := vfs.NewOS(t.Context(), dir)
		if err != nil {
			t.Fatal(err)
		}
		roots = append(roots, root)
	}
	f.c.Source, f.c.Reservations = roots[0], roots[1]
	f.c.Workspace = Workspace{ID: uid(30000), Data: roots[2], Journal: roots[3], Progress: roots[4]}
	f.c.Selection = c.Selection
	smallWorn(t, f, c.Trim)
	reg, ctl := failpoint.NewForTesting()
	f.c.Storage.Failpoints = reg
	f.start()
	wearPins(f, "worn", smallPins) // a trim at the clean stop dropped the first ones
	if c.Hook != "" {
		if _, err := ctl.Enable(c.Hook, failpoint.Rule{Action: failpoint.Crash, ExitCode: opidChildExit, Nth: c.Nth}); err != nil {
			t.Fatal(err)
		}
	}
	hits := uint64(0)
	f.service.tail.stage = func(s string) error {
		if s == c.Stage {
			if hits++; hits == c.Nth {
				os.Exit(opidChildExit)
			}
		}
		return nil
	}
	if code := removeWornFile(f); code != fsapi.OK {
		t.Fatal(code)
	}
	f.stop()
}

// removeWornAtLimit removes the worn file under the lowest byte limit, by
// steps of 64, at which the removal passes, and leaves that limit.
func removeWornAtLimit(f *fixture) {
	f.t.Helper()
	s, most := f.service, f.service.config.Apply.MaxBytes
	for limit := s.writer.Usage().Bytes; limit <= most; limit += 64 {
		s.config.Apply.MaxBytes = limit
		if code := removeWornFile(f); code == fsapi.OK {
			return
		} else if code != fsapi.NoSpace {
			f.t.Fatalf("the removal with a limit of %d bytes: %v", limit, code)
		}
	}
	f.t.Fatal("fixture: the removal never passed")
}

// TestShortReclaimNearLimit: the removal of a worn file needs no room for
// its reclaim, and the reclaim takes none from what the service owes. The
// byte limit is the lowest at which the removal passes while the releases
// of 40 held pins are owed; those are more bytes than the reclaim.
func TestShortReclaimNearLimit(t *testing.T) {
	f := setup(t, "sim")
	smallWorn(t, f, false)
	f.c.Limits.Reservations = 100
	f.start()
	id := wearSmall(f)
	var held []fsapi.ObjectID
	for i := range 40 {
		a := f.create(f.c.Storage.Root, fmt.Sprintf("held%d", i))
		f.ok(fsapi.Command{Operation: fsapi.Release, Handle: a.Handle})
		held = append(held, a.Attr.Object)
	}
	s, most := f.service, f.c.Apply.MaxBytes
	removeWornAtLimit(f)
	if n := orphanCount(f); n != 1 || len(s.orphans) != 0 || s.State() != Serving {
		t.Fatalf("%d orphans, %d owed, state %v: the reclaim used room that is owed", n, len(s.orphans), s.State())
	}
	ids := len(s.ids)
	f.ok(fsapi.Command{Operation: fsapi.Reap})
	if n := len(s.ids); n != ids || orphanCount(f) != 1 {
		t.Fatalf("a skipped reclaim kept its operation ID: %d IDs, before %d; %d orphans", n, ids, orphanCount(f))
	}
	for _, id := range held {
		f.ok(fsapi.Command{Operation: fsapi.Forget, Object: id, Count: 1})
	}
	s.config.Apply.MaxBytes = most
	f.ok(fsapi.Command{Operation: fsapi.Reap})
	checkCited(f, id)
	f.stop()
	resume(f)
	settled(f, id)
}

// TestShortReclaimLeavesRoomForRemoves: with Trim off, where the shortened
// list would take the room that only removes may use, the reclaim cites the
// newest release alone. The object is gone, and the room is left.
func TestShortReclaimLeavesRoomForRemoves(t *testing.T) {
	t.Run("the long list fits", func(t *testing.T) {
		shortReclaimLeavesRoom(t, 8, func(int64) int64 { return 20 << 10 })
	})
	t.Run("only removes are admitted", func(t *testing.T) {
		shortReclaimLeavesRoom(t, 2, func(used int64) int64 { return used / 8 })
	})
}

// shortReclaimLeavesRoom removes the worn file with room bytes of journal
// left, and then files more.
func shortReclaimLeavesRoom(t *testing.T, files int, room func(used int64) int64) {
	f := setup(t, "sim")
	smallWorn(t, f, false)
	f.start()
	id := wearSmall(f)
	for i := range files {
		orphanFree(f, fmt.Sprintf("later%d", i))
	}
	s := f.service
	before := s.writer.Usage().Bytes
	s.config.Apply.MaxBytes = before + room(before)
	if code := removeWornFile(f); code != fsapi.OK {
		t.Fatal(code)
	}
	got, found, err := lastReclaim(t.Context(), s, id)
	all, scanErr := scannedReleases(t.Context(), s, id)
	if err != nil || scanErr != nil || !found || len(got) != 1 || got[0] != all[len(all)-1] {
		t.Fatalf("the reclaim (found: %v) cites %d of %d releases, %v, %v: want the newest one", found, len(got), len(all), err, scanErr)
	}
	if grown := s.writer.Usage().Bytes - before; grown > 4<<10 {
		t.Fatalf("the removal took %d bytes", grown)
	}
	for i := range files {
		f.ok(fsapi.Command{Operation: fsapi.Unlink, Parent: f.c.Storage.Root, Name: fmt.Sprintf("later%d", i)})
	}
	f.stop()
	resume(f)
	settled(f, id)
}

// orphanFree makes a file and drops every reference to it.
func orphanFree(f *fixture, name string) {
	f.t.Helper()
	r := f.create(f.c.Storage.Root, name)
	f.ok(fsapi.Command{Operation: fsapi.Release, Handle: r.Handle})
	f.ok(fsapi.Command{Operation: fsapi.Forget, Object: r.Attr.Object, Count: 1})
}
