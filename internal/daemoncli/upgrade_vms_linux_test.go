package daemoncli

// An upgrade of all three nodes without a full stop (task m15; docs/Upgrade.md): a volume that an older build made and serves, a Linux
// client that reads and writes at C all the time, and one daemon after the other that starts with the build of this checkout.

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// upgradeFrom is the older build: main of 2026-12-31, 19:04, PR 156. Its asks of a takeover end two before those of 2027-01-01, so no takeover
// goes on between the two. In an earlier one the daemon does not say what it loaded, so a broker has no inventory for its guest.
const upgradeFrom = "df766dc6b"

const gateSaid = "version gate: this build reads all"

// upgrade are the two builds.
type upgrade struct {
	*takeoverVMs
	old, now string // the SHA-256 of each
}

func sumOfFile(t *testing.T, name string) string {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "sha256sum", name).Output()
	if err != nil || len(out) < 64 {
		t.Fatalf("sha256sum %s: %v", name, err)
	}
	return string(out[:64])
}

// buildsOld puts the older build in the place of homelabfs. That of this checkout is homelabfs.new then.
func (u *upgrade) buildsOld() {
	t := u.t
	commit := os.Getenv("HFS_UPGRADE_FROM")
	if commit == "" {
		commit = upgradeFrom
	}
	source := t.TempDir()
	tree := exec.CommandContext(t.Context(), "git", "archive", commit)
	tree.Dir = "../.."
	raw, err := tree.Output()
	if err != nil {
		t.Errorf("no source of %s: %v; in a shallow clone: git fetch --unshallow", commit, err)
		return
	}
	unpack := exec.CommandContext(t.Context(), "tar", "-xf", "-", "-C", source) //nolint:gosec // a folder of this test
	unpack.Stdin = bytes.NewReader(raw)
	build := exec.CommandContext(t.Context(), "go", "build", "-ldflags=-s -w", "-o", u.bin+"/homelabfs.old", "./cmd/homelabfs") //nolint:gosec // a folder of this test
	build.Dir, build.Env = source, append(os.Environ(), "GOOS=freebsd", "GOARCH=amd64", "CGO_ENABLED=0")
	for _, c := range []*exec.Cmd{unpack, build} {
		if out, err := c.CombinedOutput(); err != nil {
			t.Errorf("the older build: %v\n%s", err, out)
			return
		}
	}
	if err := errors.Join(os.Rename(u.bin+"/homelabfs", u.bin+"/homelabfs.new"), os.Rename(u.bin+"/homelabfs.old", u.bin+"/homelabfs")); err != nil {
		t.Error(err)
		return
	}
	u.old, u.now = sumOfFile(t, u.bin+"/homelabfs"), sumOfFile(t, u.bin+"/homelabfs.new")
	t.Logf("from %s, SHA-256 %s, to %s", commit, u.old, u.now)
}

// installs puts a build in the place of homelabfs on VM m, as a package does. The daemon that runs goes on with its own.
func (u *upgrade) installs(m int, build string) {
	u.t.Helper()
	u.on(m, nil, "cp -p "+u.dir+"/"+build+" "+u.dir+"/homelabfs.part && mv "+u.dir+"/homelabfs.part "+u.dir+"/homelabfs")
}

// programInode is the command that prints the inode of the program that the daemon of a VM runs. nfs-status names a digest only for a node that serves.
const programInode = `fstat -p $(cat pid) | awk '$4 == "text" { print $6 }'`

// runs says whether the daemon of m runs the program that is installed there, and that this one is the build with this digest.
func (u *upgrade) runs(m int, sum string, installed bool) {
	u.t.Helper()
	got := strings.Fields(string(u.on(m, nil, "cd "+u.dir+" && "+programInode+" && stat -f %i homelabfs && sha256 -q homelabfs")))
	if len(got) != 3 || (got[0] == got[1]) != installed || got[2] != sum {
		u.t.Fatalf("%s runs the installed program: %v, and that is %s: %q", u.names[m], installed, sum, got)
	}
}

// changes ends the daemon of m in order, and starts it with this build. Its VM runs on.
func (u *upgrade) changes(m int, build, sum string) {
	u.t.Helper()
	u.installs(m, build)
	u.gone[m] = true
	u.term(m)
	u.relaunches(m)
	u.logged(m, "started again")
	u.runs(m, sum, true)
}

// slowestSince is the longest round of the client behind the first n.
func (u *upgrade) slowestSince(n int) (slowest float64) {
	u.t.Helper()
	took, _ := u.rounds()
	for _, s := range took[n:] {
		slowest = max(slowest, s)
	}
	return slowest
}

// B changes its build, goes back to the older one and comes forward again, and the client at C does not wait for it. Then C changes its
// build, and one takeover, in which A is stopped, gives the volume to the new daemons of C and B. That is the one wait of the client. A comes
// back with the new build and has all copies. At no time were all three daemons down, and no file is lost or done twice.
func TestLabUpgradeThreeVMs(t *testing.T) {
	u := &upgrade{}
	x, c := roundsAtCWith(t, " again", "", func(c *Config) { c.AllOriginNamelessEnd, c.AllOriginAdmin = true, true }, func(x *takeoverVMs) {
		u.takeoverVMs = x
		x.plain, x.built = true, u.buildsOld
		x.prepared = func(m int) {
			x.putFile(m, "homelabfs.new", filepath.Join(x.bin, "homelabfs.new"))
			x.putFile(m, "homelabfs.old", filepath.Join(x.bin, "homelabfs"))
			x.on(m, nil, "chmod 700 "+x.dir+"/homelabfs.new "+x.dir+"/homelabfs.old")
		}
	})
	for m := range x.configs {
		u.runs(m, u.old, true)
	}
	before, _ := x.rounds()

	x.restartFlags = " --version-gate"
	t.Log("B gets the new build")
	u.changes(1, "homelabfs.new", u.now)
	x.logged(1, gateSaid)
	x.moreRounds(3)
	t.Log("B goes back to the older build")
	flags := x.restartFlags
	x.restartFlags = ""
	u.changes(1, "homelabfs.old", u.old)
	x.restartFlags = flags
	x.moreRounds(3)
	t.Log("B gets the new build again")
	u.changes(1, "homelabfs.new", u.now)
	x.moreRounds(3)
	t.Logf("no wait for B: the slowest round meanwhile took %.0f s, and %.0f s before", u.slowestSince(len(before)), u.slowestSince(0))
	if s := u.slowestSince(len(before)); s > 60 {
		t.Errorf("the client waited %.0f s for B", s)
	}

	t.Log("C gets the new build")
	u.installs(0, "homelabfs.new") // for its next start; its daemon is the older one until the takeover stops it
	u.changes(2, "homelabfs.new", u.now)
	x.logged(2, gateSaid)
	u.runs(0, u.now, false)
	x.noRound()
	x.gone[0] = true // the broker stops its VM
	x.finishes(x.begins(" --cold"), x.noRound)
	x.logged(2, labReady)
	x.moreRounds(5)
	for _, m := range []int{1, 2} {
		if _, fenced, err := x.fences.Fenced(x.names[m]); err != nil || fenced {
			t.Errorf("the VM of %s was stopped: %v, %v", x.names[m], fenced, err)
		}
	}

	t.Log("A comes back with the new build")
	x.comesBack(0)
	x.logged(0, gateSaid)
	for m := range x.configs {
		u.runs(m, u.now, true)
	}
	x.roundsEnd(c)
	x.at, x.lost, x.next = 0, 1, 2
	x.until("a plan of A for the loss of B without a block", x.unblocked)
}
