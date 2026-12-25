package powercut

import (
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
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/nfsfront/nfsdev"
	"git.buetow.org/homelabfs/internal/storage"
)

// A correct run must be able to pass (review R6). These tests run the volume jobs of whole
// rounds, with the plan, sizes, points and pauses of the lab, over a disk that loses only
// what nobody had synced (disk_test.go), and judge them. Long, over many seeds:
//
//	HFS_POWERCUT_MODEL=9 go test ./internal/powercut -run TestACorrectRunPassesAndALossDoesNot -v -timeout 3h
//
// The number is how many runs of 24 rounds each, plain and as many with --trim. Each has a
// process of its own, for a held writer keeps its store and its files open until it ends:
// that is up to 2 GiB of memory for a run, and -parallel says how many there are at a time.

// modelEnv names the number of long runs, modelOneEnv the one that this process is to run,
// modelOutEnv the file for its counts.
const (
	modelEnv    = "HFS_POWERCUT_MODEL"
	modelOneEnv = "HFS_POWERCUT_MODEL_ONE"
	modelOutEnv = "HFS_POWERCUT_MODEL_OUT"
)

// modelRun is one run of the lab in the model.
type modelRun struct {
	name          string
	first, rounds int
	o             Options
	slow          time.Duration // of each sync of the disk
	// putBack gets each volume at its first opening after the cut.
	putBack func(t *testing.T, e RoundEvidence, j Job, rng *rand.Rand)
}

// modelRuns are the short runs of the quick set, or the long ones.
func modelRuns(t *testing.T) (runs []modelRun) {
	n, _ := strconv.Atoi(os.Getenv(modelEnv))
	if n == 0 {
		return []modelRun{{name: "short-1", first: 1, rounds: 2}, {name: "short-2", first: 3, rounds: 2, slow: time.Millisecond},
			{name: "short-3", first: 2, rounds: 1, o: Options{Trim: true}}}
	}
	for i := range n {
		for _, trim := range []bool{false, true} {
			runs = append(runs, modelRun{name: fmt.Sprintf("model-%d-%v", i, trim), first: 1, rounds: 24, o: Options{Trim: trim},
				slow: []time.Duration{0, 2 * time.Millisecond, 8 * time.Millisecond}[i%3]})
		}
	}
	return runs
}

// run runs the rounds and returns their evidence. The streams are made up and good: this
// is about the volumes.
func (m modelRun) run(t *testing.T) (all []RoundEvidence) {
	root, logged := t.TempDir(), 0
	rng := rand.New(rand.NewPCG(seedOf(m.name, 0, 0), 6))
	for n := m.first; n < m.first+m.rounds; n++ {
		full := PlanRound(m.name, root, n, logged, m.o)
		r := full
		r.Jobs = slices.DeleteFunc(slices.Clone(full.Jobs), func(j Job) bool { return j.Kind == KindFrames })
		if err := Init(t.Context(), r); err != nil {
			t.Fatal(err)
		}
		a := m.round(t, r, rng)
		if len(a.Errors) > 0 || a.Ended != EndedByCut {
			t.Fatalf("round %d: %+v", n, a)
		}
		e := RoundEvidence{Round: full, Acks: a, Cut: madeUp(1, Options{})[0].Cut}
		e.Cut.BootBefore, e.Cut.BootAfter = fmt.Sprint(m.name, n), fmt.Sprint(m.name, n+1)
		if m.putBack != nil {
			for _, j := range r.Jobs {
				m.putBack(t, e, j, rng)
			}
		}
		results, err := Verify(t.Context(), r, a)
		if err != nil {
			t.Fatal(err)
		}
		if n == m.first+m.rounds-1 {
			last, err := VerifyLeft(t.Context(), r, a)
			if err != nil {
				t.Fatal(err)
			}
			results = append(results, last)
		}
		for _, j := range full.Jobs {
			if j.Kind == KindFrames {
				results = append(results, goodResult(j))
				for _, k := range j.Keys() {
					a.Count[k] = goodCount(j)
				}
			}
			if !j.Left {
				_ = os.RemoveAll(j.Dir)
			}
		}
		e.Results = results
		logged = a.Count["left"]
		all = append(all, e)
	}
	return all
}

// voice is the output of a model's writer until its machine falls silent. The writer looks at
// its output without a lock (gone, in listen), as nothing changes it in the real tool; so a
// test must not put another one in its place while the writer runs.
type voice struct {
	mu    sync.Mutex
	out   io.Writer
	quiet bool
}

