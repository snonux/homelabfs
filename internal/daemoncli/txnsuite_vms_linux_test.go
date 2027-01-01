package daemoncli

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/txconformance"
)

const (
	suiteUser = "www" // an ordinary user that every FreeBSD has: of the daemons and of the transactions, on the three VMs
	suiteUID  = 80    // and its group
)

// suiteVMs are three daemons with transactions in VMs, which run as an ordinary user, and a Linux client
// whose kernel has the volume mounted at A and at C. FreeBSD cannot be the client: its mount fails without an answer to FSSTAT, which a lab volume
// does not give (docs/design/Lab-mount.md, "Limits"). The keys are those of a volume that can be taken over: over three machines a volume with
// transactions is formed only with "authority-first-identity --ordered", which asks for the readiness, and that and a mount go together only there.
type suiteVMs struct {
	*takeoverVMs
	a, c string
}

func startSuiteVMs(t *testing.T) *suiteVMs {
	t.Helper()
	x := newTakeoverVMsWith(t, func(c *Config, listen string) {
		withVMTakeover(c, listen)
		withLabMount(c, listen)
		c.AllOriginNFSLabTakeover = true
		withTransactionsInstead(0, c)
	}, false, func(x *takeoverVMs) { x.user = suiteUser })
	x.opened()
	v := &suiteVMs{takeoverVMs: x}
	v.on(3, nil, "mkdir -p -m 711 "+v.dir) // the user of the files has to get through it to the mounts
	v.a, v.c, _ = v.mountFormed(labMountOptions)
	bin := t.TempDir()
	build := exec.CommandContext(t.Context(), "go", "build", "-ldflags=-s -w", "-o", bin+"/", "./cmd/hfs-mount-ops")
	build.Dir, build.Env = "../..", append(os.Environ(), "GOOS=linux", "GOARCH=amd64", "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	v.putFile(3, "hfs-mount-ops", filepath.Join(bin, "hfs-mount-ops"))
	v.on(3, nil, "chmod 700 "+v.dir+"/hfs-mount-ops")
	return v
}

// mounts starts a program on the client that does what it is told on the two mounts.
func (v *suiteVMs) mounts() *txconformance.RemoteMounts {
	t := v.t
	t.Helper()
	c := v.vm(context.Background(), "ssh", v.names[3], v.dir+"/hfs-mount-ops --disposable-validation "+v.a+" "+v.c)
	var said bytes.Buffer
	c.Stderr = &said
	in, err := c.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := c.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = in.Close() // the program ends with its input
		if err := c.Wait(); err != nil || said.Len() > 0 {
			t.Logf("the program on the client: %v\n%s", err, said.String())
		}
	})
	return txconformance.NewRemoteMounts(in, out)
}

// asks is txconformance.MountSuite.Ask: the command on the VM of A.
func (v *suiteVMs) asks(number uint64, words ...string) (got admin.Transaction, err error) {
	return v.asksAt(0, number, words...)
}

func (v *labVMs) asksAt(m int, number uint64, words ...string) (got admin.Transaction, err error) {
	command := v.program() + "transaction --config " + v.dir + "/config.json --volume " + v.configs[m].VolumeID + " --number " + strconv.FormatUint(number, 10) + " " + strings.Join(words, " ")
	out, err := v.try(m, nil, command)
	return answerOf(number, words, out, err)
}

// suiteMust is a file operation that works.
func suiteMust(t *testing.T, m txconformance.Mounts, op txconformance.FileOp) txconformance.FileAnswer {
	t.Helper()
	a, err := m.Do(op)
	if err != nil {
		t.Fatalf("%s %s at mount %d: %v", op.Do, op.Path, op.Mount, err)
	}
	return a
}

// The cases of txconformance with the volume mounted at A and at C by a real kernel, and between the
// two mounts what no client may do. Then two programs look at a folder all the time, one through each mount, while transactions move a folder there and
// back and put a new file in the place of another: no look shows half of one, an older file, or no file.
func TestTransactionSuiteThreeVMs(t *testing.T) {
	v := startSuiteVMs(t)
	mounts := v.mounts()
	suite := &txconformance.MountSuite{Mounts: mounts, Ask: v.asks, Asker: fsapi.Cred{UID: suiteUID, GID: suiteUID}, Budget: vmStep}
	suitePasses(t, suite, txconformance.Cases(), mountSkips())
	v.watched(mounts, suite.Next())
	for _, r := range suiteMust(t, mounts, txconformance.FileOp{Do: txconformance.OpExdev}).Results {
		t.Logf("%s %s %s", r.Status, r.Case, r.Detail)
		if r.Status != txconformance.Pass {
			t.Errorf("%s: %s", r.Case, r.Detail)
		}
	}
	v.on(3, nil, "umount "+v.a+" && umount "+v.c)
	v.notOver(0)
	v.notOver(2)
	v.term(2)
	v.term(1)
	v.gone[0] = true
	v.on(0, nil, "kill -TERM $(cat "+v.dir+"/pid)")
	select {
	case err := <-v.exits[0]: // as in ended, and here the last line is of the test binary that runs the daemon
		lines := strings.Split(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(v.logs[0].String()), "FAIL")), "\n")
		if last := lines[len(lines)-1]; err != nil && !strings.HasSuffix(last, "A's released closure still retains published claims; retirement is RC/W: BUSY") {
			t.Errorf("daemon 0: %v: %s", err, last)
		}
	case <-time.After(vmStep):
		t.Fatal("daemon 0 does not stop")
	}
}

