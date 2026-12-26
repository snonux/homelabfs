package daemoncli

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/tornwitness"
	"git.buetow.org/homelabfs/internal/vfs"
)

func (s *catchUpCluster) framePath(m int, tree string, stream record.OriginStream, n uint64) string {
	name := tree + strings.TrimPrefix(segment.OriginDirectory(stream), "origin-v3")
	return filepath.Join(s.configs[m].ControlDir, "normal-journal", name, fmt.Sprintf("s%020d.hfsn", n))
}

// lastFrame is the highest frame of stream on its origin's disk.
func (s *catchUpCluster) lastFrame(m int, stream record.OriginStream) (n uint64) {
	for {
		if _, err := os.Stat(s.framePath(m, "origin-v3", stream, n+1)); err != nil {
			return n
		}
		n++
	}
}

// tear leaves the first size bytes of raw as frame n of daemon m's stream.
func (s *catchUpCluster) tear(m int, stream record.OriginStream, n uint64, raw []byte, size int) {
	s.t.Helper()
	if err := os.WriteFile(s.framePath(m, "origin-v3", stream, n), raw[:size], 0o600); err != nil {
		s.t.Fatal(err)
	}
}

// nextFrame is what a daemon would write behind frame n-1.
func nextFrame(t *testing.T, stream record.OriginStream, n uint64) []byte {
	t.Helper()
	raw, err := record.EncodeNormal(record.NormalRecord{Stream: stream, Sequence: n, Operation: uuidN(123), Creator: record.Launch{Node: stream.Origin, Incarnation: uuidN(99)},
		Payload: record.OriginSeal{Segment: uuidN(70), First: n - 1, Last: n - 1, Bytes: 1, SHA256: record.Hash{1}}})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func (s *catchUpCluster) command(m int, name string, args ...string) (string, error) {
	var out bytes.Buffer
	err := Run(s.t.Context(), append([]string{name, "--config", configName(s.configs[m]), "--disposable-validation"}, args...), &out, io.Discard)
	return out.String(), err
}

// ask returns the flags of journal-witness that journal-repair-tail prints for frame n of
// stream, as its origin's disk is now.
func (s *catchUpCluster) ask(stream record.OriginStream, n uint64) []string {
	s.t.Helper()
	m := slices.IndexFunc(s.configs[:], func(c Config) bool { return c.NodeID == stream.Origin.String() })
	raw, err := os.ReadFile(s.framePath(m, "origin-v3", stream, n))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		s.t.Fatal(err)
	}
	starts, err := (&stoppedJournal{c: s.configs[m]}).starts()
	if err != nil {
		s.t.Fatal(err)
	}
	return []string{"--stream", tornwitness.StreamText(stream), "--sequence", fmt.Sprint(n), "--end", tornwitness.EndText(uint64(len(raw)), sha256.Sum256(raw)), "--origin-starts", starts}
}

// witness runs journal-witness on daemon m's disk and returns the file.
func (s *catchUpCluster) witness(m int, stream record.OriginStream, n uint64) (string, tornwitness.Witness) {
	s.t.Helper()
	out, err := s.command(m, "journal-witness", s.ask(stream, n)...)
	if err != nil {
		s.t.Fatalf("daemon %d: %v", m, err)
	}
	w, err := tornwitness.DecodeWitness([]byte(out))
	if err != nil {
		s.t.Fatal(err)
	}
	return s.file(out), w
}

func (s *catchUpCluster) file(content string) string {
	s.t.Helper()
	name := filepath.Join(s.t.TempDir(), "witness")
	if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
		s.t.Fatal(err)
	}
	return name
}

var confirmPattern = regexp.MustCompile(`--confirm ([0-9a-f]{64})`)

// The whole way: a torn earlier journal stops every trim, also after another restart. The
// command says what it would do, asks the other nodes, moves the half frame on its digest
// alone, and the next start knows all of its journals.
func TestJournalRepairTail(t *testing.T) {
	s := newCatchUpCluster(t)
	earlier := s.writeEarlier(1, uuidN(201), 5)
	s.run(retentionServeOptions)
	s.converged(1, earlier, 5)
	if _, err := s.command(1, "journal-repair-tail"); err == nil || !strings.Contains(err.Error(), "replication runs on this node") {
		t.Fatalf("beside a running daemon: %v", err)
	}
	if _, err := s.command(0, "journal-witness", s.ask(earlier, 6)...); err == nil || !strings.Contains(err.Error(), "replication runs on this node") {
		t.Fatalf("a witness of a running daemon: %v", err)
	}
	s.stop()
	raw := nextFrame(t, earlier, 6)
	rest := raw[:len(raw)-20]
	s.tear(1, earlier, 6, raw, len(rest))
	unknown := "earlier journal " + earlier.Journal.String()
	s.restart(retentionServeOptions)
	s.await("the unknown journal", func() bool { return strings.Contains(s.logs[1].String(), unknown) })
	s.stop()

	digest := s.repairJournal(earlier, rest)
	if out, err := s.command(1, "journal-repair-tail", "--confirm", digest); err != nil || !strings.HasPrefix(out, "no journal") {
		t.Fatalf("again: %v\n%s", err, out)
	}
	s.restart(retentionServeOptions)
	s.converged(1, earlier, 5)
	s.append(1, 3)
	s.converged(1, s.own(1), 3)
	if strings.Contains(s.logs[1].String(), unknown) {
		t.Fatal("the journal is still unknown after the repair")
	}
}

