package daemoncli

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/tornwitness"
)

// journal-repair-tail and the records that it stands on (the birth record, the note of the
// ends, the trace) behind a real power cut on a real file system (task cl5). The test is in
// two halves, so that a power cut fits between them:
//
//	HFS_CL5_CUT=work   three daemons on HFS_CL5_DIR start for the first time, write frames and
//	                   seals of many sizes, stop, start again and stop; then two journals are
//	                   torn by hand and repaired. Before and after each step a mark is written to
//	                   HFS_CL5_MARKS, a raw partition of the same disk: a mark that is there says
//	                   that what came before it was reported as done.
//	HFS_CL5_CUT=look   on what a cut left of that disk; HFS_CL5_MARKS has the marks up to the cut,
//	                   one in each line. It asks what must hold behind every honest power cut
//	                   (cl5Look), repairs, and starts the daemons again.
//	HFS_CL5_CUT=peek   the same without a repair and a start, for very many cuts.
//
// HFS_CL5_DATASET: each journal root becomes a dataset of its own below it, as in the lab.
// tools/lab/cl5_cuts.py does all of it in a FreeBSD VM, with the disk recorded, for as many
// cuts of one run as wanted. Without the variables both halves run once behind each other, so
// that the test stays true to the program.

// cl5Mark is one step of the work.
type cl5Mark struct {
	Do     string `json:"do"`
	Node   int    `json:"node"`
	Stream string `json:"stream,omitempty"`
	Seq    uint64 `json:"seq,omitempty"`
	Seal   bool   `json:"seal,omitempty"`
	SHA    string `json:"sha,omitempty"`  // of the frame, or of the half
	File   string `json:"file,omitempty"` // below the journal root: where a half lies
	Path   string `json:"path,omitempty"` // and where the repair puts it
}

// The steps. A cut between two marks is a cut within the step.
const (
	cl5Begin    = "begin"    // the empty roots and the configurations are durable
	cl5Starting = "starting" // all daemons
	cl5Started  = "started"
	cl5Writing  = "writing" // one frame
	cl5Written  = "written"
	cl5Stopping = "stopping"
	cl5Stopped  = "stopped"
	cl5Settled  = "settled" // the birth records are older than a transaction group (Z1)
	cl5Torn     = "torn"    // a half frame or seal, by hand
	cl5Fixing   = "fixing"  // journal-repair-tail --confirm
	cl5Fixed    = "fixed"
	cl5Noting   = "noting" // a whole frame that nobody synced, then the note of a clean stop, which names it (X2)
	cl5Noted    = "noted"
	cl5End      = "end"
)

// cl5Peek marks are looked at by a peek, the last ones.
const cl5Peek = 20

const cl5MarkMagic = "HFSCUT1 "

// cl5Marks writes marks in blocks of their own: a partition takes whole sectors only.
type cl5Marks struct {
	t    *testing.T
	f    *os.File
	made []cl5Mark
}

func (m *cl5Marks) mark(k cl5Mark) {
	m.t.Helper()
	m.made = append(m.made, k)
	if m.f == nil {
		return
	}
	raw, err := json.Marshal(k)
	cl5Must(m.t, err)
	block := make([]byte, 4096)
	if copy(block, cl5MarkMagic+string(raw)+"\n") == len(block) {
		m.t.Fatalf("a mark of %d bytes", len(raw))
	}
	_, err = m.f.Write(block)
	cl5Must(m.t, err)
}

// cl5CutOptions have the daemon's own limits: with smaller ones the command calls a cut seal too early.
func cl5CutOptions() serveOptions {
	opts := retentionServeOptions
	opts.journals = segment.OriginLimits{}
	return opts
}

func TestCl5CutDisk(t *testing.T) {
	dir := os.Getenv("HFS_CL5_DIR")
	switch os.Getenv("HFS_CL5_CUT") {
	case "work":
		f, err := os.OpenFile(os.Getenv("HFS_CL5_MARKS"), os.O_WRONLY, 0)
		cl5Must(t, err)
		cl5Work(t, dir, os.Getenv("HFS_CL5_DATASET"), 12, f)
		if t.Failed() {
			os.Exit(1)
		}
		os.Exit(0) // the cleanup would remove what the looks need
	case "look":
		cl5Look(t, dir, cl5ReadMarks(t, os.Getenv("HFS_CL5_MARKS")), false)
	case "peek":
		cl5Look(t, dir, cl5ReadMarks(t, os.Getenv("HFS_CL5_MARKS")), true)
	default:
		dir, err := os.MkdirTemp("", "cut-")
		cl5Must(t, err)
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
		cl5Look(t, dir, cl5Work(t, dir, "", 3, nil), false)
	}
}

