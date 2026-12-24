package smokeadapter

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// F1 on FreeBSD, where the review could not run it: the last part of the look refuses a file
// or directory with a flag that forbids to unlink it, before anything goes. The archive flag
// is no such flag, and ZFS sets it on every new file.
//
// THIS TEST IS RED until F1 is cured.
func TestLookSeesFlags(t *testing.T) {
	const uarch, sunlnk, schg, sappnd = 0x800, 0x100000, 0x20000, 0x40000
	i := strings.Index(lookBody, "x=$(find ")
	if i < 0 {
		t.Fatal("the look has another last part: look again at this test")
	}
	c, err := script{name: "look", body: lookBody[i:]}.command()
	must(t, err)
	for name, tc := range map[string]struct {
		flags     int
		directory bool
		refused   bool
	}{
		"none":                   {0, false, false},
		"archive":                {uarch, false, false},
		"immutable":              {schg, false, true},
		"append only":            {sappnd, false, true},
		"no unlink":              {sunlnk, false, true},
		"immutable, a directory": {schg, true, true},
	} {
		dir := t.TempDir()
		at := dir + "/x"
		if tc.directory {
			must(t, os.Mkdir(at, 0o700))
		} else {
			must(t, os.WriteFile(at, nil, 0o600))
		}
		if err := unix.Chflags(at, tc.flags); err != nil {
			t.Logf("NOT TESTED: %s: %v", name, err)
			continue
		}
		run := exec.Command("sh", "-c", "c="+t.TempDir()+"; export c; "+c.line)
		run.Dir = dir
		out, _ := run.CombinedOutput()
		must(t, unix.Chflags(at, 0))
		if strings.Contains(string(out), "look failed:") != tc.refused {
			t.Errorf("%s: %q", name, out)
		}
	}
}
