package daemoncli

// An upgrade of all three nodes without a full stop (task m15; docs/Upgrade.md): a volume that an older build made and serves, a Linux
// client that reads and writes at C all the time, and one daemon after the other that starts with the build of this checkout.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
)

// upgradeFrom is the older build: main of 2026-12-31, 19:04, PR 156. Its asks of a takeover end two before those of 2027-01-01, so no takeover
// that a node of this build leads goes on with one of it. In an earlier one the daemon does not say what it loaded, so a broker has no inventory for its guest.
const upgradeFrom = "df766dc6b"

// transactionsFrom is the older build for a volume with transactions: main of 2027-01-01, PR 185. In an earlier one B's first word behind a takeover had
// 5 s, and behind a slow takeover no transaction begins any more.
const transactionsFrom = "736cf9958"

const gateSaid = "version gate: this build reads all"

// upgrade are the two builds.
type upgrade struct {
	*takeoverVMs
	from     string // the commit of the older one, if HFS_UPGRADE_FROM does not say another
	old, now string // the SHA-256 of each
	guests   bool   // a daemon of the pair gets its build with a new launch of its guest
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
		commit = u.from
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

// ends ends the daemon of m in order, if it runs.
func (u *upgrade) ends(m int) {
	u.t.Helper()
	if !u.gone[m] {
		u.gone[m] = true
		u.term(m)
	}
}

// changes ends the daemon of m in order, and starts it with this build. Its VM runs on, unless u.guests says that it has to start again too.
func (u *upgrade) changes(m int, build, sum string) {
	u.t.Helper()
	u.installs(m, build)
	u.ends(m)
	if u.guests {
		u.on(m, nil, "sync")
		u.host("cut", m)
		u.rises(m)
	} else {
		u.relaunches(m)
	}
	u.logged(m, "started again")
	if u.restartFlags != "" {
		u.logged(m, gateSaid)
	}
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

// servesOld forms a volume with the older build, and starts the program of the Linux client at C.
func servesOld(t *testing.T, from, environment string, set func(*Config)) (u *upgrade, c string) {
	t.Helper()
	u = &upgrade{from: from}
	_, c = roundsAtCWith(t, " again", environment, func(c *Config) { c.AllOriginAdmin = true; set(c) }, func(x *takeoverVMs) {
		u.takeoverVMs = x
		x.plain, x.built = true, u.buildsOld
		x.prepared = func(m int) {
			x.putFile(m, "homelabfs.new", filepath.Join(x.bin, "homelabfs.new"))
			x.putFile(m, "homelabfs.old", filepath.Join(x.bin, "homelabfs"))
			x.on(m, nil, "chmod 700 "+x.dir+"/homelabfs.new "+x.dir+"/homelabfs.old")
		}
	})
	for m := range u.configs {
		u.runs(m, u.old, true)
	}
	return u, c
}

// bringsJournals ends the daemon of x.at and then that of x.lost, and gives what the second did last to x.next, as a volume with transactions needs it.
// In this order, since a change of a client that waits at x.at for a node that leads gets an I/O error if the daemon there ends. The VMs run on.
func (u *upgrade) bringsJournals() {
	u.t.Helper()
	u.ends(u.at)
	u.ends(u.lost)
	said := string(u.homelabfs(u.lost, "takeover-journals --config "+u.dir+"/config.json --authority "+hexHash(u.hash)))
	u.t.Log(said)
	for _, word := range strings.Fields(said) {
		if strings.Contains(word, ".journals-") {
			u.on(u.next, bytes.NewReader(u.on(u.lost, nil, "cat "+word)), "umask 077; cat >"+word)
			return
		}
	}
	u.t.Fatal("no file of the journals")
}

// changesOver gives this build to x.next, to x.at and, by the takeover that stops its VM, to x.lost. Clients wait from its begin on if the
// volume has transactions, and else from the stop of x.at on. serves is what has to be so behind the takeover, before x.lost comes back.
func (u *upgrade) changesOver(build, sum string, wait, serves func()) {
	t := u.t
	t.Helper()
	began := time.Now()
	if u.configs[u.next].AllOriginTransactions {
		t.Logf("%s and %s end, and %s gets the journals of the second", u.names[u.at], u.names[u.lost], u.names[u.next])
		u.bringsJournals()
	}
	t.Logf("%s gets %s", u.names[u.next], build)
	u.changes(u.next, build, sum)
	if u.configs[u.next].AllOriginTransactions {
		u.logged(u.next, "this node has all journals of the lost node now")
	}
	u.installs(u.lost, build) // for its next start
	t.Logf("%s gets %s", u.names[u.at], build)
	u.changes(u.at, build, sum)
	u.gone[u.lost] = true // the broker stops its VM
	u.finishes(u.begins(" --cold"), wait)
	u.logged(u.at, labReady)
	t.Logf("%s and %s lead with %s, %v after the first stop", u.names[u.next], u.names[u.at], build, time.Since(began).Round(time.Second))
	serves()
	t.Logf("%s comes back with %s", u.names[u.lost], build)
	u.comesBack(u.lost)
	for m := range u.configs {
		u.runs(m, sum, true)
	}
}

// mountsAt mounts the volume at node m, where no client was, and a program makes some rounds there, in a folder of its own.
func (u *upgrade) mountsAt(m int, environment string) {
	u.t.Helper()
	at := u.dir + "/late"
	u.on(3, nil, "umask 022; mkdir "+at+" && mount -t nfs -o "+labMountOptions+" "+u.addresses[m]+":/ "+at)
	mounted := true
	u.t.Cleanup(func() {
		if mounted { // the test failed: free the VM for the next run
			_ = u.vm(context.Background(), "ssh", u.names[3], "umount -f -l "+at).Run()
		}
	})
	before, _ := u.rounds() // of the client at C
	if got := string(u.on(3, nil, "cat "+at+"/through-a/file && ls "+at+" "+at+"/work && wc -l <"+at+"/work/log")); !strings.HasPrefix(got, "of A\n") || !strings.HasSuffix(got, "log\nsaved\n"+itoa(len(before))+"\n") {
		u.t.Errorf("a new mount at %s shows %q, and the client at C made %d rounds", u.names[m], got, len(before))
	}
	u.on(3, nil, "cd "+u.dir+" && mkdir "+at+"/late && mv rounds rounds.first && : >rounds && rm stop && { setsid nohup env "+environment+" python3 rounds.py "+at+"/late "+u.dir+"/stop >rounds 2>&1 </dev/null & }")
	u.moreRounds(3)
	u.on(3, nil, "touch "+u.dir+"/stop")
	u.until("the end of the program", func() error {
		if took, all := u.rounds(); !all {
			return fmt.Errorf("%d rounds", len(took))
		}
		return nil
	})
	u.on(3, nil, "umount "+at)
	mounted = false
}

// goesBack gives the older build to a volume that a takeover gave to the new one, by the next takeover: A's node first, which only keeps copies, then
// C's and B's. A's node and C's have the volume then, and a client mounts at A.
func (u *upgrade) goesBack(serves func()) {
	t := u.t
	t.Helper()
	u.at, u.lost, u.next, u.leads = 0, 1, 2, 1
	u.until("a plan of A for the loss of B without a block", u.unblocked)
	u.restartFlags = "" // this older build refuses a volume with a takeover by name with --version-gate
	t.Log("A gets the older build")
	u.changes(0, "homelabfs.old", u.old)
	u.copiesAt(0, 1, 2)
	u.until("a plan of the older build at A without a block", u.unblocked)
	u.changesOver("homelabfs.old", u.old, func() {}, serves)
	u.at, u.lost, u.next, u.leads = 1, 2, 0, 2
	u.until("a plan of B for the loss of C without a block", u.unblocked)
}

// Behind the upgrade, with the takeover done and A back, the volume goes back to the older build by the same steps. No file is lost. This older
// build is from before PR 178: it does not take the word of a daemon that the ones before it in its guest are over, so the guests of its pair start again too, by the launch guard, which closes the launch before.
func TestLabUpgradeBackThreeVMs(t *testing.T) {
	u, c := servesOld(t, upgradeFrom, "", func(c *Config) { c.AllOriginNamelessEnd = true })
	u.restartFlags = " --version-gate"
	u.changesOver("homelabfs.new", u.now, u.noRound, func() { u.roundsEnd(c) })
	u.guests, u.launcher = true, ".new" // it has no guest-launch either
	u.goesBack(func() { u.mountsAt(0, "") })
}

// The upgrade of a volume with transactions, and its way back. Each change waits from the stop of A's daemon on. What a transaction was told
// with one build, the same command is told with the other, and the next number works.
func TestLabUpgradeTransactionsThreeVMs(t *testing.T) {
	const few = "ROUND_TIMES=10 ROUND_PAUSE=4" // the volume has room for some 20 rounds
	u, c := servesOld(t, transactionsFrom, few, func(c *Config) { withTransactionsInstead(0, c) })
	places := []string{"/through-a", "/moved"}
	var answers []admin.Transaction
	asks := func(m int, number uint64) admin.Transaction {
		t.Helper()
		var got admin.Transaction
		u.until("number "+itoa(int(number))+" at "+u.names[m], func() (err error) { // it is unknown until the node has all behind a takeover, and a person asks again then
			if got, err = u.asksAt(m, number, admin.TransactRename, places[(number+1)%2], places[number%2]); err == nil && got.State != admin.TransactionCommitted {
				err = fmt.Errorf("%+v", got)
				t.Log(err)
			}
			return err
		})
		return got
	}
	// two more at m, which leads, behind the same answers as before
	moves := func(m int) {
		t.Helper()
		for n, want := range answers {
			if got := asks(m, uint64(n)+1); got != want {
				t.Errorf("number %d was %+v, and is %+v", n+1, want, got)
			}
		}
		for range 2 {
			answers = append(answers, asks(m, uint64(len(answers))+1))
		}
	}
	moves(0)
	u.restartFlags = " --version-gate"
	u.changesOver("homelabfs.new", u.now, u.noRound, func() { moves(1); u.roundsEnd(c) })
	u.goesBack(func() { moves(2); u.mountsAt(0, few) })
}

// B changes its build, goes back to the older one and comes forward again, and the client at C does not wait for it. Then C changes its
// build, and one takeover, in which A is stopped, gives the volume to the new daemons of C and B. That is the one wait of the client. A comes
// back with the new build and has all copies. At no time were all three daemons down, and no file is lost or done twice.
func TestLabUpgradeThreeVMs(t *testing.T) {
	u, c := servesOld(t, upgradeFrom, "", func(c *Config) { c.AllOriginNamelessEnd = true })
	x := u.takeoverVMs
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
