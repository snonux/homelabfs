//go:build linux

package daemoncli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Attacks of the second look at gl5 (4fe8fc69) on the whole daemon.

// A build before gl5 filled the volume with files of 100 KiB that were cut to 2 KiB. HFS_GL5_FILL is a
// test binary of that build with a test TestGivenFill, which opens the volume of the config in GIVEN,
// fills it so if FILL is set, and prints a line that begins with GIVEN.
//
// Finding K1: this build then refuses the start that the older one makes. That is so by decision
// (docs/spec/Durability/05-full-dataset.md, "A volume that an older build filled"). Settled is that the
// refusal says what helps, that the flag opens the volume, and that the older build still does.
func TestReviewGl5bK1_AVolumeThatTheBuildBeforeFilled(t *testing.T) {
	if os.Getenv("HFS_GL5_FILL") == "" {
		t.Skip("HFS_GL5_FILL names no test binary of a build before gl5, which this needs")
	}
	c := trimVolume(t)
	onSmallDisk(t, c, "96m")
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	older := func(fill string) string {
		child := exec.Command(os.Getenv("HFS_GL5_FILL"), "-test.run=^TestGivenFill$")
		child.Env = append(os.Environ(), "GIVEN="+string(raw), "FILL="+fill)
		out, _ := child.CombinedOutput()
		for _, line := range strings.Split(string(out), "\n") {
			if strings.HasPrefix(line, "GIVEN") {
				return line
			}
		}
		t.Fatalf("the older build says nothing: %.500s", out)
		return ""
	}
	t.Log("the older build fills it: ", older("yes"))
	t.Log("free KiB: ", freeOf(t, c.VolumeDir)>>10)
	l, err := openLocalWith(t.Context(), c, nfsDefault)
	t.Logf("this build: %.330v", err)
	if err == nil {
		closeTrimVolume(t, l)
	} else if !errors.Is(err, errStartRoom) || !strings.Contains(err.Error(), "an older build filled this volume") {
		t.Error("the refusal does not say what it is, and what helps")
	}
	tight := c
	tight.tightStart = true
	l, err = openLocalWith(t.Context(), tight, nfsDefault)
	t.Logf("this build, forced: %.200v; free KiB: %d", err, freeOf(t, c.VolumeDir)>>10)
	if err != nil {
		t.Fatal("the flag does not open it")
	}
	closeTrimVolume(t, l)
	t.Log("the older build: ", older(""))
}

// With trim and the flag the removes stop at the room of the stop. There the volume is killed with
// nothing committed, or stopped, and starts on just that disk, twice, with and without the flag.
func TestReviewGl5bTrimWithTheFlagThenAKill(t *testing.T) {
	const files = 700
	name := func(i int) string { return fmt.Sprintf("%04d%s", i, strings.Repeat("e", 200)) }
	for _, kill := range []bool{false, true} {
		for _, first := range []bool{false, true} { // the flag at the first start with trim: no workspace is kept yet
			t.Run(fmt.Sprintf("kill %v first %v", kill, first), func(t *testing.T) {
				t.Parallel()
				c := trimVolume(t)
				onSmallDisk(t, c, "128m")
				c.Trim = !first
				l := openVolumeWith(t, c, nfsDefault)
				root := l.service.FrontendInfo().Root
				for i := range files {
					send(t, l, fsapi.Command{Operation: fsapi.Mkdir, Parent: root, Name: name(i), Mode: 0o700})
				}
				closeTrimVolume(t, l)
				c.Trim = true
				tight := c
				tight.tightStart = true
				l = openVolumeWith(t, tight, nfsDefault)
				ballastTo(t, c, 12<<20)
				removed, code := 0, fsapi.OK
				for ; removed < files; removed++ {
					if code = codeOf(t, l, fsapi.Command{Operation: fsapi.Rmdir, Parent: root, Name: name(removed)}); code != fsapi.OK {
						break
					}
					if free := freeOf(t, c.VolumeDir); removed%20 == 19 && free > 5<<20 { // others take more
						ballastTo(t, c, free-(300<<10))
					}
				}
				left := freeOf(t, c.VolumeDir)
				disk := c
				if kill {
					disk = copyVolume(t, c)
					if err := os.Rename(disk.VolumeDir+".away", disk.VolumeDir+".first"); err != nil {
						t.Fatal(err)
					}
					onSmallDisk(t, disk, "128m")
					ballastTo(t, disk, left)
				}
				if err := l.close(); err != nil {
					t.Errorf("the stop: %v", err)
				}
				for n, flag := range []bool{false, true} {
					how := disk
					how.tightStart = flag
					l, err := openLocalWith(t.Context(), how, nfsDefault)
					if err != nil {
						t.Fatalf("start %d with %d KiB: %v", n, left>>10, err)
					}
					for i := range files {
						got := codeOf(t, l, fsapi.Command{Operation: fsapi.Lookup, Parent: root, Name: name(i), Unreferenced: true})
						if (got == fsapi.OK) != (i >= removed) {
							t.Fatalf("directory %d: %v, %d were removed", i, got, removed)
						}
					}
					closeTrimVolume(t, l)
				}
				t.Logf("%d removed, then %v with %d KiB; after two starts %d KiB", removed, code, left>>10, freeOf(t, disk.VolumeDir)>>10)
			})
		}
	}
}
