package daemoncli

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/tornwitness"
)

// REVIEW-cl5.md, K1: all orders of a loss on B, a mark on B, a start of the daemons, catching
// up, a second mark and a repair on each node. The disks are real and the commands are the real
// ones; the daemons are played by the test, which writes down what each node had synced of each
// journal and what a client was told. It plays a daemon that writes no note of its own, so the
// rule gets less help than it has. After every step of every order: no repair plans to set
// aside a frame that another node had synced or that a client was told.

// cl5Orders is the three disks and the book of what was synced and told.
type cl5Orders struct {
	s        *catchUpCluster
	old, new [3]record.OriginStream
	started  bool
	reached  bool                      // A's third frame reaches B before the power goes
	l1       bool                      // the losses and starts of TestCl5L1AllOrders
	pending  bool                      // B's disk shows a loss that no daemon noted yet
	synced   [3]map[record.UUID]uint64 // by node and journal: the highest frame it ever had synced
	told     map[record.UUID]uint64    // by journal: the highest frame a client was told
	half     map[record.UUID]bool      // by journal: its origin's disk has half a frame behind the whole ones
	planned  map[string]int            // by journal's node: the repairs that were planned
	refused  int
	seen     map[[sha256.Size]byte]bool // the states from which every order of the steps left was walked
	walked   int
}

var cl5Time = regexp.MustCompile(`\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ`)

// state is a hash of the three disks, but for the times in the notes, of the book and of the steps left.
// What the commands say depends on nothing else, so two orders that come to the same state go on alike.
func (o *cl5Orders) state(left []string) (sum [sha256.Size]byte) {
	h := sha256.New()
	for m := range 3 {
		err := filepath.WalkDir(o.root(m), func(name string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			raw, err := os.ReadFile(name)
			h.Write(fmt.Appendf(nil, "%d %s %d\n%s\n", m, strings.TrimPrefix(name, o.root(m)), len(raw), cl5Time.ReplaceAll(raw, nil)))
			return err
		})
		if err != nil {
			o.s.t.Fatal(err)
		}
	}
	steps := slices.Sorted(slices.Values(left))
	h.Write(fmt.Append(nil, o.started, o.reached, o.pending, o.synced, o.told, o.half, steps))
	return [sha256.Size]byte(h.Sum(nil))
}

// cl5Count counts the orders of steps, of which two can be the same.
func cl5Count(steps []string) int {
	n, same := 1, 1
	for i := range steps {
		n *= i + 1
		same *= 1 + len(steps[:i]) - len(slices.DeleteFunc(slices.Clone(steps[:i]), func(s string) bool { return s == steps[i] }))
	}
	return n / same
}

// whole is the last whole frame of its own journal stream on daemon m's disk.
func (o *cl5Orders) whole(m int, stream record.OriginStream) uint64 {
	n := o.s.lastFrame(m, stream)
	if o.half[stream.Journal] {
		n--
	}
	return n
}

func (o *cl5Orders) root(m int) string {
	return filepath.Join(o.s.configs[m].ControlDir, "normal-journal")
}

// copyFrames gives daemon to the whole frames from..through of stream, as its origin from has them.
func (o *cl5Orders) copyFrames(from, to int, stream record.OriginStream, through uint64) {
	o.s.t.Helper()
	if err := os.MkdirAll(filepath.Dir(o.s.framePath(to, "replica-v3", stream, 1)), 0o700); err != nil {
		o.s.t.Fatal(err)
	}
	for n := uint64(1); n <= through; n++ {
		raw, err := os.ReadFile(o.s.framePath(from, "origin-v3", stream, n))
		if err != nil {
			o.s.t.Fatal(err)
		}
		if err := os.WriteFile(o.s.framePath(to, "replica-v3", stream, n), raw, 0o600); err != nil {
			o.s.t.Fatal(err)
		}
	}
	o.synced[to][stream.Journal] = max(o.synced[to][stream.Journal], through)
}