// repairJournal takes the steps of the operator for daemon 1's journal, which ends in rest
// behind frame 5, and returns the digest that it confirmed.
func (s *catchUpCluster) repairJournal(earlier record.OriginStream, rest []byte) string {
	t := s.t
	t.Helper()
	before := s.journalFiles(1)
	out, err := s.command(1, "journal-repair-tail")
	if !errors.Is(err, ErrJournalRefused) || strings.Count(out, "missing: node ") != 2 || !strings.Contains(out, "journal-witness") || confirmPattern.MatchString(out) {
		t.Fatalf("without witnesses: %v\n%s", err, out)
	}
	w0, seen := s.witness(0, earlier, 6)
	w2, _ := s.witness(2, earlier, 6)
	if !seen.Disk.Clear() || seen.Disk.Held != 5 || seen.Disk.Named != 5 || seen.Disk.Frames < 5 {
		t.Fatalf("the witness: %+v", seen)
	}
	if out, err = s.command(1, "journal-repair-tail", "--witness", w0); !errors.Is(err, ErrJournalRefused) || strings.Count(out, "missing: node ") != 1 {
		t.Fatalf("with one witness: %v\n%s", err, out)
	}
	out, err = s.command(1, "journal-repair-tail", "--witness", w2, "--witness", w0)
	digest := confirmPattern.FindStringSubmatch(out)
	if err != nil || digest == nil || !strings.Contains(out, uuidN(123).String()) || !strings.HasPrefix(out, "DRY RUN") {
		t.Fatalf("the dry run: %v\n%s", err, out)
	}
	if _, err = s.command(1, "journal-repair-tail", "--witness", w0, "--witness", w2, "--confirm", strings.Repeat("0", 64)); !errors.Is(err, ErrJournalRefused) {
		t.Fatalf("another digest: %v", err)
	}
	if !maps.Equal(before, s.journalFiles(1)) {
		t.Fatal("something changed before the confirmation")
	}
	if out, err = s.command(1, "journal-repair-tail", "--witness", w0, "--witness", w2, "--confirm", digest[1]); err != nil || !strings.HasPrefix(out, "done: ") {
		t.Fatalf("the repair: %v\n%s", err, out)
	}
	s.onlyMoved(1, before, earlier, rest, digest[1])
	return digest[1]
}

// onlyMoved wants the half frame in the evidence tree beside its plan, and every other
// file as before.
func (s *catchUpCluster) onlyMoved(m int, before map[string]string, stream record.OriginStream, rest []byte, digest string) {
	s.t.Helper()
	after := s.journalFiles(m)
	var partial, note string
	for name, data := range after {
		if _, ok := before[name]; ok {
			continue
		}
		if !strings.HasPrefix(name, segment.TornEvidenceDirectory(stream)+"/") {
			s.t.Errorf("a new file %s", name)
		}
		if strings.HasSuffix(name, ".partial") {
			partial = data
		} else {
			note = data
		}
	}
	var plan struct {
		Digest string `json:"plan_digest"`
	}
	if err := json.Unmarshal([]byte(note), &plan); err != nil || plan.Digest != digest || partial != string(rest) || len(after) != len(before)+1 {
		s.t.Fatalf("%d files after %d, plan %q, %v", len(after), len(before), plan.Digest, err)
	}
	for name, data := range before {
		if after[name] != data && !strings.HasSuffix(name, "/s00000000000000000006.hfsn") {
			s.t.Errorf("%s changed", name)
		}
	}
}