func cl5ReadMarks(t *testing.T, name string) (marks []cl5Mark) {
	t.Helper()
	raw, err := os.ReadFile(name)
	cl5Must(t, err)
	for lines := bufio.NewScanner(bytes.NewReader(raw)); lines.Scan(); {
		var k cl5Mark
		cl5Must(t, json.Unmarshal(lines.Bytes(), &k))
		marks = append(marks, k)
	}
	return marks
}

// cl5Work is the first half. rounds is the number of frames that each daemon writes in a life.
func cl5Work(t *testing.T, dir, dataset string, rounds int, f *os.File) []cl5Mark {
	t.Helper()
	m := &cl5Marks{t: t, f: f}
	cl5Must(t, os.MkdirAll(filepath.Join(dir, "t"), 0o700))
	t.Setenv("TMPDIR", filepath.Join(dir, "t")) // short: the admin socket has 104 bytes for its path
	s := newCatchUpCluster(t)
	for n := range s.configs {
		cl5Must(t, os.RemoveAll(cl5Root(s, n)))
		if dataset != "" {
			zfs(t, "create", "-o", "mountpoint="+cl5Root(s, n), fmt.Sprintf("%s/j%d", dataset, n))
			cl5Must(t, os.Chmod(cl5Root(s, n), 0o700)) //nolint:gosec // a directory
		}
	}
	raw, err := json.Marshal(s.configs)
	cl5Must(t, err, os.WriteFile(filepath.Join(dir, "configs.json"), raw, 0o600))
	cl5Settle(dataset)
	m.mark(cl5Mark{Do: cl5Begin})

	opts := cl5CutOptions()
	for life := range 2 {
		m.mark(cl5Mark{Do: cl5Starting})
		if life == 0 {
			s.run(opts)
		} else {
			s.restart(opts)
		}
		m.mark(cl5Mark{Do: cl5Started})
		s.cl5Write(m, rounds)
		m.mark(cl5Mark{Do: cl5Stopping})
		s.stop()
		m.mark(cl5Mark{Do: cl5Stopped})
		if life == 0 {
			cl5Settle(dataset)
			m.mark(cl5Mark{Do: cl5Settled})
		}
	}
	s.cl5TearAndRepair(m, dataset)
	m.mark(cl5Mark{Do: cl5Starting})
	s.restart(opts)
	m.mark(cl5Mark{Do: cl5Started})
	s.cl5Write(m, 1)
	m.mark(cl5Mark{Do: cl5Stopping})
	s.stop()
	m.mark(cl5Mark{Do: cl5Stopped})
	for _, size := range cl5Sizes {
		s.cl5NoteUnsynced(m, size)
	}
	m.mark(cl5Mark{Do: cl5End})
	return m.made
}

// cl5Settle waits until what was written is in the pool itself and not only in its log.
func cl5Settle(dataset string) {
	syscall.Sync()
	if dataset != "" {
		time.Sleep(12 * time.Second) // two transaction groups
	}
}

// cl5Sizes are the bytes in the frames: within one block of the log, over some, and over
// some records of the file.
var cl5Sizes = []int{300, 5_000, 40_000, 140_000, 300_000, 900_000}

// cl5Write lets each daemon write frames into its own journal, while they send them to each other.
func (s *catchUpCluster) cl5Write(m *cl5Marks, rounds int) {
	s.t.Helper()
	for i := range rounds {
		for n := range s.serves {
			j, err := s.serves[n].roles.Journals.(*normalnode.SharedJournals).Journal(s.t.Context(), s.own(n))
			cl5Must(s.t, err)
			cl5Must(s.t, j.Exclusive(s.t.Context(), func() error { return s.cl5Append(m, n, j, cl5Sizes[(i+2*n)%len(cl5Sizes)]) }))
		}
	}
}

