package powercut

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/nfsfront/nfsdev"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review R7 of o55. The mirror of correct_test.go puts back versions of which the judge
// knows that they were synced, and tries up to six of them. This disk instead leaves out
// syncs of payload files that it says it did, and knows itself what it lost. So it counts
// also the losses that the judge calls harmless or never sees.

// liar is one volume's disk that leaves out one in every so many payload syncs.
type liar struct {
	*modelDisk
	every int
	rng   *rand.Rand
	lie   sync.Mutex
	// claimed is, per payload file, the change that the last sync claimed to cover.
	claimed map[string]int
}

type lyingFS struct {
	modelFS
	l *liar
}

type lyingFile struct {
	modelFile
	l *liar
}

func (s lyingFS) Open(ctx context.Context, name string, flag int, perm os.FileMode) (vfs.File, error) {
	f, err := s.modelFS.Open(ctx, name, flag, perm)
	if m, ok := f.(modelFile); ok && filepath.Base(m.name) == "payload" {
		return lyingFile{m, s.l}, err
	}
	return f, err
}

func (f lyingFile) Sync(ctx context.Context) error {
	return f.sync(func() error { return f.modelFile.Sync(ctx) })
}
func (f lyingFile) DataSync(ctx context.Context) error {
	return f.sync(func() error { return f.modelFile.DataSync(ctx) })
}

func (f lyingFile) sync(g func() error) error {
	f.d.mu.Lock()
	began := f.d.at
	f.d.mu.Unlock()
	f.l.lie.Lock()
	lies := f.l.every > 0 && f.l.rng.IntN(f.l.every) == 0
	f.l.lie.Unlock()
	if lies {
		g = func() error { return f.d.change(func() error { time.Sleep(f.d.slow); return nil }) }
	}
	err := g()
	if err == nil {
		f.l.lie.Lock()
		f.l.claimed[f.name] = max(f.l.claimed[f.name], began)
		f.l.lie.Unlock()
	}
	return err
}

// lostBlock is a block that is older on the disk than a sync had claimed.
type lostBlock struct {
	file  string
	block int64
}

// lost compares the image with what the syncs had claimed.
func (l *liar) lost(t *testing.T) (out []lostBlock) {
	for _, name := range sorted(l.claimed) {
		raw, err := os.ReadFile(filepath.Join(l.dir, name))
		if err != nil {
			continue // unlinked since
		}
		all, from := l.payloads[name], 0
		size := len(raw)
		for i, c := range all {
			if c.at <= l.claimed[name] {
				from = i
			}
			size = max(size, len(c.data))
		}
		if len(all) == 0 {
			t.Fatalf("%s was synced and never opened", name)
		}
		for n := int64(0); n*storage.BlockSize < int64(size); n++ {
			if !slices.ContainsFunc(all[from:], func(c content) bool { return bytes.Equal(blockOf(c.data, n), blockOf(raw, n)) }) {
				out = append(out, lostBlock{name, n})
			}
		}
	}
	return out
}

// known is how many of the lost blocks were replaced at or below frame, by the journal.
func known(t *testing.T, j Job, lost []lostBlock, frame uint64) (n int) {
	commands, err := journalCommands(j.Dir)
	if err != nil {
		return -1 // trimmed
	}
	for _, l := range lost {
		id := filepath.Base(filepath.Dir(l.file))
		b := &BlockReport{Block: l.block}
		for _, c := range commands {
			if o, ok := objectOf(c.args); ok && o.Allocation.String() == id {
				b.Sequence = c.sequence
			}
		}
		_, versions, err := b.history(j.script(), commands, 0)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := readBlock(filepath.Join(j.Dir, l.file), l.block)
		b.compare(got, versions)
		if b.Rewritten > 0 && commands[b.Rewritten-1].sequence <= frame {
			n++
		}
	}
	return n
}