func (v *voice) Write(p []byte) (int, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.quiet {
		return len(p), nil
	}
	return v.out.Write(p)
}

// silence returns when a line under way is out; nothing is heard after it.
func (v *voice) silence() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.quiet = true
}

// round runs the writers and the recorder of one round, takes the power when the recorder
// asks for it, and leaves in each directory what the disk still had.
func (m modelRun) round(t *testing.T, r Round, rng *rand.Rand) *Acks {
	t.Helper()
	var mu sync.Mutex
	disks := map[string]*modelDisk{}
	fromWriter, toRecorder := io.Pipe()
	fromRecorder, toWriter := io.Pipe()
	said := &voice{out: toRecorder}
	w := &writer{out: said, confirmed: map[string]int{}, armed: make(chan struct{}), running: make(chan struct{})}
	w.cond = sync.NewCond(&w.mu)
	w.disk = func(j Job, o *nfsdev.GateOptions) {
		mu.Lock()
		defer mu.Unlock()
		disks[j.Name] = newModelDisk(j, m.slow)
		disks[j.Name].under(o)
	}
	for _, j := range r.Jobs {
		go func() {
			if err := w.job(context.Background(), j); err != nil {
				w.say("E %s %s", j.Name, strings.ReplaceAll(err.Error(), "\n", "; "))
			}
		}()
	}
	go func() { _ = w.listen(fromRecorder) }()
	dir := t.TempDir()
	times := DefaultTimes()
	times.Lead, times.Drain = time.Duration(rng.IntN(300))*time.Millisecond, 50*time.Millisecond
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		for {
			if _, err := os.Stat(filepath.Join(dir, CutRequest)); err == nil {
				break
			}
			select {
			case <-t.Context().Done():
				return
			case <-time.After(time.Millisecond):
			}
		}
		mu.Lock()
		defer mu.Unlock()
		// The machine is silent from here on; what is still under way may reach its disk.
		said.silence()
		for _, d := range disks {
			d.cut()
		}
		if err := os.WriteFile(filepath.Join(dir, CutDone), nil, 0o600); err != nil {
			t.Error(err)
		}
	}()
	a, err := Record(t.Context(), r, dir, fromWriter, toWriter, times)
	if err != nil {
		t.Fatal(err)
	}
	if a.CutAsked {
		<-gone
	}
	_, _ = fromWriter.Close(), toWriter.Close()
	for _, name := range sorted(disks) {
		how, err := disks[name].image(rng)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("round %d %s: the disk kept %s", r.Number, name, how)
	}
	return a
}

// counted is what the blocks behind the rebuilds of a run were.
type counted struct{ Volumes, Rebuilt, Equal, EqualLost int }

func (c *counted) add(e []RoundEvidence) {
	j := &judge{left: findLeft(e)}
	for _, x := range e {
		for _, job := range x.Round.Jobs {
			see := func(b *BlockReport) {
				if b == nil {
					return
				}
				c.Rebuilt++
				if s := j.synced(x, job); b.Rewritten > 0 && s.command == b.Rewritten {
					c.Equal++
					if s.against(b) > b.Rewritten {
						c.EqualLost++
					}
				}
			}
			if m, ok := x.missed(job); ok {
				see(m.Block)
			}
			if i := slices.IndexFunc(x.Results, func(r Result) bool { return r.Job == job.Name }); i >= 0 && job.Kind == KindVolume {
				c.Volumes++
				see(x.Results[i].Block)
			}
		}
	}
}

// withoutFrames is the evidence of a writer that did not say at which frame it cut.
func withoutFrames(e []RoundEvidence) (out []RoundEvidence) {
	for _, x := range e {
		a := *x.Acks
		a.SyncedThrough = nil
		x.Acks = &a
		out = append(out, x)
	}
	return out
}

// modelCount collects what all runs said.
type modelCount struct {
	mu    sync.Mutex
	Total counted
	// Verdicts count the runs, Undecided the reasons of all that did not pass, Back what
	// came of the versions that were put back.
	Verdicts, Undecided, Back map[string]int
	// Before counts what was not decided without the frame of the cut.
	Before int
}

func newModelCount() *modelCount {
	return &modelCount{Verdicts: map[string]int{}, Undecided: map[string]int{}, Back: map[string]int{}}
}