// watched is the second half of TestTransactionSuiteThreeVMs. first is a number that no transaction has had yet.
func (v *suiteVMs) watched(mounts txconformance.Mounts, first uint64) {
	t := v.t
	t.Helper()
	const top, rounds = "watched/", 8
	seed := func(mount int, name string, kind fsapi.Kind, data []byte) {
		t.Helper()
		suiteMust(t, mounts, txconformance.FileOp{Do: txconformance.OpSeed, Mount: mount, Path: name, Kind: kind, Mode: 0o755, UID: suiteUID, GID: suiteUID, Data: data})
	}
	seed(0, "watched", fsapi.Directory, nil)
	seed(0, top+txconformance.MovedName(0), fsapi.Directory, nil)
	seed(0, top+txconformance.SavedName, fsapi.Regular, txconformance.SavedText(0))
	type seen struct {
		said []byte
		err  error
	}
	var watches [2]chan seen
	for m := range watches {
		watches[m] = make(chan seen, 1)
		look := v.mounts()
		go func() {
			a, err := look.Do(txconformance.FileOp{Do: txconformance.OpWatch, Mount: m, Path: "watched", Target: "watched/stop"})
			watches[m] <- seen{a.Data, err}
		}()
	}
	number := first
	commits := func(words ...string) {
		t.Helper()
		if got, err := v.asks(number, words...); err != nil || got.State != admin.TransactionCommitted {
			t.Fatalf("%v: %+v, %v", words, got, err)
		}
		number++
	}
	for n := 1; n <= rounds; n++ {
		seed(n%2, top+"new", fsapi.Regular, txconformance.SavedText(n))
		commits(admin.TransactRename, "--replace", "/"+top+"new", "/"+top+txconformance.SavedName)
		commits(admin.TransactRename, "/"+top+txconformance.MovedName(n-1), "/"+top+txconformance.MovedName(n))
	}
	time.Sleep(2 * time.Second) // a look or two at the end
	seed(0, top+"stop", fsapi.Directory, nil)
	for m, w := range watches {
		select {
		case got := <-w:
			t.Logf("mount %d: %s", m, got.said)
			var looks, moves, place, files, last, again int // a look meets each replacement at most once
			if _, err := fmt.Sscanf(string(got.said), "%d looks, %d places up to %d, %d files up to %d, %d read again", &looks, &moves, &place, &files, &last, &again); got.err != nil || err != nil ||
				moves < 3 || place != rounds || files < 3 || last != rounds || again > rounds {
				t.Errorf("mount %d saw %q: %v %v", m, got.said, got.err, err)
			}
		case <-time.After(vmStep):
			t.Fatalf("mount %d: the look has no end", m)
		}
	}
}

// The takeover of TestLabTakeoverMountThreeVMs with transactions: the Linux client at C goes on without an error, and the command for a transaction that
// A committed before it lost its power says at B, which is A then, what it said. It does nothing again, and the next number works.
func TestLabTakeoverMountTransactionsThreeVMs(t *testing.T) {
	x, c := roundsAtCWith(t, "", "", func(c *Config) { // each round takes the last name of two files, and without the second key the volume has room for some 25 rounds
		withTransactionsInstead(0, c)
		c.AllOriginNamelessEnd = true
	})
	commits := func(m int, number uint64, words ...string) admin.Transaction {
		t.Helper()
		got, err := x.asksAt(m, number, words...)
		if err != nil || got.State != admin.TransactionCommitted {
			t.Fatalf("at %s: %v: %+v, %v", x.names[m], words, got, err)
		}
		return got
	}
	for range 5 { // the volume would be full by now without the second key
		x.moreRounds(7)
	}
	first := commits(0, 1, admin.TransactRename, "/through-a", "/moved")
	if got := string(x.on(3, nil, "cat "+c+"/moved/file && ls "+c)); got != "of A\nmoved\nwork\n" {
		t.Errorf("behind the first transaction: %q", got)
	}
	t.Log("A loses its power")
	x.gone[0] = true
	x.host("cut", 0)
	x.finishes(x.begins(""), x.noRound)
	if again := commits(1, 1, admin.TransactRename, "/through-a", "/moved"); again != first {
		t.Errorf("%+v behind the takeover, and it was %+v", again, first)
	}
	commits(1, 2, admin.TransactRename, "/moved", "/through-a")
	x.roundsEnd(c)
}

