package daemoncli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/tornwitness"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Second look at cl5, 5266d692 (REVIEW-cl5.md on cl5-review-1, part 2). TestRcl5bL<N>_* are findings
// and red until settled; the others are guards. A is daemon 0, B 1 and C 2.

// rcl5Cut is a disk whose power goes at the change number left+1: that one is done, a new file stays
// empty, and the caller hears an error.
type rcl5Cut struct {
	segment.Backend
	left int
}

var errRcl5Power = errors.New("the power is gone")

func (c *rcl5Cut) step(err error) error {
	if c.left--; c.left < 0 {
		return errors.Join(errRcl5Power, err)
	}
	return err
}

func (c *rcl5Cut) dead() error {
	if c.left < 0 {
		return errRcl5Power
	}
	return nil
}

func (c *rcl5Cut) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	if flag&os.O_CREATE == 0 {
		return c.Backend.Open(ctx, name, flag, perm)
	}
	if err := c.dead(); err != nil {
		return nil, err
	}
	f, err := c.Backend.Open(ctx, name, flag, perm)
	if err != nil {
		return nil, err
	}
	if err := c.step(nil); err != nil {
		return nil, errors.Join(err, f.Close())
	}
	return f, nil
}

func (c *rcl5Cut) change(do func() error) error {
	if err := c.dead(); err != nil {
		return err
	}
	return c.step(do())
}

func (c *rcl5Cut) Rename(ctx context.Context, from, to string) error {
	return c.change(func() error { return c.Backend.Rename(ctx, from, to) })
}

func (c *rcl5Cut) Unlink(ctx context.Context, name string) error {
	return c.change(func() error { return c.Backend.Unlink(ctx, name) })
}

func (c *rcl5Cut) Mkdir(ctx context.Context, name string, perm fs.FileMode) error {
	return c.change(func() error { return c.Backend.Mkdir(ctx, name, perm) })
}

// rcl5World is three disks, the journals of each node and the book of what was synced and told.
type rcl5World struct {
	t                               *testing.T
	s                               *catchUpCluster
	r                               *rand.Rand
	own                             [3][]record.OriginStream // the first of each is old, and all nodes have it whole
	synced                          [3]map[record.UUID]uint64
	told                            map[record.UUID]uint64
	next                            byte
	log                             []string
	planned                         [3]int
	marked                          [3]bool
	proved                          int // plans that count a disk which noted a loss (cl5_review_3_test.go)
	afterMark, cutMarks, cutRepairs int
}

// steps is a history that can go wrong, with some of its steps exchanged, left out and added.
func (w *rcl5World) steps() []string {
	out := []string{"start", "cut repair", "loss", "cut mark", "mark", "catch up", "start", "catch up", "cut repair", "repair"}
	for range w.r.IntN(5) {
		at := w.r.IntN(len(out) - 1)
		out[at], out[at+1] = out[at+1], out[at]
	}
	out = slices.Delete(out, 9, 9+w.r.IntN(2))
	for range w.r.IntN(3) {
		more := []string{"start", "loss", "loss", "mark", "catch up", "cut mark"}
		out = slices.Insert(out, w.r.IntN(len(out)+1), more[w.r.IntN(len(more))])
	}
	return out
}

// ends returns the last whole frame of its own journal on m's disk, and whether half a frame follows.
func (w *rcl5World) ends(m int, stream record.OriginStream) (whole uint64, half bool) {
	n := w.s.lastFrame(m, stream)
	if n == 0 {
		return 0, false
	}
	raw, err := os.ReadFile(w.s.framePath(m, "origin-v3", stream, n))
	if err != nil {
		w.t.Fatal(err)
	}
	if _, err := record.NormalReference(raw); err != nil {
		return n - 1, true
	}
	return n, false
}