func (c *modelCount) add(o *modelCount) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Total.Volumes += o.Total.Volumes
	c.Total.Rebuilt += o.Total.Rebuilt
	c.Total.Equal += o.Total.Equal
	c.Total.EqualLost += o.Total.EqualLost
	c.Before += o.Before
	for to, from := range map[*map[string]int]map[string]int{&c.Verdicts: o.Verdicts, &c.Undecided: o.Undecided, &c.Back: o.Back} {
		for k, n := range from {
			(*to)[k] += n
		}
	}
}

// TestACorrectRunPassesAndALossDoesNot: on a disk that loses only what was not synced there
// is no FAIL and nothing that is not decided, and a run of 24 rounds passes as a whole. (A
// short one has too few samples for that, but no finding and no hole.) The mirror: in each
// volume of the same runs one block gets a version back that a synced one had replaced, and
// every start that meets it is a FAIL.
func TestACorrectRunPassesAndALossDoesNot(t *testing.T) {
	t.Parallel()
	c, long, one := newModelCount(), os.Getenv(modelEnv) != "", os.Getenv(modelOneEnv)
	t.Run("runs", func(t *testing.T) {
		for _, m := range modelRuns(t) {
			if one != "" && m.name != one {
				continue
			}
			m.putBack = c.putBack
			t.Run(m.name, func(t *testing.T) {
				t.Parallel()
				if long && one == "" {
					c.add(m.alone(t))
					return
				}
				c.judge(t, m, m.run(t))
			})
		}
	})
	if one != "" {
		raw, err := json.Marshal(c)
		if err = errors.Join(err, os.WriteFile(os.Getenv(modelOutEnv), raw, 0o600)); err != nil {
			t.Error(err)
		}
		return
	}
	t.Logf("runs: %v; %+v; not decided if the frame of the cut were not known: %d; reasons now: %v", c.Verdicts, c.Total, c.Before, c.Undecided)
	t.Logf("put back: %v", c.Back)
	if c.Back[Fail] == 0 || long && c.Total.Equal == 0 {
		t.Error("the test shows nothing")
	}
}

// alone runs m in a process of its own.
func (m modelRun) alone(t *testing.T) *modelCount {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "count")
	cmd := exec.CommandContext(t.Context(), exe, "-test.run", "^TestACorrectRunPassesAndALossDoesNot$", "-test.v", "-test.timeout", "1h")
	cmd.Env = append(os.Environ(), modelOneEnv+"="+m.name, modelOutEnv+"="+out)
	said, err := cmd.CombinedOutput()
	if err != nil {
		t.Errorf("%v:\n%s", err, said)
	}
	c := newModelCount()
	raw, err := os.ReadFile(out)
	if err = errors.Join(err, json.Unmarshal(raw, c)); err != nil {
		t.Error(err)
	}
	return c
}

func (c *modelCount) judge(t *testing.T, m modelRun, e []RoundEvidence) {
	t.Helper()
	vs := JudgeCuts(e, m.o)
	all := verdictOf(t, vs, "all")
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Total.add(e)
	c.Verdicts[fmt.Sprintf("trim %v: %s", m.o.Trim, all.Verdict)]++
	c.Before += strings.Count(strings.Join(verdictOf(t, JudgeCuts(withoutFrames(e), m.o), "all").Why, "\n"), "not decided: the cut fell in command")
	for _, v := range vs {
		if v.Verdict == Fail || v.Verdict == Inconclusive && m.rounds >= 24 {
			t.Errorf("%s is %s:\n  %s", v.Name, v.Verdict, strings.Join(v.Why, "\n  "))
		}
	}
	for _, why := range all.Why {
		if strings.Contains(why, "FINDING") || strings.Contains(why, "nobody") || strings.Contains(why, "does not") || strings.Contains(why, "no result") {
			t.Errorf("not decided: %s", why)
			c.Undecided[why]++
		} else if all.Verdict != Pass && m.rounds >= 24 {
			c.Undecided[why]++
		}
	}
}

func (c *modelCount) putBack(t *testing.T, e RoundEvidence, j Job, rng *rand.Rand) {
	t.Helper()
	if !j.Reuse || j.Trim || j.Resume {
		return // no store is kept, or its journal does not begin at 1; a start was opened before
	}
	got := putOneBack(t, e, j, rng)
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, n := range got {
		c.Back[k] += n
	}
}

// lostVersion is a version of a block that a synced one had replaced.
type lostVersion struct {
	payload string
	block   int64
	version
}

