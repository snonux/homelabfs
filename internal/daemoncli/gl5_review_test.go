//go:build linux

package daemoncli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Attacks of the review of gl5 (2b9b6f87): the whole daemon after a forced start, and the build
// before. TestReviewGl5J<N>_* are findings, red until settled; the others are guards.

// look counts which of the first n files are there.
func lookAt(t *testing.T, l *localService, n int) (there []bool) {
	t.Helper()
	for i := range n {
		name, _ := tailFile(i)
		code := codeOf(t, l, fsapi.Command{Operation: fsapi.Lookup, Parent: l.service.FrontendInfo().Root, Name: name, Unreferenced: true})
		if code != fsapi.OK && code != fsapi.NotFound {
			t.Fatalf("%s: %v", name, code)
		}
		there = append(there, code == fsapi.OK)
	}
	return there
}

// After a forced start others take the disk down to the last block, step by step, while files are
// removed. Then the daemon is stopped or killed, and it is started again on what is left: ordinary,
// forced, and with room. No acknowledged remove comes back and no other file is missing.
func TestReviewGl5RemovesDownToTheLastBlock(t *testing.T) {
	const files = 60
	for _, trim := range []bool{false, true} {
		for _, kill := range []bool{false, true} {
			for _, left := range []uint64{0, 100 << 10, 290 << 10, 600 << 10, 1200 << 10} {
				t.Run(fmt.Sprintf("trim %v kill %v %d KiB", trim, kill, left>>10), func(t *testing.T) {
					t.Parallel()
					c := trimVolume(t)
					onSmallDisk(t, c, "64m")
					c.Trim = trim
					l := openVolumeWith(t, c, nfsDefault)
					putTailFiles(t, l, 0, files)
					closeTrimVolume(t, l)
					tight := c
					tight.tightStart = true
					l = openVolumeWith(t, tight, nfsDefault)
					removed, unsure := 0, -1
					var codes []string
					for free := left + 1<<20; unsure < 0 && removed < files; {
						ballastTo(t, c, free)
						name, _ := tailFile(removed)
						code := codeOf(t, l, fsapi.Command{Operation: fsapi.Unlink, Parent: l.service.FrontendInfo().Root, Name: name})
						if code == fsapi.OK {
							removed++
						} else {
							codes = append(codes, fmt.Sprint(code))
							if code != fsapi.NoSpace {
								unsure = removed
							}
							if free == left {
								break
							}
						}
						if free > left {
							free -= min(100<<10, free-left)
						}
					}
					gone := l.service.State()
					var stop error
					if kill { // what a kill leaves is the disk as it is; the copy has no lock
						whole := filepath.Join(t.TempDir(), "killed")
						if out, err := exec.Command("cp", "-a", c.VolumeDir, whole).CombinedOutput(); err != nil {
							t.Fatalf("%v: %s", err, out)
						}
						_ = l.close()
						if out, err := exec.Command("cp", "-a", "--remove-destination", whole+"/source", whole+"/workspaces", c.VolumeDir).CombinedOutput(); err != nil {
							t.Logf("the copy back: %.80s", out)
							ballastTo(t, c, 1<<40)
							if out, err := exec.Command("cp", "-a", "--remove-destination", whole+"/source", whole+"/workspaces", c.VolumeDir).CombinedOutput(); err != nil {
								t.Fatalf("%v: %s", err, out)
							}
						}
						ballastTo(t, c, left)
					} else {
						stop = l.close()
					}
					said := []string{}
					for _, how := range []Config{c, tight} {
						l, err := openLocalWith(t.Context(), how, nfsDefault)
						word := "serves"
						if errors.Is(err, errStartRoom) {
							word = "refused"
						} else if err != nil {
							word = fmt.Sprintf("failed: %.60v", err)
						} else {
							// Can it be emptied further?
							name, _ := tailFile(files - 1)
							word += fmt.Sprint(", remove ", codeOf(t, l, fsapi.Command{Operation: fsapi.Unlink, Parent: l.service.FrontendInfo().Root, Name: name}))
							_ = l.close()
						}
						said = append(said, word)
					}
					t.Logf("%d removed, answers %v, %v, the stop: %.60v; ordinary: %s; forced: %s; %d KiB free", removed, codes, gone, stop, said[0], said[1], freeOf(t, c.VolumeDir)>>10)
					ballastTo(t, c, 1<<40)
					l = openVolumeWith(t, tight, nfsDefault)
					for i, there := range lookAt(t, l, files-1) {
						if i != unsure && there != (i >= removed) {
							t.Errorf("file %d is there: %v; %d were removed", i, there, removed)
						}
					}
					closeTrimVolume(t, l)
				})
			}
		}
	}
}