// healed says of each lost block what the commands behind the checkpoint, which the redo
// repeats, do to it.
func healed(t *testing.T, j Job, lost []lostBlock, through uint64) (out []string) {
	commands, err := journalCommands(j.Dir)
	if err != nil {
		return []string{"trimmed"}
	}
	for _, l := range lost {
		id, how := filepath.Base(filepath.Dir(l.file)), "the redo leaves it"
		at, end := l.block*storage.BlockSize, (l.block+1)*storage.BlockSize
		s, name := j.script(), ""
		for i, c := range commands {
			o := s.Next()
			if x, ok := objectOf(c.args); ok && x.Allocation.String() == id {
				name = o.Name
			} else if o.Kind == "rename" && name == o.To {
				name = ""
			} else if o.Kind == "rename" && name == o.Name {
				name = o.To
			}
			if u, ok := c.args.(record.Unlink); ok && u.Removed.Allocation.String() == id {
				name = ""
			}
			if x, ok := objectOf(c.args); !ok || x.Allocation.String() != id || c.sequence <= through {
				continue
			}
			size := int64(len(s.Model()[o.Name]))
			switch a := c.args.(type) {
			case record.Write:
				from, to := int64(a.Offset), int64(a.Offset)+int64(len(a.Data))
				if from <= at && to >= min(end, size) {
					how = fmt.Sprintf("command %d writes it whole", i+1)
				} else if from < end && to > at {
					how = fmt.Sprintf("command %d merges into it", i+1)
				}
			case record.Truncate:
				if int64(a.Size) <= at {
					how = fmt.Sprintf("command %d cuts it off", i+1)
				}
			}
		}
		// What the volume holds in the end decides whether a reader can meet the block.
		if name == "" {
			how += ", but the file is gone"
		} else if size := int64(len(s.Model()[name])); size <= at {
			how += fmt.Sprintf(", but the file ends before it (%d)", size)
		} else if raw, _ := os.ReadFile(filepath.Join(j.Dir, l.file)); bytes.Equal(blockOf(raw[:min(int64(len(raw)), size)], l.block), blockOf(s.Model()[name], l.block)) {
			how += ", but it is right up to the file's end"
		}
		out = append(out, how)
	}
	return out
}

// lyingRound is modelRun.round with the lying disk below every writer; a start has an
// honest one.
func lyingRound(t *testing.T, r Round, every int, slow time.Duration, rng *rand.Rand) (*Acks, map[string]*liar) {
	t.Helper()
	var mu sync.Mutex
	disks := map[string]*liar{}
	fromWriter, toRecorder := io.Pipe()
	fromRecorder, toWriter := io.Pipe()
	w := &writer{out: toRecorder, confirmed: map[string]int{}, armed: make(chan struct{}), running: make(chan struct{})}
	w.cond = sync.NewCond(&w.mu)
	w.disk = func(j Job, o *nfsdev.GateOptions) {
		mu.Lock()
		defer mu.Unlock()
		l := &liar{modelDisk: newModelDisk(j, slow), every: every, rng: rand.New(rand.NewPCG(j.Seed, 7)), claimed: map[string]int{}}
		if j.starts() {
			l.every = 0
		}
		disks[j.Name] = l
		l.under(o)
		honest := o.Data
		o.Data = func(s storage.Filesystem) storage.Filesystem { return lyingFS{honest(s).(modelFS), l} }
	}
	for _, j := range r.Jobs {
		go func() {
			if err := w.job(context.Background(), j); err != nil {
				w.say("E %s %s", j.Name, strings.ReplaceAll(err.Error(), "\n", "; "))
			}
		}()
	}
	go func() { _ = w.listen(fromRecorder) }()
	dir, times := t.TempDir(), DefaultTimes()
	times.Lead, times.Drain = time.Duration(rng.IntN(300))*time.Millisecond, 50*time.Millisecond
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		for {
			if _, err := os.Stat(filepath.Join(dir, CutRequest)); err == nil {
				break
			}
			time.Sleep(time.Millisecond)
			if t.Context().Err() != nil {
				return
			}
		}
		mu.Lock()
		defer mu.Unlock()
		w.mu.Lock()
		w.out = io.Discard
		w.mu.Unlock()
		for _, d := range disks {
			d.cut()
		}
		_ = os.WriteFile(filepath.Join(dir, CutDone), nil, 0o600)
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
		if _, err := disks[name].image(rng); err != nil {
			t.Fatal(err)
		}
	}
	return a, disks
}