// is reports that b is about this block. Equal bytes do not say so: blocks of zeros are many.
func (v lostVersion) is(t *testing.T, j Job, b *BlockReport) bool {
	t.Helper()
	commands, err := journalCommands(j.Dir)
	if err != nil || b.Command < 1 {
		return true // not known to be another one
	}
	id, ok := objectOf(commands[b.Command-1].args)
	return !ok || b.Block == v.block && id.Allocation.String() == filepath.Base(filepath.Dir(v.payload))
}

// putOneBack puts one synced version back in a copy of the volume and judges what its start
// says. If the start does not meet the block it takes another one, a few times: the redo may
// write over it whole, which is no loss, or give up before it at a block that the cut was
// allowed to take. Then nobody looks at this one (Power-cut-verdict.md, "Not tested").
func putOneBack(t *testing.T, e RoundEvidence, j Job, rng *rand.Rand) map[string]int {
	t.Helper()
	count := map[string]int{}
	s := e.Acks.syncedTo(j.Name)
	all := syncedVersions(t, j, s, rng)
	for _, v := range all[:min(len(all), 6)] {
		x := copied(t, j)
		p := filepath.Join(x.Dir, v.payload)
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		// A truncate that is lost leaves the file as long as it was.
		at := v.block * storage.BlockSize
		held := blockOf(raw, v.block)
		raw = append(raw, make([]byte, max(0, int(at)+len(bytes.TrimRight(v.data, "\x00"))-len(raw)))...)
		copy(raw[at:], v.data)
		if bytes.Equal(held, blockOf(raw, v.block)) {
			t.Fatalf("command %d's bytes change nothing in block %d of %s", v.command, v.block, v.payload)
		}
		if err := os.WriteFile(p, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		r := verifyVolume(t.Context(), x, e.Acks.Count[j.Name])
		_ = os.RemoveAll(filepath.Dir(x.Dir))
		one := RoundEvidence{Round: Round{Run: e.Round.Run, Number: e.Round.Number, Jobs: []Job{j}}, Acks: e.Acks, Cut: e.Cut, Results: []Result{r}}
		got := verdictOf(t, JudgeCuts([]RoundEvidence{one}, Options{}), j.Case)
		why := strings.Join(got.Why, "\n")
		switch {
		case got.Verdict == Fail:
			count[Fail]++
			if r.Block != nil && r.Block.Rewritten == s.command {
				count["FAIL at the command of the cut"]++
			}
			return count
		case r.Outcome == OutcomeOK && r.Fallback == "":
			count["nothing lost: written over by the redo, or behind the file's end"]++
		case r.Block != nil && !v.is(t, j, r.Block) && !strings.Contains(why, "FINDING"):
			count["the start gave up at another block"]++
		default:
			t.Errorf("round %d %s, command %d's bytes in block %d: %s\n%s", e.Round.Number, j.Name, v.command, v.block, got.Verdict, why)
			return count
		}
	}
	if len(all) > 0 {
		count["no block that the start meets"]++
	}
	return count
}

// syncedVersions lists, in a random order, what a sync had replaced and the volume does not
// hold.
func syncedVersions(t *testing.T, j Job, s syncedTo, rng *rand.Rand) (out []lostVersion) {
	t.Helper()
	kept := keptWorkspace(j.Dir)
	data := filepath.Join("workspaces", kept, "data")
	through, err := checkpointed(filepath.Join(j.Dir, data, "index.db"))
	if kept == "" || err != nil {
		return nil // no commit so far
	}
	through = max(through, s.frame)
	commands, err := journalCommands(j.Dir)
	if err != nil {
		t.Fatal(err)
	}
	last := map[string]uint64{} // the last command that wrote each payload
	for _, c := range commands {
		if id, ok := objectOf(c.args); ok {
			last[id.Allocation.String()] = c.sequence
		}
	}
	for _, p := range payloads(t, filepath.Join(j.Dir, data)) {
		raw, err := os.ReadFile(filepath.Join(j.Dir, data, p))
		if err != nil {
			t.Fatal(err)
		}
		for block := int64(0); block*storage.BlockSize < int64(len(raw)); block++ {
			b := &BlockReport{Sequence: last[filepath.Base(filepath.Dir(p))], Block: block}
			_, versions, err := b.history(j.script(), commands, 0)
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; i+1 < len(versions) && commands[versions[i+1].command-1].sequence <= through; i++ {
				if !bytes.Equal(versions[i].data, blockOf(raw, block)) {
					out = append(out, lostVersion{filepath.Join(data, p), block, versions[i]})
				}
			}
		}
	}
	rng.Shuffle(len(out), func(a, b int) { out[a], out[b] = out[b], out[a] })
	return out
}
