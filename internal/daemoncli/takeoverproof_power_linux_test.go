//go:build linux

package daemoncli

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/vfs"
)

// proofTrace are the calls that the model of the disk knows (review_disk_model_test.go), and those by which an
// answer leaves the process.
const proofTrace = "trace=openat,write,pwrite64,writev,pwritev,pwritev2,ftruncate,fallocate,copy_file_range,sendfile,fsync,fdatasync,msync,rename,renameat,renameat2,mkdirat,linkat,unlinkat"

// powerCut is the life of one daemon as its disk saw it.
type powerCut struct {
	*lead
	victim int
	model  *diskModel
	trace  string
	given  map[uint16]bool // the answers that had begun to leave the process
	done   []string        // the writes that its client was told are done
	seen   map[[32]byte]bool
	states int
	rand   *rand.Rand
	starts []string // a disk behind each answer, for a real start
}

// The power goes after each call of C that changes or syncs its disk, from its first acknowledged write through all
// four steps: what was not synced is lost, or the names are kept and the bytes are lost, or some of both. Behind each
// cut the disk has every answer that had begun to leave the process, with its promise, and each write that the client
// was told is done. A model of the disk is cut, fed with the calls of the real process in the volume of three.
func TestProofPowerCut(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("strace"); err != nil {
		t.Skip("no strace: this test shows nothing here")
	}
	p := newProof(t, startEtcdMembers(t, 1), "", nil)
	x := &powerCut{victim: 2, model: modelOf(t, p.configs[2].ControlDir), trace: filepath.Join(t.TempDir(), "trace"), given: map[uint16]bool{}, seen: map[[32]byte]bool{}, rand: rand.New(rand.NewPCG(8, 6))}
	command := exec.CommandContext(t.Context(), "strace", "-f", "-y", "-xx", "-s", "4000000", "-o", x.trace, "-e", proofTrace,
		os.Args[0], "-test.run=^TestProofVictimHelper$", untilStdin)
	end, err := command.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	p.serveBeside(x.victim, command)
	x.lead = p.leadAt(1, nil)
	if err := x.reserves(60); err != nil {
		t.Fatal(err)
	}
	x.everyStep()
	x.again(x.victim)
	if err := errors.Join(end.Close(), p.victim().cmd.Wait()); err != nil {
		t.Fatal(err)
	}
	x.cuts()
	x.judge()
	for i, dir := range x.starts {
		x.startsOn(dir, i+1)
	}
}

// powerStride: a cut behind each call, and behind each eighth under the race detector. The replay is one goroutine, in
// which the detector finds nothing, and with it the replay takes more than a minute. An answer or a write that is done
// is looked at in both.
func powerStride() int {
	if proofRace {
		return 8
	}
	return 1
}

// startsOn starts C on what a cut left of its disk right behind the first answers: it is held, and gives them again.
func (x *powerCut) startsOn(dir string, answers int) {
	x.t.Helper()
	c := x.p.configs[x.victim]
	c.ControlDir, c.AllOriginAuthority = dir, filepath.Join(dir, "authority")
	x.p.configs[x.victim] = c
	writeAllOrigin(x.t, configName(c), c)
	if err := normalnode.InstallAuthorityFile(c.AllOriginAuthority, x.auth); err != nil {
		x.t.Fatal(err)
	}
	was := x.p.launch(x.victim)
	x.p.starts(x.victim)
	x.p.held(x.victim)
	old := &controller{t: x.t, s: x.p.serveCluster, me: x.me, peer: newAsker(x.t, x.p.serveCluster, x.m, x.me.Incarnation), auth: x.auth, hash: x.hash, attempt: x.attempt}
	s, now := old.session(x.victim)
	for i, step := range liveSteps {
		got, refusal := old.says(s, old.request(step, was))
		if i < answers && !bytes.Equal(got, x.answer(step, x.victim)) || i >= answers && refusal != "OTHER_LAUNCH" {
			x.t.Errorf("step %d behind a cut after %d answers: %x, %s", step, answers, got, refusal)
		}
	}
	x.p.stopOne(x.victim)
	x.p.lives[x.victim] = x.p.lives[x.victim][:1]
	if now == was {
		x.t.Fatal("the same launch again")
	}
}