// Many empty files give nothing back, so the removes after a forced start use up all but 286 KiB,
// without anybody else on the disk. Then the daemon stops, and starts on just that disk. Without the
// flag the removes leave the room of a commit.
//
// Finding J3: with trim the volume then neither stops, starts nor can be emptied until it gets more
// space, and without the flag it would stop and start.
func TestReviewGl5J3_EmptyFilesRemovedAfterAForcedStart(t *testing.T) {
	const files = 1500
	for _, trim := range []bool{false, true} {
		for _, flag := range []bool{false, true} {
			t.Run(fmt.Sprintf("trim %v flag %v", trim, flag), func(t *testing.T) {
				t.Parallel()
				c := trimVolume(t)
				onSmallDisk(t, c, "128m")
				c.Trim = trim
				l := openVolumeWith(t, c, nfsDefault)
				root := l.service.FrontendInfo().Root
				name := func(i int) string { return fmt.Sprintf("%04d%s", i, strings.Repeat("e", 200)) }
				for i := range files {
					send(t, l, fsapi.Command{Operation: fsapi.Mkdir, Parent: root, Name: name(i), Mode: 0o700})
				}
				closeTrimVolume(t, l)
				with := c
				with.tightStart = flag
				l = openVolumeWith(t, with, nfsDefault)
				ballastTo(t, c, 1500<<10)
				removed, code := 0, fsapi.OK
				for ; removed < files; removed++ {
					if code = codeOf(t, l, fsapi.Command{Operation: fsapi.Rmdir, Parent: root, Name: name(removed)}); code != fsapi.OK {
						break
					}
				}
				state, left := l.service.State(), freeOf(t, c.VolumeDir)>>10
				stop := l.close()
				after := freeOf(t, c.VolumeDir) >> 10
				said, served := "", 0
				for _, how := range []Config{c, with} {
					l, err := openLocalWith(t.Context(), how, nfsDefault)
					said += fmt.Sprintf(" %.90v;", err)
					if err == nil {
						served++
						_ = l.close()
					}
				}
				if trim && (stop != nil || served == 0) {
					t.Errorf("the stop: %.90v, and %d of 2 starts serve", stop, served)
				}
				t.Logf("%d removed, then %v, state %v, %d KiB free; the stop: %.90v, %d KiB; the starts:%s", removed, code, state, left, stop, after, said)
				ballastTo(t, c, 1<<40)
				l = openVolumeWith(t, with, nfsDefault)
				for i := range files {
					got := codeOf(t, l, fsapi.Command{Operation: fsapi.Lookup, Parent: l.service.FrontendInfo().Root, Name: name(i), Unreferenced: true})
					if i != removed && (got == fsapi.OK) != (i > removed) {
						t.Fatalf("directory %d: %v, %d were removed", i, got, removed)
					}
				}
				closeTrimVolume(t, l)
			})
		}
	}
}

// otherBuild opens and stops the volume with a test binary of another build (HFS_GL5_OLD) that has a
// test TestGivenVolume, which opens the volume of the config in GIVEN and prints a line that begins
// with GIVEN. It returns that line.
func otherBuild(t *testing.T, c Config) string {
	t.Helper()
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	child := exec.Command(os.Getenv("HFS_GL5_OLD"), "-test.run=^TestGivenVolume$")
	child.Env = append(os.Environ(), "GIVEN="+string(raw))
	out, _ := child.CombinedOutput()
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "GIVEN") {
			return line
		}
	}
	t.Fatalf("the other build says nothing: %s", out)
	return ""
}

// A volume that this build filled by small writes in place, on the build before and back.
func TestReviewGl5TheBuildBefore(t *testing.T) {
	if os.Getenv("HFS_GL5_OLD") == "" {
		t.Skip("HFS_GL5_OLD names no test binary")
	}
	c := trimVolume(t)
	onSmallDisk(t, c, "24m")
	l := openVolumeWith(t, c, nfsDefault)
	putTailFiles(t, l, 0, 20)
	name, data := tailFile(0)
	info := l.service.FrontendInfo()
	at := send(t, l, fsapi.Command{Operation: fsapi.Lookup, Parent: info.Root, Name: name, Unreferenced: true})
	h := send(t, l, fsapi.Command{Operation: fsapi.Open, Object: at.Attr.Object, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite}}).Handle
	n := 0
	for ; n < 7000; n++ {
		if code := codeOf(t, l, fsapi.Command{Operation: fsapi.Write, Handle: h, Generation: info.Generation, Offset: int64(n % len(data)), Data: data[n%len(data) : n%len(data)+1]}); code != fsapi.OK {
			t.Logf("write %d: %v", n, code)
			break
		}
	}
	closeTrimVolume(t, l)
	before := namesIn(t, c.VolumeDir)
	for round := range 2 {
		if round == 1 {
			if err := syscall.Mount("", c.VolumeDir, "", syscall.MS_REMOUNT, "size=128m"); err != nil {
				t.Fatal(err)
			}
		}
		free := freeOf(t, c.VolumeDir)
		said := otherBuild(t, c)
		t.Logf("round %d, %d writes in place, %d MiB free: the build before: %.330s", round, n, free>>20, said)
		if round == 0 && strings.Contains(said, "refused") && len(namesIn(t, c.VolumeDir)) != len(before) {
			t.Error("the build before changed something")
		}
		l = openVolumeWith(t, c, nfsDefault)
		for i := range 20 { // without a reference, which needs space
			name, data := tailFile(i)
			at := send(t, l, fsapi.Command{Operation: fsapi.Lookup, Parent: l.service.FrontendInfo().Root, Name: name, Unreferenced: true})
			h := send(t, l, fsapi.Command{Operation: fsapi.Open, Object: at.Attr.Object, Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly}}).Handle
			if got := send(t, l, fsapi.Command{Operation: fsapi.Read, Handle: h, Size: 1 << 16}); !bytes.Equal(got.Data, data) {
				t.Fatalf("round %d: %s differs", round, name)
			}
			send(t, l, fsapi.Command{Operation: fsapi.Release, Handle: h})
		}
		closeTrimVolume(t, l)
	}
}