func (s *catchUpCluster) cl5Append(m *cl5Marks, n int, j *normalnode.SharedJournal, size int) error {
	raw := s.cl5Frame(n, j.Stream(), j.Next(), size)
	sum := sha256.Sum256(raw)
	k := cl5Mark{Do: cl5Writing, Node: n, Stream: tornwitness.StreamText(j.Stream()), Seq: j.Next(), SHA: hex.EncodeToString(sum[:])}
	m.mark(k)
	if _, err := j.Append(s.t.Context(), raw); err != nil {
		return err
	}
	k.Do = cl5Written
	m.mark(k)
	return nil
}

// cl5NoteUnsynced leaves a frame of daemon C as a stop between its write and its sync leaves it, and writes the note of
// that stop. From then on the note must name nothing that a power cut still takes (X2 of the ninth review).
func (s *catchUpCluster) cl5NoteUnsynced(m *cl5Marks, size int) {
	s.t.Helper()
	const node = 2
	own := s.own(node)
	n := s.lastFrame(node, own) + 1
	k := cl5Mark{Do: cl5Noting, Node: node, Stream: tornwitness.StreamText(own), Seq: n}
	m.mark(k)
	cl5Must(s.t, os.WriteFile(s.framePath(node, "origin-v3", own, n), s.cl5Frame(node, own, n, size), 0o600))
	cl5Must(s.t, noteEnds(s.configs[node].ControlDir))
	k.Do = cl5Noted
	m.mark(k)
}

// cl5Frame is frame n of daemon m's journal stream with size bytes of noise. A barrier is the one kind that takes any
// bytes and that no daemon acts on when it finds it in a journal. It names nothing at or past itself.
func (s *catchUpCluster) cl5Frame(m int, stream record.OriginStream, n uint64, size int) []byte {
	s.t.Helper()
	self, a := s.serves[m].node.Identity(), s.auth.Sequencer
	launch := record.Launch{Node: self.Node, Incarnation: self.Incarnation}
	r := record.NormalRecord{Stream: stream, Sequence: n, Operation: uuidN(byte(100 + n)), Creator: launch, Payload: record.OriginOpen{Segment: uuidN(70), MaximumBytes: 1024}}
	if n > 1 {
		to := a
		if a.Node == self.Node {
			to = s.auth.OwnerPartner
		}
		last := record.NormalRef{Stream: stream, Sequence: n - 1, Creator: launch, Kind: record.NormalBarrierKind, SHA256: record.Hash{1}}
		choice := record.NormalRef{Stream: s.stream(0, uuidN(71)), Sequence: 1, Creator: a, Kind: record.NormalSelectionKind, SHA256: record.Hash{2}}
		noise := make([]byte, 0, size+sha256.Size)
		for sum := sha256.Sum256([]byte{byte(m), byte(n), byte(size)}); len(noise) < size; sum = sha256.Sum256(sum[:]) {
			noise = append(noise, sum[:]...)
		}
		r.Payload = record.NormalBarrier{Authority: s.auth, Origin: stream, Recipient: to,
			Cuts:    []record.NormalCut{{Volume: stream.Volume, Selected: record.SelectedRef{Slot: record.OrderedSlot{Authority: record.Hash{3}, Sequencer: a, Serial: 1}, Certificate: choice}}},
			Sources: []record.SourceCoverage{{Stream: stream, Holder: launch, Through: n - 1, Last: last}}, Result: record.GrantResult{Data: noise}}
	}
	raw, err := record.EncodeNormal(r)
	cl5Must(s.t, err)
	return raw
}