// cuts replays the trace, and looks at each different disk that a cut can leave.
func (x *powerCut) cuts() {
	x.t.Helper()
	n := 0
	x.model.replayTrace(x.t, x.marked(), func(c call) {
		if n++; n%powerStride() != 0 {
			return
		}
		x.look(fmt.Sprintf("cut %d after %s", n, c.name))
	}, x.says)
	raw, err := os.ReadFile(x.p.configs[x.victim].AllOriginAuthority) // the test wrote it, and not the daemon
	if err != nil {
		x.t.Fatal(err)
	}
	x.model.root.now["authority"] = newInode(false)
	x.model.root.now["authority"].data = raw
	x.model.requireEqual(x.t)
	x.t.Logf("%d calls, %d different disks, %d writes done", n, x.states, len(x.done))
	if x.states < 50/powerStride() || len(x.starts) != len(liveSteps) || len(x.given) != len(liveSteps) || len(x.done) < proofWrites {
		x.t.Fatalf("the trace is not what this test is for: %v", x.given)
	}
}

// look cuts the power now, in each way.
func (x *powerCut) look(what string) {
	x.t.Helper()
	if len(x.done) == 0 {
		return
	}
	for _, how := range []cutLoss{{lost, lost}, {kept, lost}, {lost, kept}, {mixed, lost}} {
		x.cut(how, fmt.Sprintf("%s, names %d, bytes %d", what, how.names, how.bytes))
	}
}

// says hears of an answer that begins to leave, or a write that is done: from that moment on it has to be there.
func (x *powerCut) says(line string) {
	var step uint16
	for l := range strings.Lines(line) {
		if data, ok := strings.CutPrefix(strings.TrimSpace(l), "done "); ok {
			x.done = append(x.done, data+" ")
		} else if _, err := fmt.Sscanf(l, "given %d", &step); err == nil {
			if !x.given[step] {
				dir := filepath.Join(shortBase(x.t), "control")
				x.model.write(x.t, dir, cutLoss{lost, lost}, x.rand)
				x.starts = append(x.starts, dir)
			}
			x.given[step] = true
		} else {
			continue
		}
		x.look("as it said " + strings.TrimSpace(l))
	}
}

var sends = regexp.MustCompile(`^\d+ +(write|writev)\(`)

// marked is the trace with a line before each call that sends an answer to a step: from its begin on the answer
// counts as given.
func (x *powerCut) marked() string {
	x.t.Helper()
	in, err := os.Open(x.trace)
	if err != nil {
		x.t.Fatal(err)
	}
	defer func() { _ = in.Close() }()
	name := x.trace + "-marked"
	var out bytes.Buffer
	escaped := func(raw []byte) string {
		var b strings.Builder
		for _, c := range raw {
			b.WriteString(`\x` + hex.EncodeToString([]byte{c}))
		}
		return b.String()
	}
	lines := bufio.NewReader(in)
	for {
		line, err := lines.ReadString('\n')
		if err != nil {
			break
		}
		for _, step := range liveSteps {
			if sends.MatchString(line) && !strings.Contains(line, participantHex) && strings.Contains(line, escaped(x.answer(step, x.victim))) {
				mark := fmt.Sprintf("given %d\n", step)
				fmt.Fprintf(&out, "0 write(1<mark>, \"%s\", %d) = %d\n", escaped([]byte(mark)), len(mark), len(mark))
			}
		}
		out.WriteString(line)
	}
	if err := os.WriteFile(name, out.Bytes(), 0o600); err != nil {
		x.t.Fatal(err)
	}
	return name
}

// participantHex is in the path of a file of the answer store, as strace writes it.
var participantHex = func() string {
	var b strings.Builder
	for _, c := range []byte(participant.Directory) {
		b.WriteString(`\x` + hex.EncodeToString([]byte{c}))
	}
	return b.String()
}()

// cut looks at one disk, if it is a new one.
func (x *powerCut) cut(how cutLoss, what string) {
	x.t.Helper()
	dir := filepath.Join(x.t.TempDir(), "control")
	x.model.write(x.t, dir, how, x.rand)
	defer func() { _ = os.RemoveAll(filepath.Dir(dir)) }()
	sum := sumOf(x.t, dir, len(x.done)*len(liveSteps)+len(x.given))
	if x.seen[sum] {
		return
	}
	x.seen[sum] = true
	x.states++
	x.answersKept(dir, what)
	x.writesKept(dir, what)
	if x.t.Failed() {
		x.t.FailNow()
	}
}