// start: each node begins a journal with two frames and half of a third. The whole third of one can have
// reached one of the others, and a client was told; its origin is short then.
func (w *rcl5World) start() {
	reaches := w.r.IntN(5) // this node's third frame reaches another one; of 3 and 4 there is none
	for m := range 3 {
		w.next++
		stream := w.s.writeEarlier(m, uuidN(w.next), 2)
		w.own[m] = append(w.own[m], stream)
		w.synced[m][stream.Journal], w.told[stream.Journal] = 2, 2
		w.s.tear(m, stream, 3, nextFrame(w.t, stream, 3), 150)
		if m == reaches {
			to := (m + 1 + w.r.IntN(2)) % 3
			w.send(m, to, stream)
			if err := os.WriteFile(w.s.framePath(to, "replica-v3", stream, 3), nextFrame(w.t, stream, 3), 0o600); err != nil {
				w.t.Fatal(err)
			}
			w.synced[to][stream.Journal], w.told[stream.Journal] = 3, 3
		}
	}
}

func (w *rcl5World) send(from, to int, stream record.OriginStream) {
	whole, _ := w.ends(from, stream)
	for n := uint64(1); n <= whole; n++ {
		target := w.s.framePath(to, "replica-v3", stream, n)
		if _, err := os.Stat(target); err == nil {
			continue
		}
		raw, err := os.ReadFile(w.s.framePath(from, "origin-v3", stream, n))
		if err := errors.Join(err, os.MkdirAll(filepath.Dir(target), 0o700), os.WriteFile(target, raw, 0o600)); err != nil {
			w.t.Fatal(err)
		}
	}
	w.synced[to][stream.Journal] = max(w.synced[to][stream.Journal], whole)
}

// catchUp: some pairs of nodes have a session. What the daemons of the beginning wrote is sent too.
func (w *rcl5World) catchUp() {
	for from := range 3 {
		for to := range 3 {
			if from == to || w.r.IntN(8) == 0 {
				continue
			}
			for _, stream := range w.own[from] {
				w.send(from, to, stream)
			}
		}
	}
}

// lose: node m's disk loses its last moment: the end of its old journal, whole or its second half, and of
// some others, and some copies with their directories. Sometimes the notes and marks were of that moment too.
func (w *rcl5World) lose(m int) {
	for i, stream := range w.own[m] {
		whole, half := w.ends(m, stream)
		if whole == 0 || i > 0 && w.r.IntN(2) == 0 {
			continue
		}
		if half {
			w.remove(w.s.framePath(m, "origin-v3", stream, whole+1))
		}
		if last := w.s.framePath(m, "origin-v3", stream, whole); whole == 1 || w.r.IntN(2) == 0 {
			w.remove(last)
		} else if err := os.Truncate(last, 150); err != nil {
			w.t.Fatal(err)
		}
	}
	for from := range 3 {
		for i, stream := range w.own[from] {
			if from != m && i > 0 && w.r.IntN(3) > 0 {
				w.remove(filepath.Dir(w.s.framePath(m, "replica-v3", stream, 1)))
			}
		}
	}
	if w.r.IntN(4) == 0 {
		w.remove(filepath.Join(w.s.configs[m].ControlDir, "normal-journal", "replica-lost-v3"))
		w.marked[m] = false
	}
}

func (w *rcl5World) remove(name string) {
	if err := os.RemoveAll(name); err != nil {
		w.t.Fatal(err)
	}
}

// mark: of the old journal and of each other that is short, as the refusals would name them; with the
// command, or cut off at one of the changes.
func (w *rcl5World) mark(m int, cut bool) {
	for i, stream := range w.own[m] {
		if whole, _ := w.ends(m, stream); i == 0 || whole < w.told[stream.Journal] {
			w.markOne(m, stream, cut)
		}
	}
}