// cl5TearAndRepair leaves half a frame behind A's last journal and half a seal at the end of an earlier one of B,
// each as a cut write would, and repairs both.
func (s *catchUpCluster) cl5TearAndRepair(m *cl5Marks, dataset string) {
	s.t.Helper()
	own, sealed := s.own(0), s.stream(1, uuidN(202))
	last := s.lastFrame(0, own)
	s.tear(0, own, last+1, s.cl5Frame(0, own, last+1, 140_000), 100_000)
	s.cl5HalfSeal(m, sealed)
	cl5Settle(dataset)
	var torn []cl5Mark
	for _, c := range []struct {
		node   int
		stream record.OriginStream
	}{{0, own}, {1, sealed}} {
		end := s.cl5CutEnd(c.node, c.stream)
		if end == nil {
			s.t.Fatalf("daemon %d: the end that was torn by hand is no cut end", c.node)
		}
		k := cl5Mark{Do: cl5Torn, Node: c.node, Stream: tornwitness.StreamText(c.stream), Seq: end.Sequence, Seal: end.Seal, SHA: hex.EncodeToString(end.SHA256[:]),
			File: segment.OriginDirectory(c.stream) + "/" + end.Name, Path: end.Path}
		m.mark(k)
		torn = append(torn, k)
	}
	for _, k := range torn {
		k.Do = cl5Fixing
		m.mark(k)
		if planned, said := s.cl5RepairEnd(k.Node, s.cl5CutEnd(k.Node, cl5StreamOf(s.t, k))); !planned {
			s.t.Fatalf("daemon %d, seal %v: %s", k.Node, k.Seal, said)
		}
		k.Do = cl5Fixed
		m.mark(k)
	}
}

// cl5HalfSeal fills one instance of B's journal stream, of 64 MiB as the daemon has them, and leaves half of its seal.
func (s *catchUpCluster) cl5HalfSeal(m *cl5Marks, stream record.OriginStream) {
	s.t.Helper()
	disk := s.disk(1)
	j, err := normalnode.NewSharedJournals(disk, segment.OriginLimits{}).Journal(s.t.Context(), stream)
	cl5Must(s.t, err)
	const behind, size = 76, 900_000 // frame 1 is small, 74 of these fit behind it
	for j.Next() < behind {
		cl5Must(s.t, s.cl5Append(m, 1, j, size))
	}
	// The seal is written just before the frame that does not fit. Without that frame, which nobody was told of,
	// half of the seal is what a cut within its write leaves.
	_, err = j.Append(s.t.Context(), s.cl5Frame(1, stream, behind, size))
	last := s.framePath(1, "origin-v3", stream, behind)
	cl5Must(s.t, err, os.Remove(last), os.Truncate(filepath.Join(filepath.Dir(last), fmt.Sprintf("x%020d.seal", 0)), 33), disk.Close())
}

func cl5StreamOf(t *testing.T, k cl5Mark) record.OriginStream {
	t.Helper()
	return must(tornwitness.ParseStream(k.Stream))
}

// cl5CutEnd is the cut end of a journal, nil without one. Every other damage ends the test: no honest cut leaves it.
func (s *catchUpCluster) cl5CutEnd(m int, stream record.OriginStream) *segment.OwnCutEnd {
	s.t.Helper()
	disk := s.disk(m)
	defer func() { _ = disk.Close() }()
	end, err := segment.FindOwnCutEnd(s.t.Context(), disk, stream, segment.OriginLimits{})
	if err != nil {
		s.t.Fatalf("daemon %d, journal %s: more than a cut end behind a power cut: %v", m, stream.Journal, err)
	}
	return end
}