// answersKept: each answer that was given is in its file, for which the next launch holds the authority, and behind
// C1 the promise is there too.
func (x *powerCut) answersKept(dir, what string) {
	x.t.Helper()
	root, err := vfs.NewOS(x.t.Context(), dir)
	if err != nil {
		x.t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	for step := range x.given {
		raw, err := os.ReadFile(answerFile(Config{ControlDir: dir}, x.attempt.Attempt, step))
		if err != nil || !bytes.Contains(raw, x.answer(step, x.victim)) {
			x.t.Errorf("%s: the answer to step %d was given, and is not on the disk: %v", what, step, err)
		}
	}
	if gates, err := participant.Look(x.t.Context(), root, uuidN(1), x.p.launch(x.victim).Node); err != nil || len(x.given) > 0 && gates.Held(x.hash) == nil {
		x.t.Errorf("%s: the next launch may install the authority: %v", what, err)
	}
	if !x.given[participant.StepPromise] && !x.given[participant.StepRights] {
		return
	}
	floor, err := promise.Open(x.t.Context(), root, promise.Config{Cluster: uuidN(1), Generation: uuidN(11)})
	if err != nil {
		x.t.Fatalf("%s: %v", what, err)
	}
	lineage := promise.Lineage{Cluster: uuidN(1), Generation: uuidN(11), Volume: uuidN(7)}
	if held, err := floor.Holds(x.t.Context(), lineage, x.result(participant.StepPromise, x.victim).Promise); err != nil || !held {
		x.t.Errorf("%s: the promise was given, and is not on the disk: %v", what, err)
	}
}

// writesKept: the journal has the choice and the result of each write that is done, and the last frame of a C2
// that was given.
func (x *powerCut) writesKept(dir, what string) {
	x.t.Helper()
	frames := x.framesIn(filepath.Join(dir, "normal-journal"), what)
	var data, chosen, results []record.NormalRef
	names := map[record.NormalRef]string{}
	for _, raw := range frames {
		r, err := record.DecodeNormal(raw)
		if err != nil {
			x.t.Fatal(err)
		}
		switch f := r.Payload.(type) {
		case record.OriginFragment:
			ref, err := record.NormalReference(f.GrantBytes)
			if err != nil {
				x.t.Fatal(err)
			}
			g, err := record.DecodeNormal(f.GrantBytes)
			if err != nil {
				x.t.Fatal(err)
			}
			if w, ok := g.Payload.(record.NormalGrant).Mutation.Intent.Arguments.(record.Write); ok {
				data, names[ref] = append(data, ref), string(w.Data)
			}
		case record.OriginChoice:
			if f.Choice == 1 {
				chosen = append(chosen, f.Grant)
			}
		case record.NormalResult:
			results = append(results, f.Grant)
		}
	}
	whole := map[string]bool{}
	for _, ref := range data {
		whole[names[ref]] = slices.Contains(chosen, ref) && slices.Contains(results, ref)
	}
	for _, d := range x.done {
		if !whole[strings.TrimSpace(d)] {
			x.t.Errorf("%s: %q is done, and the journal has not all of it", what, d)
		}
	}
	if last := x.result(participant.StepRights, x.victim).Last; x.given[participant.StepRights] && last.Sequence > uint64(len(frames)) {
		x.t.Errorf("%s: C2 closed at frame %d, and %d are there", what, last.Sequence, len(frames))
	}
}

func (x *powerCut) framesIn(root, what string) [][]byte {
	x.t.Helper()
	disk, err := vfs.NewOS(x.t.Context(), root)
	if err != nil {
		x.t.Fatal(err)
	}
	defer func() { _ = disk.Close() }()
	streams, err := segment.OriginStreams(x.t.Context(), disk, uuidN(1), uuidN(7), x.p.launch(x.victim).Node)
	if err != nil || len(streams) != 1 {
		x.t.Fatalf("%s: the journals are %v, %v", what, streams, err)
	}
	local, err := segment.ReadOriginLocal(x.t.Context(), disk, streams[0], proofOptions().journals)
	if err != nil {
		x.t.Fatalf("%s: %v", what, err)
	}
	return local.Frames
}