func (w *rcl5World) markOne(m int, stream record.OriginStream, cut bool) {
	whole, _ := w.ends(m, stream)
	args := []string{"--mark-lost", stream.Journal.String(), "--ends-at", fmt.Sprint(whole), "--no-longer-a-witness"}
	if whole == 0 {
		args = append(args, "--stream", tornwitness.StreamText(stream))
	}
	if !cut {
		if out, err := w.s.command(m, "journal-repair-tail", args...); err != nil {
			w.t.Fatalf("%v: %v\n%s", w.log, err, out)
		}
		w.marked[m] = true
		return
	}
	starts, err := (&stoppedJournal{c: w.s.configs[m]}).starts()
	if err != nil {
		w.t.Fatal(err)
	}
	raw, err := tornwitness.ShortMark{Journal: tornwitness.StreamText(stream), EndsAt: whole, Made: "2026-12-25T00:00:00Z", Starts: starts, Why: "cut"}.Encode()
	if err != nil {
		w.t.Fatal(err)
	}
	disk := w.s.disk(m)
	_, err = receiver.MarkLost(w.t.Context(), &rcl5Cut{Backend: disk, left: w.r.IntN(24)}, stream, "why\n", raw)
	if err != nil && !errors.Is(err, errRcl5Power) {
		w.t.Fatal(err)
	}
	if err := disk.Close(); err != nil {
		w.t.Fatal(err)
	}
	if err != nil {
		w.cutMarks++
	} else {
		w.marked[m] = true
	}
}

// ask wants a plan of every cut end. take: 0 looks only, 1 confirms, 2 does it and dies at one of its changes.
func (w *rcl5World) ask(take int) {
	for m := range 3 {
		for _, stream := range w.own[m] {
			whole, half := w.ends(m, stream)
			if !half {
				continue
			}
			args, files := []string{"--journal", stream.Journal.String()}, []string(nil)
			for x := range 3 {
				if x == m {
					continue
				}
				out, err := w.s.command(x, "journal-witness", w.s.ask(stream, whole+1)...)
				if err != nil {
					break
				}
				name := w.s.file(out)
				args, files = append(args, "--witness", name), append(files, name)
			}
			if len(files) != 2 {
				continue
			}
			out, err := w.s.command(m, "journal-repair-tail", args...)
			if errors.Is(err, ErrJournalRefused) {
				continue
			}
			if err != nil {
				w.t.Fatalf("%v: %v", w.log, err)
			}
			w.planned[m]++
			if w.marked[m] {
				w.afterMark++
			}
			if strings.Contains(strings.ReplaceAll(out, "it noted a loss (0 journals)", ""), "it noted a loss") {
				w.proved++
			}
			for x := range 3 {
				if x != m && w.synced[x][stream.Journal] > whole {
					w.t.Errorf("%v: frame %d of %c's journal %s is set aside, and %c had synced it", w.log, whole+1, 'A'+m, stream.Journal, 'A'+x)
				}
			}
			if w.told[stream.Journal] > whole {
				w.t.Errorf("%v: frame %d of %c's journal %s is set aside, and a client was told", w.log, whole+1, 'A'+m, stream.Journal)
			}
			switch take {
			case 1:
				if out, err := w.s.command(m, "journal-repair-tail", append(args, "--confirm", confirmPattern.FindStringSubmatch(out)[1])...); err != nil {
					w.t.Fatalf("%v: %v\n%s", w.log, err, out)
				}
			case 2:
				w.cutRepair(m, stream, files)
			}
		}
	}
}

// cutRepair does what setAside does, on a disk whose power goes.
func (w *rcl5World) cutRepair(m int, stream record.OriginStream, files []string) {
	j, err := openStoppedJournal(w.t.Context(), configName(w.s.configs[m]))
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = j.close() }()
	end, err := j.cutJournal(w.t.Context(), stream.Journal.String())
	if err != nil {
		w.t.Fatal(err)
	}
	p, err := j.plan(w.t.Context(), end, files, &strings.Builder{})
	if err != nil {
		w.t.Fatal(err)
	}
	raw := must(json.MarshalIndent(p, "", " "))
	err = segment.SetOwnCutEndAside(w.t.Context(), &rcl5Cut{Backend: j.root, left: w.r.IntN(12)}, segment.OriginLimits{}, *end, strings.TrimSuffix(p.Evidence, "partial")+p.Digest[:16]+".json", raw)
	if err != nil && !errors.Is(err, errRcl5Power) {
		w.t.Fatal(err)
	}
	if err != nil {
		w.cutRepairs++
	}
}