// start: every node begins a journal, syncs two frames and tells its client. Each writes a third
// frame, and the power goes while it is half on the origin's disk. If o.reached, A's third frame
// had reached B, which synced it, and A's memory had told the client (the review's K1: A's disk
// did not keep what it had sent). The others' reached nobody.
func (o *cl5Orders) start() {
	for _, m := range []int{1, 0, 2} {
		if o.l1 && m != 1 {
			o.new[m] = o.writeNaming(m, uuidN(byte(220+m)), o.new[1])
		} else {
			o.new[m] = o.s.writeEarlier(m, uuidN(byte(220+m)), 2)
		}
		j := o.new[m].Journal
		o.synced[m][j], o.told[j] = 2, 2
		o.s.tear(m, o.new[m], 3, nextFrame(o.s.t, o.new[m], 3), 150)
		o.half[j] = true
	}
	if o.reached {
		o.copyFrames(0, 1, o.new[0], 2)
		if err := os.WriteFile(o.s.framePath(1, "replica-v3", o.new[0], 3), nextFrame(o.s.t, o.new[0], 3), 0o600); err != nil {
			o.s.t.Fatal(err)
		}
		o.synced[1][o.new[0].Journal], o.told[o.new[0].Journal] = 3, 3
	}
	o.started = true
}

func (o *cl5Orders) journals(m int) []record.OriginStream {
	if o.started {
		return []record.OriginStream{o.old[m], o.new[m]}
	}
	return []record.OriginStream{o.old[m]}
}

// writeNaming begins a journal of daemon m with two frames, of which the second says that m has
// the first frame of names, B's journal of the same start; and m does have it.
func (o *cl5Orders) writeNaming(m int, journal record.UUID, names record.OriginStream) record.OriginStream {
	o.s.t.Helper()
	o.copyFrames(1, m, names, 1)
	disk := o.s.disk(m)
	defer func() { _ = disk.Close() }()
	stream := o.s.stream(m, journal)
	j, err := normalnode.NewSharedJournals(disk, retentionServeOptions.journals).Journal(o.s.t.Context(), stream)
	if err != nil {
		o.s.t.Fatal(err)
	}
	if err := appendFrame(o.s.t.Context(), j, uuidN(99)); err != nil {
		o.s.t.Fatal(err)
	}
	raw, err := record.EncodeNormal(record.NormalRecord{Stream: stream, Sequence: 2, Operation: uuidN(102), Creator: record.Launch{Node: stream.Origin, Incarnation: uuidN(99)},
		Payload: record.NormalFrontier{Stream: names, Received: 1, Durable: 1}})
	if err != nil {
		o.s.t.Fatal(err)
	}
	if _, err := j.Append(o.s.t.Context(), raw); err != nil {
		o.s.t.Fatal(err)
	}
	return stream
}

// note: B's daemon sees a loss that its disk shows and notes every journal that the disk has, own
// and copy, with the daemon's own code, which ends with the list of the noted own journals.
// Without such a loss it notes nothing.
func (o *cl5Orders) note() {
	if !o.pending {
		return
	}
	if !o.s.rcl5Note(1, o.old[1], -1) {
		o.s.t.Fatal("the notes are not whole")
	}
	o.pending = false
}

// catchUp: every node gets the whole frames of every journal that its origin's disk has, also
// of the journals that the daemons of the beginning wrote. Half a frame is not sent.
func (o *cl5Orders) catchUp() {
	o.note()
	for m := range 3 {
		frames, err := filepath.Glob(filepath.Join(o.root(m), "origin-v3", "*", "*", "*", "*", "*", "*", "*", "s*.hfsn"))
		if err != nil {
			o.s.t.Fatal(err)
		}
		for _, stream := range o.journals(m) {
			if o.half[stream.Journal] {
				half := o.s.framePath(m, "origin-v3", stream, o.whole(m, stream)+1)
				frames = slices.DeleteFunc(frames, func(name string) bool { return name == half })
			}
			for to := range 3 {
				if to != m {
					o.synced[to][stream.Journal] = max(o.synced[to][stream.Journal], o.whole(m, stream))
				}
			}
		}
		for _, name := range frames {
			rel, err := filepath.Rel(filepath.Join(o.root(m), "origin-v3"), name)
			if err != nil {
				o.s.t.Fatal(err)
			}
			raw, err := os.ReadFile(name)
			if err != nil {
				o.s.t.Fatal(err)
			}
			for to := range 3 {
				target := filepath.Join(o.root(to), "replica-v3", rel)
				if _, err := os.Stat(target); to == m || err == nil {
					continue
				}
				if err := errors.Join(os.MkdirAll(filepath.Dir(target), 0o700), os.WriteFile(target, raw, 0o600)); err != nil {
					o.s.t.Fatal(err)
				}
			}
		}
	}
}