// cl5Look is the second half. Behind every honest power cut:
//
//  1. every frame that was reported as written is whole on its origin, and what a repair had
//     reported as done is done; the bytes of a half are in their place or in the evidence, whole:
//     behind the cut, behind the repairs, and behind the next start and stop;
//  2. a journal ends in a whole frame or in the beginning of a frame or seal, and in nothing else;
//  3. no journal is shorter than the note of the last clean stop, and no disk gets the trace of a
//     loss, now or at the next start: nothing was lost. Behind a stop that was reported as clean
//     each daemon has that note, and it names what was reported as noted;
//  4. every cut end is repaired, and where there is none, one that is made by hand. Before
//     cl5Settled a birth record may be younger than ZFS's log and refuse (Z1), and a start that
//     was cut before it noted itself refuses for good; the refusal must say so, and nothing else
//     may refuse. That is the price in docs/spec/Checkpoints-W3-noted-disks.md;
//  5. the daemons start again and deliver what was reported as written (of the journal of 64 MiB
//     the first frames only).
//
// A daemon that lost its power leaves its admin socket. The next start removes it, but is refused while the lock of the journals does not
// show that the daemon is dead (docs/spec/Administration.md). The look tries such a start first: it must not cost the disk its word.
func cl5Look(t *testing.T, dir string, marks []cl5Mark, peek bool) {
	t.Helper()
	t.Setenv("TMPDIR", filepath.Join(dir, "t"))
	at := map[string]int{}
	for i, k := range marks {
		at[k.Do] = i + 1
	}
	if at[cl5Begin] == 0 {
		t.Log("LOOK before the beginning")
		return
	}
	s := &catchUpCluster{serveCluster: bareServeCluster(t, 3)}
	s.limit = 10 * time.Minute // an emulated VM is slow
	raw, err := os.ReadFile(filepath.Join(dir, "configs.json"))
	cl5Must(t, err, json.Unmarshal(raw, &s.configs))
	last := marks[len(marks)-1].Do

	if peek { // what is older was synced long ago, and a full look asks for it
		s.cl5Kept(marks[max(0, len(marks)-cl5Peek):])
	} else {
		s.cl5Kept(marks)
	}
	s.cl5NothingWasLost("behind the cut")
	if at[cl5Stopped] > at[cl5Starting] { // the stop was reported, and no start took its note away
		s.cl5Noted(marks)
	}
	cut := s.cl5AllCutEnds()
	if peek {
		t.Logf("LOOK last mark %q, cut ends %s, only a peek", last, cl5Ends(cut))
		return
	}
	if s.cl5StaleSockets() {
		s.cl5NothingWasLost("behind the refused start")
	}
	if len(cut) == 0 && at[cl5Written] != 0 {
		cut = s.cl5TearOne(marks)
	}
	refused := s.cl5RepairAll(cut, at[cl5Settled] != 0, at[cl5Starting] > at[cl5Started])
	s.cl5Kept(marks)
	s.cl5StartAgain(marks)
	s.cl5Kept(marks)
	t.Logf("LOOK last mark %q, cut ends %s, refused %q", last, cl5Ends(cut), refused)
}

// cl5StaleSockets starts each daemon that left its admin socket while its journals are locked, as beside a daemon that lives. That is refused,
// and the socket stays for the next start, which removes it by itself. It reports whether there was one.
func (s *catchUpCluster) cl5StaleSockets() (found bool) {
	s.t.Helper()
	for m, c := range s.configs {
		socket := filepath.Join(c.ControlDir, serveAdminSocket)
		if _, err := os.Lstat(socket); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		found = true
		loaded, err := loadConfig(s.t.Context(), configName(c))
		cl5Must(s.t, err)
		lock, err := lockJournalDir(filepath.Join(c.ControlDir, "normal-journal"), unix.LOCK_SH)
		cl5Must(s.t, err)
		if _, err := startReplicationServe(s.t.Context(), loaded, slog.New(slog.DiscardHandler), cl5CutOptions()); err == nil || !strings.Contains(err.Error(), "existing admin socket path preserved") {
			s.t.Fatalf("daemon %d: a start over the socket of a daemon that may live: %v", m, err)
		}
		_, err = os.Lstat(socket)
		cl5Must(s.t, err, lock.Close())
	}
	return found
}

// cl5Found is a cut end, and by whom.
type cl5Found struct {
	node   int
	end    *segment.OwnCutEnd
	byHand bool
}

func cl5Ends(found []cl5Found) string {
	out := []string{}
	for _, f := range found {
		out = append(out, fmt.Sprintf("{node %d seal %v bytes %d by hand %v}", f.node, f.end.Seal, f.end.Length, f.byHand))
	}
	return strings.Join(out, " ")
}

func cl5HasSum(name, want string) bool {
	raw, err := os.ReadFile(name)
	sum := sha256.Sum256(raw)
	return err == nil && hex.EncodeToString(sum[:]) == want
}