// Over what real daemons left after client writes, with checkpoints and their claims: a
// frame that was acknowledged and that the disk then lost half of is named, by the origin's
// own disk or by another node. A frame that never was, behind it, is named by nobody.
func TestJournalRepairNamesAcknowledgedFrames(t *testing.T) {
	for _, retirement := range []bool{false, true} {
		t.Run(fmt.Sprint("retirement ", retirement), func(t *testing.T) {
			s := newCheckpointCluster(t)
			for m := range s.configs {
				s.configs[m].AllOriginRetirement = retirement
				writeAllOrigin(t, configName(s.configs[m]), s.configs[m])
			}
			s.run(everyFourSlots())
			// Stop only with every due checkpoint published and read back.
			// Two publications can leave a third in flight at slot 12.
			// A baseline left without its manifest then correctly counts
			// as opaque evidence of a possible later frame.
			for n := range 12 {
				s.must(1+n%2, createCommand(s.root(1+n%2), fmt.Sprint("file ", n)))
				if slot := uint64(n + 1); slot%4 == 0 {
					s.await(fmt.Sprintf("checkpoint at slot %d", slot), func() bool {
						o := s.checkpoints(0)
						return o.Published >= slot/4 && o.ProvenCut == slot && o.Err == nil
					})
				}
			}
			for m := range s.serves {
				own := s.own(m)
				s.converged(m, own, 1)
			}
			var streams [3]record.OriginStream
			for m := range streams {
				streams[m] = s.own(m)
			}
			s.stop()
			s.closureNames(streams[1], retirement)
			s.scanBaselineAlone(streams[1])
			for m, stream := range streams {
				s.namesTheLast(m, stream)
			}
		})
	}
}

// For diagnosis, scan a separate copy of the exact last baseline without
// the manifest that lets the scanner interpret its ledger.
func (s *catchUpCluster) scanBaselineAlone(stream record.OriginStream) {
	t := s.t
	t.Helper()
	from := filepath.Join(s.configs[0].ControlDir, "normal-journal", "closure-v3", s.auth.Cluster.String(), s.auth.Closure.String())
	source := s.disk(0)
	defer func() { _ = source.Close() }()
	m, _, err := closurestore.ReadCurrent(t.Context(), source, s.auth.Cluster, s.auth.Closure)
	if err != nil {
		t.Fatal(err)
	}
	file := fmt.Sprintf("artifact-%x", m.Baseline.SHA256)
	raw, err := os.ReadFile(filepath.Join(from, file))
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "closure-v3"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "closure-v3", file), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	disk, err := vfs.NewOS(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = disk.Close() }()
	r, err := tornwitness.Scan(t.Context(), disk, tornwitness.Question{Stream: stream, Sequence: 1 << 40}, nil)
	if err != nil || !slices.ContainsFunc(r.Found, func(f tornwitness.Finding) bool { return f.What == "the file names the journal as text" }) {
		t.Fatalf("unexpected baseline evidence: %+v, %v", r.Found, err)
	}
	t.Logf("without its manifest, slot %d: %+v", m.Cut.Slot.Serial, r.Found)
}

// cutBack leaves half of frame held as the end of the stream, whose last frame is last, and
// returns the files as they were.
func (s *catchUpCluster) cutBack(m int, stream record.OriginStream, held, last uint64) map[string][]byte {
	s.t.Helper()
	gone := map[string][]byte{}
	for n := held; n <= last; n++ {
		name := s.framePath(m, "origin-v3", stream, n)
		raw, err := os.ReadFile(name)
		if err == nil && n > held {
			err = os.Remove(name)
		}
		if err != nil {
			s.t.Fatal(err)
		}
		if gone[name] = raw; n == held {
			s.tear(m, stream, n, raw, len(raw)/2)
		}
	}
	return gone
}