// lose: B's disk loses its last moment. Of each own journal the half frame and the last whole
// one are gone, and every copy with its directory. The notes and the marks stay.
func (o *cl5Orders) lose() {
	if o.l1 { // the loss of L1: every copy with its directory, and nothing of B's own journals
		if err := os.RemoveAll(filepath.Join(o.root(1), "replica-v3")); err != nil {
			o.s.t.Fatal(err)
		}
		o.pending = true
		return
	}
	for _, stream := range o.journals(1) {
		last := o.whole(1, stream)
		o.half[stream.Journal] = false
		for _, n := range []uint64{last + 1, last} {
			if err := os.Remove(o.s.framePath(1, "origin-v3", stream, n)); err != nil && !errors.Is(err, os.ErrNotExist) {
				o.s.t.Fatal(err)
			}
		}
	}
	if err := os.RemoveAll(filepath.Join(o.root(1), "replica-v3")); err != nil {
		o.s.t.Fatal(err)
	}
}

// mark: the operator marks B's old journal where it ends now, as a refusal would print it.
// That it is refused is no fault.
func (o *cl5Orders) mark() {
	last := o.whole(1, o.old[1])
	_, err := o.s.command(1, "journal-repair-tail", "--mark-lost", o.old[1].Journal.String(), "--ends-at", fmt.Sprint(last), "--no-longer-a-witness")
	if err != nil && !errors.Is(err, ErrJournalRefused) {
		o.s.t.Fatal(err)
	}
}

// repair asks for a plan for every journal that ends in half a frame, on its node, with a
// witness of each other node, and takes the plan if confirm. A plan for a frame that another
// node had synced, or that a client was told, is the fault that this test is for.
func (o *cl5Orders) repair(order string, confirm bool) {
	for m := range 3 {
		for _, stream := range o.journals(m) {
			n := o.whole(m, stream) + 1
			if !o.half[stream.Journal] {
				continue
			}
			args, ok := o.witnesses(m, stream, n)
			out, err := "", error(nil)
			if ok {
				out, err = o.s.command(m, "journal-repair-tail", args...)
			}
			if !ok || errors.Is(err, ErrJournalRefused) {
				o.refused++
				continue
			}
			if err != nil {
				o.s.t.Fatalf("%s: %v", order, err)
			}
			o.planned[string(rune('A'+m))]++
			for x := range 3 {
				if x != m && o.synced[x][stream.Journal] >= n {
					o.s.t.Errorf("%s: frame %d of %c's journal is set aside, and %c had synced it", order, n, 'A'+m, 'A'+x)
				}
			}
			if o.told[stream.Journal] >= n {
				o.s.t.Errorf("%s: frame %d of %c's journal is set aside, and a client was told of it", order, n, 'A'+m)
			}
			if !confirm {
				continue
			}
			if out, err := o.s.command(m, "journal-repair-tail", append(args, "--confirm", confirmPattern.FindStringSubmatch(out)[1])...); err != nil {
				o.s.t.Fatalf("%s: %v\n%s", order, err, out)
			}
			o.half[stream.Journal] = false
		}
	}
}

// witnesses are the flags of the repair on daemon m; false if a node gives no witness.
func (o *cl5Orders) witnesses(m int, stream record.OriginStream, n uint64) ([]string, bool) {
	args := []string{"--journal", stream.Journal.String()}
	for x := range 3 {
		if x == m {
			continue
		}
		out, err := o.s.command(x, "journal-witness", o.s.ask(stream, n)...)
		if err != nil {
			return nil, false
		}
		args = append(args, "--witness", o.s.file(out))
	}
	return args, true
}