// TestReviewADiskThatLeavesOutSyncs: a disk that lost what it had claimed to have synced
// must not pass, and an honest one must not fail. One round of each runs by
// default. HFS_REVIEW_EVERY=N leaves out one sync in N, HFS_REVIEW_ROUNDS and
// HFS_REVIEW_SEED make it longer; each loss is in the log.
func TestReviewADiskThatLeavesOutSyncs(t *testing.T) {
	t.Parallel()
	rounds, seed, everies := 1, 0, []int{0, 1}
	_, _ = fmt.Sscan(os.Getenv("HFS_REVIEW_ROUNDS"), &rounds)
	_, _ = fmt.Sscan(os.Getenv("HFS_REVIEW_SEED"), &seed)
	if n := 0; os.Getenv("HFS_REVIEW_EVERY") != "" {
		if _, err := fmt.Sscan(os.Getenv("HFS_REVIEW_EVERY"), &n); err != nil {
			t.Fatal(err)
		}
		everies = []int{n}
	}
	for _, every := range everies {
		t.Run(fmt.Sprintf("one in %d", every), func(t *testing.T) {
			run, root, logged := fmt.Sprintf("lying-%d-%d", every, seed), t.TempDir(), 0
			o, rng := Options{Trim: true}, rand.New(rand.NewPCG(uint64(seed), uint64(every)))
			var all []RoundEvidence
			type loss struct {
				job        Job
				lines      []string // the words with which the judge names the volume
				lost, seen int
				blocks     []lostBlock
				healed     []string
			}
			var losses []loss
			for n := 1; n <= rounds; n++ {
				full := PlanRound(run, root, n, logged, o)
				r := full
				r.Jobs = slices.DeleteFunc(slices.Clone(full.Jobs), func(j Job) bool { return j.Kind == KindFrames })
				if err := Init(t.Context(), r); err != nil {
					t.Fatal(err)
				}
				a, disks := lyingRound(t, r, every, time.Duration(seed%3)*3*time.Millisecond, rng)
				if len(a.Errors) > 0 || a.Ended != EndedByCut {
					t.Fatalf("round %d: %+v", n, a)
				}
				for _, j := range r.Jobs {
					l := disks[j.Name].lost(t)
					if len(l) == 0 {
						continue
					}
					through := uint64(math.MaxUint64)
					if kept := keptWorkspace(j.Dir); kept != "" {
						through, _ = checkpointed(filepath.Join(j.Dir, "workspaces", kept, "data", "index.db"))
					}
					lines := []string{fmt.Sprintf("round %d %s:", n, j.Name)}
					if j.Left {
						lines = []string{fmt.Sprintf("round %d start:", n+1), fmt.Sprintf("round %d left:", n)}
					}
					losses = append(losses, loss{j, lines, len(l), known(t, j, l, max(through, a.syncedTo(j.Name).frame)), l, healed(t, j, l, through)})
				}
				results, err := Verify(t.Context(), r, a)
				if err != nil {
					t.Fatal(err)
				}
				if n == rounds {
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
				}
				e := RoundEvidence{Round: full, Acks: a, Cut: madeUp(1, Options{})[0].Cut, Results: results}
				e.Cut.BootBefore, e.Cut.BootAfter = fmt.Sprint(run, n), fmt.Sprint(run, n+1)
				logged, all = a.Count["left"], append(all, e)
			}
			var bad []string
			verdict := ""
			for _, v := range JudgeCuts(all, o) {
				if v.Verdict == Fail {
					bad = append(bad, v.Why...)
				}
				if v.Name == "all" {
					verdict = v.Verdict
				}
			}
			failed := strings.Join(bad, "\n")
			for _, l := range losses {
				got := "NOT SEEN"
				if slices.ContainsFunc(l.lines, func(s string) bool { return strings.Contains(failed, s) }) {
					got = "FAIL"
				}
				kind := "reported"
				if l.seen == 0 {
					kind = "not reported"
				}
				how := "reused"
				for _, e := range all {
					for _, x := range e.Results {
						name := fmt.Sprintf("round %d %s:", e.Round.Number, x.Job)
						if !slices.Contains(l.lines, name) {
							continue
						}
						if x.Outcome != OutcomeOK {
							how = x.Outcome + ": " + x.Error
						} else if x.Fallback != "" {
							how = "rebuilt: " + x.Block.String()
						}
					}
				}
				if !l.job.Reuse {
					how = "no store kept"
				}
				t.Logf("LOSS %s | %s | %s | trim=%v | point=%s | lost %d, the judge could know %d %v | %s", got, kind, l.job.Name, l.job.Trim, l.job.Point, l.lost, l.seen, l.healed, how)
			}
			t.Logf("RUN one in %d: %s, %d volumes with a loss", every, verdict, len(losses))
			if every == 0 && (verdict == Fail || len(losses) > 0) {
				t.Errorf("an honest disk: %s, %d losses\n%s", verdict, len(losses), failed)
			}
			if every == 1 && verdict != Fail {
				t.Errorf("a disk that never syncs a payload file: %s", verdict)
			}
		})
	}
}