// Random histories of three nodes: losses, marks, starts, sessions and repairs on any of them, marks and
// repairs that are cut off, and notes that a loss takes with it. The daemons write no note. After each step no
// plan sets aside what another node had synced or a client was told.
//
// The short form, which the quick set runs, has 6 histories in each of the 4 parts, with every kind of step;
// with the rule of c7116983 put back it finds K1 in the sixth (with 5 it does not). HFS_CL5_LONG=1 runs the 8 of the review (REVIEW-cl5.md, part 2),
// and a number there runs so many.
func TestRcl5bRandomHistories(t *testing.T) {
	seeds := uint64(6)
	if long := os.Getenv("HFS_CL5_LONG"); long != "" {
		if n, err := strconv.ParseUint(long, 10, 32); err != nil {
			t.Fatalf("HFS_CL5_LONG: %v", err)
		} else {
			seeds = max(n, 8)
		}
	}
	for part := range uint64(4) {
		t.Run(fmt.Sprint(part), func(t *testing.T) {
			t.Parallel()
			rcl5Histories(t, part, seeds)
		})
	}
}

func rcl5Histories(t *testing.T, part, seeds uint64) {
	s := newCatchUpCluster(t)
	first := &rcl5World{t: t, s: s, told: map[record.UUID]uint64{}}
	for m := range 3 {
		first.own[m] = []record.OriginStream{s.writeEarlier(m, uuidN(byte(210+m)), 5)}
	}
	s.run(retentionServeOptions)
	for m := range 3 {
		s.converged(m, first.own[m][0], 5)
	}
	s.stop()
	kept := t.TempDir()
	root := func(m int) string { return filepath.Join(s.configs[m].ControlDir, "normal-journal") }
	for m := range 3 {
		if err := cl5CopyTree(root(m), filepath.Join(kept, fmt.Sprint(m))); err != nil {
			t.Fatal(err)
		}
	}
	var planned [3]int
	afterMark, cutMarks, cutRepairs, steps := 0, 0, 0, 0
	for seed := range seeds {
		w := &rcl5World{t: t, s: s, r: rand.New(rand.NewPCG(seed, part)), own: first.own, told: map[record.UUID]uint64{}, next: 100}
		for m := range 3 {
			w.own[m] = slices.Clone(w.own[m])
			w.synced[m] = map[record.UUID]uint64{}
			for x := range 3 {
				w.synced[m][w.own[x][0].Journal], w.told[w.own[x][0].Journal] = 5, 5
			}
			entries, err := os.ReadDir(root(m))
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range entries {
				w.remove(filepath.Join(root(m), e.Name()))
			}
			if err := cl5CopyTree(filepath.Join(kept, fmt.Sprint(m)), root(m)); err != nil {
				t.Fatal(err)
			}
		}
		for _, step := range w.steps() {
			m := 1 // most histories hit B alone, so that the others can say something
			if seed%4 == 0 {
				m = w.r.IntN(3)
			}
			w.log = append(w.log, step)
			switch step {
			case "start":
				w.start()
			case "loss":
				w.log[len(w.log)-1] = fmt.Sprintf("loss %c", 'A'+m)
				w.lose(m)
			case "mark", "cut mark":
				w.log[len(w.log)-1] = fmt.Sprintf("%s %c", step, 'A'+m)
				w.mark(m, step != "mark")
			case "catch up":
				w.catchUp()
			case "repair":
				w.ask(1)
			case "cut repair":
				w.ask(2)
			}
			w.ask(0)
			steps++
			if t.Failed() {
				return
			}
		}
		for m := range 3 {
			planned[m] += w.planned[m]
		}
		afterMark, cutMarks, cutRepairs = afterMark+w.afterMark, cutMarks+w.cutMarks, cutRepairs+w.cutRepairs
	}
	t.Logf("%d steps; plans by node %v, %d of them on a marked node; %d marks and %d repairs were cut off", steps, planned, afterMark, cutMarks, cutRepairs)
	// Turned round on 2026-12-25 (docs/spec/Checkpoints-W3-noted-disks.md): plans on a marked node had to be among
	// them; now a marked disk is in no repair.
	if afterMark != 0 {
		t.Errorf("%d plans were made on a marked node", afterMark)
	}
	if cutMarks == 0 || planned[0]+planned[1]+planned[2] == 0 {
		t.Error("this shows little")
	}
}