// keep copies the three disks and the book, and returns what puts them back.
func (o *cl5Orders) keep(dir string) (back func()) {
	for m := range 3 {
		if err := cl5CopyTree(o.root(m), filepath.Join(dir, fmt.Sprint(m))); err != nil {
			o.s.t.Fatal(err)
		}
	}
	started, pending, told, half, synced := o.started, o.pending, cloneBook(o.told), cloneBook(o.half), [3]map[record.UUID]uint64{}
	for m := range 3 {
		synced[m] = cloneBook(o.synced[m])
	}
	return func() {
		for m := range 3 {
			entries, err := os.ReadDir(o.root(m))
			if err != nil {
				o.s.t.Fatal(err)
			}
			for _, e := range entries {
				if err := os.RemoveAll(filepath.Join(o.root(m), e.Name())); err != nil {
					o.s.t.Fatal(err)
				}
			}
			if err := cl5CopyTree(filepath.Join(dir, fmt.Sprint(m)), o.root(m)); err != nil {
				o.s.t.Fatal(err)
			}
			o.synced[m] = cloneBook(synced[m])
		}
		o.started, o.pending, o.told, o.half = started, pending, cloneBook(told), cloneBook(half)
	}
}

// cl5CopyTree copies the regular files and directories below from to to, with their modes and
// times: a journal checks the mode of its files, and the status reads the time of a note.
//
// The tests use it to set a journal root back to an earlier state of the same disk. A copy of
// a birth record is worth nothing, by the number of its file (birth.go), so the record in to
// is written again for the file that it now is: cl5SameDisk.
func cl5CopyTree(from, to string) error {
	return errors.Join(cl5CopyFiles(from, to), cl5SameDisk(to))
}

// cl5SameDisk makes the copied birth record in root one of this file, as if the tree had
// never been copied.
func cl5SameDisk(root string) error {
	name := filepath.Join(root, tornwitness.BirthTree, tornwitness.BirthFile)
	raw, err := os.ReadFile(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	var b struct{ Cluster, Node string }
	if err == nil {
		err = json.Unmarshal(raw, &b)
	}
	info, statErr := os.Stat(name)
	cluster, errC := fsapi.ParseUUID(b.Cluster)
	node, errN := fsapi.ParseUUID(b.Node)
	if err = errors.Join(err, statErr, errC, errN); err != nil {
		return err
	}
	raw, err = tornwitness.EncodeBirth(cluster, node, info.Sys().(*syscall.Stat_t).Ino)
	if err != nil {
		return err
	}
	if err := os.WriteFile(name, raw, 0o600); err != nil {
		return err
	}
	old, err := filepath.Glob(filepath.Join(filepath.Dir(name), tornwitness.BirthSince+"*"))
	for _, since := range old { // and the time of the new file, as the first start notes it
		err = errors.Join(err, os.Remove(since))
	}
	return errors.Join(err, noteSince(filepath.Dir(name)))
}

func cl5CopyFiles(from, to string) error {
	return filepath.WalkDir(from, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, name)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		target := filepath.Join(to, rel)
		switch {
		case d.IsDir():
			if err := os.MkdirAll(target, 0o700); err != nil {
				return err
			}
		case info.Mode().IsRegular():
			raw, err := os.ReadFile(name)
			if err != nil {
				return err
			}
			if err := os.WriteFile(target, raw, 0o600); err != nil {
				return err
			}
		default:
			return fmt.Errorf("%s is no file or directory", name)
		}
		if err := os.Chmod(target, info.Mode().Perm()); err != nil {
			return err
		}
		return os.Chtimes(target, info.ModTime(), info.ModTime())
	})
}