// cl5Kept asks for everything that was reported as done (1).
func (s *catchUpCluster) cl5Kept(marks []cl5Mark) {
	s.t.Helper()
	for _, k := range marks {
		switch k.Do {
		case cl5Written:
			if !cl5HasSum(s.framePath(k.Node, "origin-v3", cl5StreamOf(s.t, k), k.Seq), k.SHA) {
				s.t.Errorf("daemon %d: frame %d was reported as written and is not there whole", k.Node, k.Seq)
			}
		case cl5Torn, cl5Fixed:
			here := cl5HasSum(filepath.Join(cl5Root(s, k.Node), k.File), k.SHA)
			kept := cl5HasSum(filepath.Join(cl5Root(s, k.Node), k.Path), k.SHA)
			plans, _ := filepath.Glob(filepath.Join(cl5Root(s, k.Node), strings.TrimSuffix(k.Path, "partial")+"*.json"))
			if !here && !kept || kept && len(plans) == 0 {
				s.t.Errorf("daemon %d: the half before frame %d: in its place %v, in the evidence %v with %d plans", k.Node, k.Seq, here, kept, len(plans))
			}
			if k.Do == cl5Fixed && (here || !kept) {
				s.t.Errorf("daemon %d: the repair of frame %d was reported as done: in its place %v, in the evidence %v", k.Node, k.Seq, here, kept)
			}
		}
	}
}

// cl5NothingWasLost asks for the note of the ends and the trace (3).
func (s *catchUpCluster) cl5NothingWasLost(when string) {
	s.t.Helper()
	for m, c := range s.configs {
		if says, err := shorterThanNoted(c.ControlDir); says != "" || err != nil {
			s.t.Errorf("%s, daemon %d: the note of the ends: %q, %v", when, m, says, err)
		}
		if s.rcl6Trace(m) {
			s.t.Errorf("%s, daemon %d has the trace of a loss, and nothing was lost", when, m)
		}
	}
}

// cl5Noted asks behind a clean stop for each daemon's note, and that it names the last frame that was reported as noted.
func (s *catchUpCluster) cl5Noted(marks []cl5Mark) {
	s.t.Helper()
	for m, c := range s.configs {
		var note endsNote
		raw, err := os.ReadFile(filepath.Join(c.ControlDir, endsFile))
		if err == nil {
			err = json.Unmarshal(raw, &note)
		}
		if err != nil {
			s.t.Errorf("daemon %d reported a clean stop and has no note of the ends: %v", m, err)
			continue
		}
		for _, k := range marks {
			if k.Do == cl5Noted && k.Node == m && note.Ends[segment.OriginDirectory(cl5StreamOf(s.t, k))] < k.Seq {
				s.t.Errorf("daemon %d: frame %d was reported as noted, and the note has %v", m, k.Seq, note.Ends)
			}
		}
	}
}

func (s *catchUpCluster) cl5AllCutEnds() (found []cl5Found) {
	s.t.Helper()
	for m := range s.configs {
		disk := s.disk(m)
		streams, err := segment.OriginStreams(s.t.Context(), disk, uuidN(1), uuidN(7), must(fsapi.ParseUUID(s.configs[m].NodeID)))
		if errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
		cl5Must(s.t, err, disk.Close())
		for _, stream := range streams {
			if end := s.cl5CutEnd(m, stream); end != nil {
				found = append(found, cl5Found{node: m, end: end})
			}
		}
	}
	return found
}

// cl5TearOne makes a cut end where the power cut left none, behind the last frame that was reported.
func (s *catchUpCluster) cl5TearOne(marks []cl5Mark) []cl5Found {
	s.t.Helper()
	for _, k := range slices.Backward(marks) {
		if k.Do != cl5Written {
			continue
		}
		stream := cl5StreamOf(s.t, k)
		n := s.lastFrame(k.Node, stream) + 1
		s.tear(k.Node, stream, n, nextFrame(s.t, stream, n), 150)
		return []cl5Found{{k.Node, s.cl5CutEnd(k.Node, stream), true}}
	}
	return nil
}