// closureNames wants the checkpoints of daemon 0 alone, without a journal beside them, to
// name frames of stream: the manifest itself, the baseline's state and the claims.
func (s *catchUpCluster) closureNames(stream record.OriginStream, claimFiles bool) {
	t := s.t
	t.Helper()
	root := t.TempDir()
	from := filepath.Join(s.configs[0].ControlDir, "normal-journal", "closure-v3")
	if err := os.CopyFS(filepath.Join(root, "closure-v3"), os.DirFS(from)); err != nil {
		t.Fatal(err)
	}
	if err := filepath.WalkDir(root, func(name string, d fs.DirEntry, err error) error { // the copy has other modes
		if err == nil && !d.IsDir() {
			err = os.Chmod(name, 0o600)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	disk, err := vfs.NewOS(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = disk.Close() }()
	q := tornwitness.Question{Stream: stream, Sequence: 1 << 40}
	r, err := tornwitness.Scan(t.Context(), disk, q, nil)
	if err != nil || !r.Clear() || r.Named == 0 {
		t.Fatalf("%+v, %v", r, err)
	}
	for _, c := range []struct {
		file, what string
		want       bool
	}{{"manifest-", "a SourceCut", true}, {"manifest-", "a SourceCoverage", true}, {"artifact-", "a NormalRef", claimFiles}} {
		found := false
		for q.Sequence = r.Named; q.Sequence > 0 && !found; q.Sequence-- {
			at, err := tornwitness.Scan(t.Context(), disk, q, nil)
			if err != nil {
				t.Fatal(err)
			}
			found = slices.ContainsFunc(at.Found, func(f tornwitness.Finding) bool {
				return strings.HasPrefix(filepath.Base(f.File), c.file) && strings.HasPrefix(f.What, c.what)
			})
		}
		if found != c.want {
			t.Errorf("%s in a %s file: %v, want %v", c.what, c.file, found, c.want)
		}
	}
}

func (s *catchUpCluster) namesTheLast(m int, stream record.OriginStream) {
	t := s.t
	t.Helper()
	// The disk loses frames below, by hand. That stands for a loss while the node ran: behind a clean stop the note
	// of the ends (task cl5-traces, S1) tells it, the disk gets the trace, and nobody is asked who names the frame.
	s.killed(m)
	last := s.lastFrame(m, stream)
	raw := nextFrame(t, stream, last+1)
	s.tear(m, stream, last+1, raw, len(raw)-1)
	args := func(n uint64) (args []string, named bool) {
		for p := range s.configs {
			if p != m {
				file, w := s.witness(p, stream, n)
				args, named = append(args, "--witness", file), named || !w.Disk.Clear()
			}
		}
		return args, named
	}
	clean, named := args(last + 1)
	if named {
		t.Fatalf("daemon %d: somebody names frame %d, which never was", m, last+1)
	}
	if out, err := s.command(m, "journal-repair-tail", clean...); err != nil || !confirmPattern.MatchString(out) {
		t.Fatalf("daemon %d: %v\n%s", m, err, out)
	}
	if err := os.Remove(s.framePath(m, "origin-v3", stream, last+1)); err != nil {
		t.Fatal(err)
	}
	// Now the last frame that the others have.
	held := last
	for ; held > 1; held-- {
		if _, err := os.Stat(s.framePath((m+1)%3, "replica-v3", stream, held)); err == nil {
			break
		}
	}
	gone := s.cutBack(m, stream, held, last)
	with, named := args(held)
	if !named {
		t.Fatalf("daemon %d: nobody names frame %d of %d", m, held, last)
	}
	if out, err := s.command(m, "journal-repair-tail", with...); !errors.Is(err, ErrJournalRefused) || !strings.Contains(err.Error(), "is named") || confirmPattern.MatchString(out) {
		t.Fatalf("daemon %d, frame %d: %v\n%s", m, held, err, out)
	}
	for name, data := range gone {
		if err := os.WriteFile(name, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// Every answer that is not a whole one of each other node to this very question refuses.
func TestJournalRepairRefusesOtherWitnesses(t *testing.T) {
	s := newCatchUpCluster(t)
	stream := s.writeEarlier(1, uuidN(201), 5)
	other := s.writeEarlier(1, uuidN(202), 5)
	for _, m := range []int{0, 2} {
		if err := s.disk(m).Close(); err != nil { // makes the directory
			t.Fatal(err)
		}
	}
	raw := nextFrame(t, stream, 6)
	s.tear(1, stream, 6, raw, 150)
	good0, w := s.witness(0, stream, 6)
	good2, _ := s.witness(2, stream, 6)
	past, _ := s.witness(2, stream, 7)
	wrong, _ := s.witness(2, other, 6)
	text, err := os.ReadFile(good2)
	if err != nil {
		t.Fatal(err)
	}
	w.Node = uuidN(250).String()
	stranger, err := w.Encode()
	if err != nil {
		t.Fatal(err)
	}
	for name, second := range map[string]string{
		"the same node twice":   good0,
		"another sequence":      past,
		"another journal":       wrong,
		"a cut file":            s.file(string(text[:len(text)/2])),
		"a changed file":        s.file(strings.Replace(string(text), `"frames": 0`, `"frames": 9`, 1)),
		"more behind it":        s.file(string(text) + "{}"),
		"an empty file":         s.file(""),
		"a node of nowhere":     s.file(string(stranger)),
		"a file that is no one": filepath.Join(t.TempDir(), "none"),
	} {
		if out, err := s.command(1, "journal-repair-tail", "--witness", good0, "--witness", second); err == nil || confirmPattern.MatchString(out) {
			t.Errorf("%s: taken\n%s", name, out)
		}
	}
	if out, err := s.command(1, "journal-repair-tail", "--witness", good0, "--witness", good2, "--witness", s.file(string(stranger))); !errors.Is(err, ErrJournalRefused) {
		t.Fatalf("one of a node of nowhere beside the right ones: %v\n%s", err, out)
	}
	if out, err := s.command(1, "journal-repair-tail", "--witness", good0, "--witness", good2); err != nil || !confirmPattern.MatchString(out) {
		t.Fatalf("the right ones: %v\n%s", err, out)
	}
}

// Two torn journals are repaired one after the other; a damaged one is only named; and a
// node without the key, or without a journal, is refused.
func TestJournalRepairOfSeveral(t *testing.T) {
	s := newCatchUpCluster(t)
	var streams []record.OriginStream
	for n := range byte(2) {
		stream := s.writeEarlier(1, uuidN(201+n), 3)
		s.tear(1, stream, 4, nextFrame(t, stream, 4), 180)
		streams = append(streams, stream)
	}
	// The fixture gives every root its birth record (catchUpCluster.born); this node has no journal directory yet.
	if err := os.RemoveAll(filepath.Join(s.configs[0].ControlDir, "normal-journal")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.command(0, "journal-witness", s.ask(streams[0], 4)...); err == nil {
		t.Fatal("a witness without a journal directory")
	}
	s.born(0)
	for _, m := range []int{0, 2} {
		if err := s.disk(m).Close(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.command(1, "journal-repair-tail"); err == nil || !strings.Contains(err.Error(), streams[0].Journal.String()) || !strings.Contains(err.Error(), streams[1].Journal.String()) {
		t.Fatalf("two journals: %v", err)
	}
	if _, err := s.command(1, "journal-witness", s.ask(streams[0], 4)...); err == nil {
		t.Fatal("a node is its own witness")
	}
	for _, stream := range streams {
		w0, _ := s.witness(0, stream, 4)
		w2, _ := s.witness(2, stream, 4)
		args := []string{"--journal", stream.Journal.String(), "--witness", w0, "--witness", w2}
		out, err := s.command(1, "journal-repair-tail", args...)
		digest := confirmPattern.FindStringSubmatch(out)
		if err != nil || digest == nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if out, err = s.command(1, "journal-repair-tail", append(args, "--confirm", digest[1])...); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	first := s.framePath(1, "origin-v3", streams[0], 1)
	if err := os.Truncate(first, 100); err != nil {
		t.Fatal(err)
	}
	if _, err := s.command(1, "journal-repair-tail"); !errors.Is(err, ErrJournalRefused) || !strings.Contains(err.Error(), "more than a cut end") {
		t.Fatalf("damage within a journal: %v", err)
	}
	c := s.configs[1]
	c.AllOriginRetention = false
	writeAllOrigin(t, configName(c), c)
	if _, err := s.command(1, "journal-repair-tail"); err == nil || !strings.Contains(err.Error(), "all_origin_retention") {
		t.Fatalf("without the key: %v", err)
	}
}

// The commands need their flags, and a peer of the cluster file is asked whatever its
// admission is.
func TestJournalRepairFlags(t *testing.T) {
	for _, args := range [][]string{
		{"journal-repair-tail"},
		{"journal-repair-tail", "--config", "/none"},
		{"journal-witness", "--config", "/none", "--disposable-validation"},
		{"journal-witness", "--config", "/none", "--disposable-validation", "--stream", "x", "--sequence", "1"},
		{"journal-witness", "--config", "/none", "--disposable-validation", "--stream", "x", "--sequence", "1", "--end", "1-ab", "--origin-starts", "x"},
	} {
		if err := Run(t.Context(), args, io.Discard, io.Discard); err == nil {
			t.Errorf("%q passes", args)
		}
	}
	s := newCatchUpCluster(t)
	if err := s.disk(1).Close(); err != nil {
		t.Fatal(err)
	}
	name := s.configs[1].AllOriginCluster
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	removed := strings.Replace(string(raw), `"admitted"`, `"removed"`, 1)
	if err := os.WriteFile(name, []byte(removed), 0o600); err != nil {
		t.Fatal(err)
	}
	j, err := openStoppedJournal(t.Context(), configName(s.configs[1]))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = j.close() }()
	var want []fsapi.UUID
	for _, m := range []int{0, 2} {
		id, err := fsapi.ParseUUID(s.configs[m].NodeID)
		if err != nil {
			t.Fatal(err)
		}
		want = append(want, id)
	}
	if len(j.peers) != 2 || !slices.Contains(j.peers, want[0]) || !slices.Contains(j.peers, want[1]) {
		t.Fatalf("peers %v, want %v", j.peers, want)
	}
}