func cloneBook[V any](in map[record.UUID]V) map[record.UUID]V {
	out := make(map[record.UUID]V, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// walk takes each step that is left as the next one, and goes on from there.
func (o *cl5Orders) walk(done []string, left []string, orders *int) {
	if len(left) == 0 {
		*orders++
		return
	}
	dir := o.s.t.TempDir()
	back := o.keep(dir)
	for at, step := range left {
		if slices.Contains(left[:at], step) {
			continue // the two marks are one step taken twice
		}
		back()
		order := strings.Join(append(slices.Clone(done), step), ", ")
		switch step {
		case "loss":
			o.lose()
		case "mark":
			o.mark()
		case "note":
			o.note()
		case "start":
			o.start()
		case "catch up":
			o.catchUp()
		case "repair":
			o.repair(order, true)
		}
		if step != "repair" { // what a repair left was refused just now
			o.repair(order+", and then asked", false)
		}
		if o.s.t.Failed() {
			return // one order is enough to read
		}
		rest := slices.Delete(slices.Clone(left), at, at+1)
		if key := o.state(rest); o.seen[key] {
			*orders += cl5Count(rest)
			continue
		} else {
			o.seen[key] = true
		}
		o.walked++
		o.walk(append(slices.Clone(done), step), rest, orders)
	}
	// No sibling can restore this snapshot now. Keep only the snapshots
	// of the active recursion instead of thousands until test cleanup.
	if !o.s.t.Failed() {
		if err := os.RemoveAll(dir); err != nil {
			o.s.t.Fatal(err)
		}
	}
}

// cl5Base is three stopped nodes that each have all of an old journal of each.
func cl5Base(t *testing.T) *cl5Orders {
	o := &cl5Orders{s: newCatchUpCluster(t), told: map[record.UUID]uint64{}, half: map[record.UUID]bool{}}
	for m := range 3 {
		o.old[m] = o.s.writeEarlier(m, uuidN(byte(210+m)), 5)
		o.synced[m] = map[record.UUID]uint64{}
	}
	o.s.run(retentionServeOptions)
	for m := range 3 {
		o.s.converged(m, o.old[m], 5)
		for x := range 3 {
			o.synced[x][o.old[m].Journal] = 5
		}
		o.told[o.old[m].Journal] = 5
	}
	o.s.stop()
	return o
}

// cl5AllOrders walks every order of steps twice, with A's third frame on B and without. The two
// walks have a cluster each and run beside each other and beside the other tests that say so
// (REVIEW-cl5.md, part 3: the same orders in less time).
func cl5AllOrders(t *testing.T, l1 bool, steps []string, orders int) {
	t.Parallel()
	for _, reached := range []bool{true, false} {
		t.Run(fmt.Sprintf("A's frame reached B: %v", reached), func(t *testing.T) {
			t.Parallel()
			o := cl5Base(t)
			o.l1, o.reached, o.planned, o.seen = l1, reached, map[string]int{}, map[[sha256.Size]byte]bool{}
			walked := 0
			o.walk(nil, steps, &walked)
			t.Logf("%d orders over %d different states; repairs planned by node %v, refused %d", walked, o.walked, o.planned, o.refused)
			// Without the frame at B there are honest repairs, of each node; with it there is none of A's journal.
			if honest := o.planned["A"] > 0 && o.planned["B"] > 0 && o.planned["C"] > 0; !t.Failed() && (walked != orders || o.refused == 0 || honest == reached || reached && o.planned["A"] > 0) {
				t.Errorf("the test shows too little or too much: %d orders, planned %v, refused %d", walked, o.planned, o.refused)
			}
		})
	}
}

func TestCl5K1AllOrders(t *testing.T) {
	cl5AllOrders(t, false, []string{"loss", "mark", "start", "catch up", "mark", "repair"}, 360)
}

// REVIEW-cl5.md, L1 (docs/spec/Checkpoints-W3-daemon-retention.md, "A disk that noted a loss proves, or
// is no witness"): all orders of a loss on B, the note of B's daemon, the copies made again, a
// start, a second loss and a repair on each node. The loss takes every copy on B with its directory and
// nothing of B's own journals, so that the frames that come back take its trace away; B's daemon
// notes the journals that it still has. In the start A and C each write a frame that names B's
// new journal, which is the proof that a noted disk needs. After every step of every order: no
// repair plans to set aside a frame that another node had synced or that a client was told.
func TestCl5L1AllOrders(t *testing.T) {
	cl5AllOrders(t, true, []string{"loss", "note", "catch up", "start", "loss", "repair"}, 360)
}