// cl5RepairEnd is the whole repair of daemon m's cut end, by the commands: the question, a witness of each other
// node, the plan, and the plan confirmed. planned is false if it was refused, and said says why. cl5Repair does the
// same for a half frame alone.
func (s *catchUpCluster) cl5RepairEnd(m int, end *segment.OwnCutEnd) (planned bool, said string) {
	s.t.Helper()
	starts, err := (&stoppedJournal{c: s.configs[m]}).starts()
	cl5Must(s.t, err)
	args := []string{"--journal", end.Stream.Journal.String()}
	for other := range s.configs {
		if other == m {
			continue
		}
		out, err := s.command(other, "journal-witness", "--stream", tornwitness.StreamText(end.Stream), "--sequence", fmt.Sprint(end.Sequence),
			"--end", tornwitness.EndText(end.Length, end.SHA256), "--origin-starts", starts)
		if err != nil {
			s.t.Fatalf("daemon %d gives no witness: %v", other, err)
		}
		args = append(args, "--witness", s.file(out))
	}
	out, err := s.command(m, "journal-repair-tail", args...)
	if errors.Is(err, ErrJournalRefused) {
		return false, err.Error()
	}
	cl5Must(s.t, err)
	out, err = s.command(m, "journal-repair-tail", append(args, "--confirm", confirmPattern.FindStringSubmatch(out)[1])...)
	if err != nil {
		s.t.Fatalf("%v\n%s", err, out)
	}
	return true, out
}

// cl5RepairAll repairs every cut end (4) and returns why a disk refused, "" if none did.
func (s *catchUpCluster) cl5RepairAll(cut []cl5Found, settled, starting bool) (refused string) {
	s.t.Helper()
	for _, f := range cut {
		planned, said := s.cl5RepairEnd(f.node, f.end)
		switch {
		case planned:
			if end := s.cl5CutEnd(f.node, f.end.Stream); end != nil {
				s.t.Errorf("daemon %d: the journal ends in a half behind its repair", f.node)
			}
			if raw, err := os.ReadFile(filepath.Join(cl5Root(s, f.node), f.end.Path)); err != nil || !bytes.Equal(raw, f.end.Bytes) {
				s.t.Errorf("daemon %d: the evidence is not what was cut off: %d bytes, %v", f.node, len(raw), err)
			}
		case !settled && strings.Contains(said, "the power went in the first seconds after the record was made"):
			refused = "Z1"
		case starting && strings.Contains(said, "is not in the record"),
			starting && !settled && (strings.Contains(said, "the start that began it was cut off") || strings.Contains(said, tornwitness.NoBirth)):
			refused = "a start that did not note itself"
		default:
			s.t.Errorf("daemon %d: the cut end %+v is refused, and nothing was lost:\n%s", f.node, f.end.CutEnd, said)
		}
	}
	return refused
}

// cl5EnoughOfTheSealed frames of the journal of 64 MiB have to arrive after a cut, since an emulated VM needs minutes
// for the rest. Of every other journal all have to.
const cl5EnoughOfTheSealed = 3

// cl5Delivered waits until both other nodes have stream up to frame through. It is converged for one journal.
func (s *catchUpCluster) cl5Delivered(m int, stream record.OriginStream, through uint64) {
	s.t.Helper()
	s.await(fmt.Sprintf("frame %d of journal %s on both nodes", through, stream.Journal), func() bool {
		o, _ := s.serves[m].catchUp.DeliveryObservation()
		if o.Stopped != nil {
			s.t.Fatalf("daemon %d stopped delivering: %v", m, o.Stopped)
		}
		n := 0
		for _, l := range o.Lag {
			if l.Stream == stream && l.Through >= through {
				n++
			}
		}
		return n == 2
	})
}

// cl5StartAgain runs the daemons (5). They find no loss.
func (s *catchUpCluster) cl5StartAgain(marks []cl5Mark) {
	s.t.Helper()
	for _, c := range s.configs {
		if err := os.Remove(c.AllOriginAuthority); err != nil && !errors.Is(err, fs.ErrNotExist) {
			s.t.Fatal(err)
		}
	}
	s.run(cl5CutOptions())
	s.cl5NothingWasLost("in the next start")
	last := map[string]cl5Mark{}
	for _, k := range marks {
		if k.Do == cl5Written {
			last[k.Stream] = k
		}
	}
	for _, k := range last {
		stream, through := cl5StreamOf(s.t, k), k.Seq
		if stream == s.stream(1, uuidN(202)) {
			through = min(through, cl5EnoughOfTheSealed)
		}
		s.cl5Delivered(k.Node, stream, through)
	}
	s.stop()
	s.cl5NothingWasLost("behind the next stop")
}