// A program at A moves a directory there and back, one transaction after the other, and A loses its power while one is asked for, about in the middle
// of the time that one takes. Whether A had begun it then is only logged. A Linux client writes at C meanwhile. Behind the takeover each transaction that the program had an answer for says the same at B, which is A then. The one
// without an answer is done or not done, and the tree that the client sees is what its status says. Asked again it is done, once; or the takeover has
// ended it as aborted, and then it keeps that answer, and the move goes by the next number.
func TestLabTakeoverTransactionsCutThreeVMs(t *testing.T) {
	x, c := roundsAtCWith(t, "", "ROUND_TIMES=10 ROUND_PAUSE=4", func(c *Config) { withTransactionsInstead(0, c) })
	places := []string{"/through-a", "/moved"} // behind a transaction with an even number, and with an odd one
	words := func(number uint64) []string {
		return []string{admin.TransactRename, places[(number+1)%2], places[number%2]}
	}
	sees := func(why string, number uint64) {
		t.Helper()
		if got := string(x.on(3, nil, "cat "+c+places[number%2]+"/file && ls "+c)); !strings.HasPrefix(got, "of A\n") || strings.Contains(got, places[(number+1)%2][1:]) {
			t.Errorf("%s: the client sees %q, and number %d was the last one", why, got, number)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	program := x.vm(ctx, "ssh", x.names[0], `n=1; while :; do [ $((n % 2)) = 0 ] && w="/moved /through-a" || w="/through-a /moved"
echo asks; `+x.program()+"transaction --config "+x.dir+"/config.json --volume "+x.configs[0].VolumeID+` --number $n rename $w || exit 1; n=$((n + 1)); done`)
	said, err := program.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := program.Start(); err != nil {
		t.Fatal(err)
	}
	var answers []admin.Transaction
	var took, asked time.Duration
	began := time.Now()
	lines := bufio.NewScanner(said)
	for lines.Scan() {
		if lines.Text() == "asks" {
			if asked = time.Since(began); len(answers) < 5 {
				continue
			}
			break
		}
		number := uint64(len(answers)) + 1
		got, err := answerOf(number, words(number), lines.Bytes(), nil)
		if err != nil || got.Number != number {
			t.Fatalf("number %d: %s: %v", number, lines.Text(), err)
		}
		answers, took = append(answers, got), time.Since(began)-asked
	}
	if len(answers) < 5 {
		t.Fatalf("the program ends after %d transactions: %v", len(answers), lines.Err())
	}
	time.Sleep(took / 2)
	x.gone[0] = true
	x.host("cut", 0)
	t.Logf("A lost its power %v after the last question, and the one before took %v", time.Since(began)-asked, took)
	time.AfterFunc(10*time.Second, cancel) // if ssh does not notice
	for lines.Scan() {                     // an answer that came just before the cut counts
		number := uint64(len(answers)) + 1
		if got, err := answerOf(number, words(number), lines.Bytes(), nil); err == nil && got.Number == number {
			answers = append(answers, got)
		}
	}
	cancel()
	_ = program.Wait() // it ended with A
	x.finishes(x.begins(""), x.noRound)

	open := uint64(len(answers)) + 1
	status, err := x.asksAt(1, open, admin.TransactStatus)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d transactions had an answer, and the next one: %+v", len(answers), status)
	last := open - 1
	if status.State == admin.TransactionCommitted {
		last = open
	}
	sees("behind the takeover", last)
	for n, want := range answers {
		if again, err := x.asksAt(1, want.Number, words(want.Number)...); err != nil || again != want {
			t.Errorf("answer %d was %+v, and is %+v: %v", n+1, want, again, err)
		}
	}
	sees("behind the same commands again", last)
	number := open
	if status.State == admin.TransactionAborted {
		if got, err := x.asksAt(1, open, words(open)...); err != nil || got != status {
			t.Errorf("number %d was %+v, and asked again it is %+v: %v", open, status, got, err)
		}
		sees("behind the aborted one", last)
		number++
	}
	for move := open; move <= open+2 || move%2 == 0; move, number = move+1, number+1 { // the last one leaves the directory where roundsEnd looks
		if got, err := x.asksAt(1, number, words(move)...); err != nil || got.State != admin.TransactionCommitted {
			t.Fatalf("number %d: %+v, %v", number, got, err)
		}
		sees("behind the next one", move)
	}
	x.roundsEnd(c)
}