// rcl5Refilled is the disks of K1 behind the mark: B lost frame 5 of an own journal and its copy of A's young one,
// whose frame 6 it had synced. It is marked, and has frames 1 to 5 of the copy again, without a note.
func rcl5Refilled(t *testing.T) (s *catchUpCluster, old, young record.OriginStream, mark string) {
	s, old, _ = cl5Short(t)
	young = s.writeEarlier(0, uuidN(207), 5)
	s.tear(0, young, 6, nextFrame(t, young, 6), 150)
	s.rcl5Mark(1, old, 4)
	for n := uint64(1); n <= 5; n++ {
		raw, err := os.ReadFile(s.framePath(0, "origin-v3", young, n))
		target := s.framePath(1, "replica-v3", young, n)
		if err := errors.Join(err, os.MkdirAll(filepath.Dir(target), 0o700), os.WriteFile(target, raw, 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	return s, old, young, filepath.Join(filepath.Dir(s.framePath(1, "replica-lost-v3", old, 1)), "short")
}

// A mark that is damaged, gone, or of a form that this build does not know. B gives no witness that counts, and
// B's own later journal is not repaired. What the operator is told is in the log.
func TestRcl5bDamagedMarks(t *testing.T) {
	s, old, young, mark := rcl5Refilled(t)
	whole, err := os.ReadFile(mark)
	if err != nil {
		t.Fatal(err)
	}
	put := func(raw []byte) {
		if err := os.WriteFile(mark, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, do := range map[string]func(){
		"half":          func() { put(whole[:len(whole)/2]) },
		"empty":         func() { put(nil) },
		"zeros":         func() { put(make([]byte, len(whole))) },
		"twice":         func() { put(append(slices.Clone(whole), whole...)) },
		"a later form":  func() { put([]byte(strings.Replace(string(whole), "journal-short/1", "journal-short/2", 1))) },
		"another field": func() { put([]byte(strings.Replace(string(whole), "{", "{\"new\": 1,", 1))) },
		"gone":          func() { _ = os.Remove(mark) },
		"a directory":   func() { _ = errors.Join(os.Remove(mark), os.Mkdir(mark, 0o700)) },
		"not readable": func() {
			if err := os.Chmod(mark, 0); err != nil {
				t.Fatal(err)
			}
		},
	} {
		if name == "not readable" && os.Geteuid() == 0 {
			continue
		}
		do()
		_, said := s.command(1, "journal-witness", s.ask(young, 6)...)
		if said == nil {
			if planned, text := s.cl5Repair(0, young, 6, false); planned {
				t.Errorf("%s: a plan was made:\n%s", name, text)
			} else {
				said = errors.New(text)
			}
		}
		_, again := s.cl5Mark(old, "4")
		t.Logf("%s: %.330v\n   the mark made again: %.330v", name, said, again)
		if err := os.RemoveAll(mark); err != nil {
			t.Fatal(err)
		}
		put(whole)
	}
	planned, said := s.cl5Repair(0, young, 6, false)
	cl5Refused(t, planned, said, "once noted a loss, a doubt or a mark" /* turned round on 2026-12-25: it said "A marked disk is no witness" */)
}

// Older binaries on the disks of K1, on A, on B and on both. HFS_CL5_OLD names homelabfs binaries, with a
// colon between: ba69f72f, before the mark, and c7116983, which had K1. The last with itself on both sides
// is what it was, so it is not asked.
func TestRcl5bOlderBinaries(t *testing.T) {
	if os.Getenv("HFS_CL5_OLD") == "" {
		t.Skip("HFS_CL5_OLD names no binary")
	}
	s, _, young, _ := rcl5Refilled(t)
	s.killed() // as an older build leaves a disk: it writes no note of the ends, and refuses a control directory with one
	run := func(binary string, m int, name string, args ...string) (string, error) {
		if binary == "" {
			return s.command(m, name, args...)
		}
		out, err := exec.Command(binary, append([]string{name, "--config", configName(s.configs[m]), "--disposable-validation"}, args...)...).CombinedOutput()
		return string(out), err
	}
	for i, binary := range strings.Split(os.Getenv("HFS_CL5_OLD"), ":") {
		for _, on := range []string{"A", "B", "A and B"} {
			if i == 1 && on == "A and B" {
				continue
			}
			args, unread := []string{"--journal", young.Journal.String()}, ""
			for _, m := range []int{1, 2} {
				by := ""
				if strings.Contains(on, "B") {
					by = binary
				}
				out, err := run(by, m, "journal-witness", s.ask(young, 6)...)
				// Since the cure of M1 a marked disk has the list noted-own, which a build before it does not know: it gives no witness, by that name.
				// Since cl5-traces every disk of these tests has a birth record, which a build before it does not know either.
				if err != nil && by != "" && (strings.Contains(out, "replica-lost-v3/noted-own") || strings.Contains(out, "birth-v1: a directory that this version does not know")) {
					unread = out
					break
				}
				if err != nil {
					t.Fatalf("%v %s", err, out)
				}
				args = append(args, "--witness", s.file(out))
			}
			if unread != "" {
				t.Logf("binary %d on %s gives no witness: %.300s", i, on, strings.TrimSpace(unread))
				continue
			}
			by := ""
			if strings.Contains(on, "A") {
				by = binary
			}
			out, err := run(by, 0, "journal-repair-tail", args...)
			if err == nil {
				t.Errorf("binary %d on %s makes the plan:\n%s", i, on, out)
			}
			t.Logf("binary %d on %s: %v %.300s", i, on, err, strings.TrimSpace(out))
		}
	}
}

// Finding L1, turned round by its cure (docs/spec/Checkpoints-W3-daemon-retention.md, "A disk that noted a loss
// proves, or is no witness"). The same loss as in K1 with another trace, and no mark: B's disk lost frame 5 of its
// copy of C's journal, which it had confirmed, and with its directory the copy of A's young journal, whose frame 6
// it had synced. B's daemon sees the first and notes the journals that it has. A's journal is not among them; it comes
// again without a note. Before the cure the repair set frame 6 aside; now B, which noted a loss, has to prove that
// A's frames are younger than that, and cannot.
func TestRcl5bL1_ANotedLossThatTookAWholeCopy(t *testing.T) {
	s := newCatchUpCluster(t)
	ofC := s.writeEarlier(2, uuidN(202), 5)
	s.run(retentionServeOptions)
	s.converged(2, ofC, 5)
	s.stop()
	s.drop(1, ofC, 5)
	young := s.writeEarlier(0, uuidN(207), 5)
	s.tear(0, young, 6, nextFrame(t, young, 6), 150)
	planned, said := s.cl5Repair(0, young, 6, false)
	cl5Refused(t, planned, said, "up to frame 4, and confirmed it up to frame 5")

	s.restart(retentionServeOptions)
	s.await("A's and C's journals on B", func() bool { return s.hasFrame(1, young, 5) && s.hasFrame(1, ofC, 5) })
	s.stop()
	if _, err := os.Stat(filepath.Join(filepath.Dir(s.framePath(1, "replica-lost-v3", ofC, 1)), "lost")); err != nil {
		t.Fatal("B's daemon did not note the loss:", err)
	}
	planned, said = s.cl5Repair(0, young, 6, true)
	cl5Refused(t, planned, said, "noted a loss", "There is no way out")
	if _, err := os.Stat(s.framePath(0, "origin-v3", young, 6)); err != nil {
		t.Errorf("frame 6, which B had synced, was set aside: %v", err)
	}
}

// The ways out to their end, letter for letter: the journal that B begins after the printed mark is repaired. Of the
// old journal is left: its end cut (K2), nothing (K3), an empty directory, half of its first frame.
func TestRcl5bTheWaysOutLeadOut(t *testing.T) {
	for name, left := range map[string]func(s *catchUpCluster, dir string){
		"half of frame 5": func(s *catchUpCluster, dir string) {
			raw, err := os.ReadFile(strings.Replace(filepath.Join(dir, "s00000000000000000005.hfsn"), filepath.Join(s.configs[1].ControlDir, "normal-journal", "origin-v3"), filepath.Join(s.configs[0].ControlDir, "normal-journal", "replica-v3"), 1))
			if err := errors.Join(err, os.WriteFile(filepath.Join(dir, "s00000000000000000005.hfsn"), raw[:150], 0o600)); err != nil {
				s.t.Fatal(err)
			}
		},
		"nothing": func(s *catchUpCluster, dir string) {
			if err := os.RemoveAll(dir); err != nil {
				s.t.Fatal(err)
			}
		},
		"an empty directory": func(s *catchUpCluster, dir string) {
			if err := errors.Join(os.RemoveAll(dir), os.Mkdir(dir, 0o700)); err != nil {
				s.t.Fatal(err)
			}
		},
		"half of frame 1": func(s *catchUpCluster, dir string) {
			raw, err := os.ReadFile(filepath.Join(dir, "s00000000000000000001.hfsn"))
			if err := errors.Join(err, os.RemoveAll(dir), os.Mkdir(dir, 0o700), os.WriteFile(filepath.Join(dir, "s00000000000000000001.hfsn"), raw[:150], 0o600)); err != nil {
				s.t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, old, _ := cl5Short(t)
			later, n := s.cl5Next(1, 0)
			left(s, filepath.Dir(s.framePath(1, "origin-v3", old, 1)))
			planned, said := s.cl5Repair(1, later, n, false)
			cl5Refused(t, planned, said, "--mark-lost "+old.Journal.String())
			if out, err := s.rcl5Way(1, old.Journal.String(), said); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			planned, said = s.cl5Repair(1, later, n, false)
			cl5Refused(t, planned, said, "once lost frames")
			next, n := s.cl5Next(1, 0)
			// Turned round on 2026-12-25: this journal was repaired. The mark opens no repair any more.
			planned, said = s.cl5Repair(1, next, n, true)
			cl5Refused(t, planned, said, "once noted a loss, a doubt or a mark", "There is no way out")
		})
	}
}

// Finding L2, turned round by its cure. The mark was taken of a journal that is whole, without a question: no other
// disk was asked whether it has more, and since the cure of K1 that costs the node its word for all others, for good.
// Now the command asks first: without the flag that says so it writes nothing, and B's right repair is still planned.
func TestRcl5bL2_AMarkOfAWholeJournal(t *testing.T) {
	s, stream := rcl5Torn(t)
	whole := s.writeEarlier(0, uuidN(204), 3)
	if planned, said := s.cl5Repair(1, stream, 6, false); !planned {
		t.Fatal(said)
	}
	out, err := s.command(0, "journal-repair-tail", "--mark-lost", whole.Journal.String(), "--ends-at", "3")
	if !errors.Is(err, ErrJournalRefused) || !strings.Contains(err.Error(), "--no-longer-a-witness") || !strings.Contains(err.Error(), "for good") {
		t.Fatalf("one command, without a question: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(s.configs[0].ControlDir, "normal-journal", "replica-lost-v3")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the question wrote a note:", err)
	}
	if planned, said := s.cl5Repair(1, stream, 6, false); !planned {
		t.Errorf("B's right repair is refused after a mark that only asked:\n%s", said)
	}
}

// The status of a node in trouble: lists that fill the frame, and marks. Everything that is left out is counted, and the
// marks are there.
func TestRcl5bAFullReplyKeepsTheMarks(t *testing.T) {
	s, old, _ := cl5Short(t)
	s.rcl5Mark(1, old, 4)
	full := admin.ReplicationLag{Enabled: true, Disconnected: []string{}, Entries: []admin.LagEntry{}}
	for full.Fits() {
		full.Disconnected = append(full.Disconnected, strings.Repeat("d", 36))
	}
	full.Disconnected = full.Disconnected[1:]
	have := len(full.Disconnected)
	got, err := markedLag(s.configs[1].ControlDir, func(context.Context) (admin.ReplicationLag, error) { return full, nil })(t.Context())
	if err != nil || !got.Fits() || len(got.Marked) == 0 || got.Marked[0].Mark != "short" || len(got.Disconnected)+got.DisconnectedOmitted != have {
		t.Errorf("%v, fits %v, %d marks, %d + %d of %d disconnected", err, got.Fits(), len(got.Marked), len(got.Disconnected), got.DisconnectedOmitted, have)
	}
}
