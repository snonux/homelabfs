package normalnode

// A cut end of an own journal at a node with the keys of a whole takeover (task ad5, T15).

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/vfs"
)

// newCut is newSmall with the keys, whose last write to the journal work was cut off at frame 4 with size bytes.
func newCut(t *testing.T, loss, names vfs.LossMode, size int64) *small {
	t.Helper()
	s := newSmall(t, loss, names)
	s.cuts = true
	s.cutTo(s.at(s.work, 4), size)
	return s
}

// put makes the file name with raw, and what it needs above it.
func (s *small) put(name string, raw []byte) {
	s.t.Helper()
	dir := ""
	for _, part := range strings.Split(path.Dir(name), "/") {
		up := dir
		dir = path.Join(dir, part)
		if err := s.disk.Mkdir(s.t.Context(), dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			s.t.Fatal(err)
		}
		if err := s.disk.SyncDir(s.t.Context(), cmpDot(up)); err != nil {
			s.t.Fatal(err)
		}
	}
	f, err := s.disk.Open(s.t.Context(), name, os.O_CREATE|os.O_TRUNC|os.O_RDWR, 0o600)
	if err == nil {
		_, err = f.WriteAt(s.t.Context(), raw, 0)
		err = errors.Join(err, f.Sync(s.t.Context()), f.Close(), s.disk.SyncDir(s.t.Context(), path.Dir(name)))
	}
	if err != nil {
		s.t.Fatal(err)
	}
}

func cmpDot(name string) string {
	if name == "" {
		return "."
	}
	return name
}

// wantCut is a report without a mark that names the cut end of the journal work, and has it up to frame 3.
func (s *small) wantCut(out SealedReport, size uint64) {
	s.t.Helper()
	cuts := out.Set.Cuts()
	if out.Set.Unknown() || out.Report.Disk.Mark != "" || len(cuts) != 1 || cuts[0].Stream != s.work || cuts[0].Sequence != 4 || cuts[0].Length != size {
		s.t.Fatalf("mark %q, cuts %+v", out.Report.Disk.Mark, cuts)
	}
	if through, named := out.Set.Through(s.work); !named || through != 3 {
		s.t.Fatalf("the work up to %d", through)
	}
}

// The report names the end, and each later launch of the same attempt gives the same one, also behind power cuts.
func TestAReportNamesACutEnd(t *testing.T) {
	for _, size := range []int64{0, 1, 60, 200} {
		s := newCut(t, vfs.Lose, vfs.Lose, size)
		out := s.seals()
		s.wantCut(out, uint64(size))
		for range 2 {
			s.crash()
			if again := s.seals(); !slices.Equal(again.Set.Refs, out.Set.Refs) || !slices.Equal(again.Set.Cuts(), out.Set.Cuts()) {
				t.Fatal("a later launch says something else")
			}
		}
	}
}

// The first frame of a journal: the launch opened it, and that is all that is left.
func TestAReportNamesACutFirstFrame(t *testing.T) {
	s := newSmall(t, vfs.Lose, vfs.Lose)
	s.cuts = true
	s.put(s.at(s.empty, 1), ownFrame(t, s.empty, 1)[:150])
	out := s.seals()
	if cuts := out.Set.Cuts(); out.Set.Unknown() || len(cuts) != 1 || cuts[0].Stream != s.empty || cuts[0].Sequence != 1 {
		t.Fatalf("mark %q, %+v", out.Report.Disk.Mark, cuts)
	}
	s.crash()
	if again := s.seals(); !slices.Equal(again.Set.Refs, out.Set.Refs) {
		t.Fatal("a second report")
	}
}

// The power goes once more at each sync of the report over such a disk. The next launch reports, without a mark, and names the end.
// Behind a cut in the report frames that end is one more; it is no lost work, as the seal says.
func TestAReportOfACutEndCutAtEachSync(t *testing.T) {
	for name, loss := range map[string]vfs.LossMode{"lose": vfs.Lose, "keep": vfs.Keep} {
		for _, control := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, control %v", name, control), func(t *testing.T) {
				at := 1
				for ; ; at++ {
					s := newCut(t, loss, loss, 99)
					if _, cut := s.interrupted(control, at); !cut {
						break
					}
					s.crash()
					out := s.seals()
					if !slices.ContainsFunc(out.Set.Cuts(), func(c record.TornTail) bool { return c.Stream == s.work && c.Sequence == 4 }) {
						t.Fatalf("sync %d: %+v", at, out.Set.Cuts())
					}
					if through, _ := out.Set.Through(s.work); out.Set.Unknown() || through != 3 {
						t.Fatalf("sync %d: mark %q, up to %d", at, out.Report.Disk.Mark, through)
					}
					s.crash()
					if again := s.seals(); !slices.Equal(again.Set.Refs, out.Set.Refs) {
						t.Fatalf("sync %d: a second report", at)
					}
				}
				if at < 4 {
					t.Fatalf("%d syncs", at-1)
				}
			})
		}
	}
}

// names is a frame of A that rests on a result which is frame n of the journal work.
func (s *small) names(stream record.OriginStream, n uint64) []byte {
	s.t.Helper()
	a := s.auth.Sequencer
	grant := record.NormalRef{Stream: stream, Sequence: 1, Creator: a, Kind: record.NormalGrantKind, SHA256: record.Hash{1}}
	result := record.NormalRef{Stream: s.work, Sequence: n, Creator: s.starts[0], Kind: record.NormalResultKind, SHA256: record.Hash{2}}
	raw, err := record.EncodeNormal(record.NormalRecord{Stream: stream, Sequence: 1, Operation: id(42), Creator: a, Payload: record.MemoryAcceptance{Grant: grant,
		Slot: record.OrderedSlot{Authority: s.promise.PredecessorAuthority, Sequencer: a, Serial: 7}, Origin: s.work, Recipient: a, Phase: 3, Target: result, DurableThrough: n, Dependencies: []record.NormalRef{grant}}})
	if err != nil {
		s.t.Fatal(err)
	}
	return raw
}

// A word on this disk that the journal had the cut frame: the disk lost what it had synced. The report has the mark, and the look for a
// plan and the creators wait. A word up to the frame before says nothing of it.
func TestAWordHereDeniesTheCutEnd(t *testing.T) {
	for _, n := range []uint64{3, 4, 5} {
		s := newCut(t, vfs.Lose, vfs.Lose, 60)
		of := originStream(s.auth, s.auth.Sequencer.Node, id(63))
		s.put("replica"+strings.TrimPrefix(s.at(of, 1), "origin"), s.names(of, n))
		d := s.launch(nil).look(t.Context())
		var end error
		for _, x := range d.streams {
			if x.stream == s.work {
				end = x.err
			}
		}
		if denied := n >= 4; errors.Is(end, errOwnCut) != denied {
			t.Fatalf("frame %d: the look says %v", n, end)
		}
		out := s.seals()
		if denied := n >= 4; out.Set.Unknown() != denied || strings.Contains(out.Report.Disk.Mark, "this disk has a word that the journal had frame") != denied {
			t.Fatalf("frame %d: mark %q", n, out.Report.Disk.Mark)
		}
		if again := s.seals(); !slices.Equal(again.Set.Refs, out.Set.Refs) {
			t.Fatalf("frame %d: a second report", n)
		}
	}
}

// Behind a report the ends of the journals of launches before it cannot change. An end that is gone, another one, or a new one in a
// journal that was whole is a disk that was set back or lost something.
func TestACutEndThatChangesBehindAReport(t *testing.T) {
	for name, change := range map[string]func(*small){
		"longer":        func(s *small) { s.put(s.at(s.work, 4), ownFrame(s.t, s.work, 4)[:70]) },
		"shorter":       func(s *small) { s.cutTo(s.at(s.work, 4), 10) },
		"gone":          func(s *small) { s.gone(s.at(s.work, 4)) },
		"whole":         func(s *small) { s.put(s.at(s.work, 4), ownFrame(s.t, s.work, 4)) },
		"one more lost": func(s *small) { s.gone(s.at(s.work, 4)); s.cutTo(s.at(s.work, 3), 40) },
	} {
		t.Run(name, func(t *testing.T) {
			s := newCut(t, vfs.Lose, vfs.Lose, 60)
			s.seals()
			change(s)
			if _, err := s.launch(nil).seal(t.Context()); err == nil {
				t.Fatal("the report of the same attempt stands")
			}
			s.promise.Transition, s.promise.Term = id(203), s.promise.Term+1 // a later attempt does not hide it
			if out, err := s.launch(nil).seal(t.Context()); err == nil && !out.Set.Unknown() {
				t.Fatalf("no mark: %+v", out.Set.Cuts())
			}
		})
	}
	s := newSmall(t, vfs.Lose, vfs.Lose) // whole at the first report
	s.cuts = true
	s.seals()
	s.put(s.at(s.work, 5), nil)
	if _, err := s.launch(nil).seal(t.Context()); err == nil {
		t.Fatal("a cut end that came behind the report")
	}
}

func (s *small) gone(name string) {
	s.t.Helper()
	if err := errors.Join(s.disk.Unlink(s.t.Context(), name), s.disk.SyncDir(s.t.Context(), path.Dir(name))); err != nil {
		s.t.Fatal(err)
	}
}

// Everything else that looks like it stays what it was: no report at all, for a person to look at.
func TestWhatIsNoCutEndIsNoReport(t *testing.T) {
	for name, spoil := range map[string]func(s *small, raw []byte){
		"a bad last byte": func(s *small, raw []byte) { raw[len(raw)-1] ^= 1; s.put(s.at(s.work, 4), raw) },
		"a tail of zeros": func(s *small, raw []byte) { clear(raw[len(raw)/2:]); s.put(s.at(s.work, 4), raw) },
		"zeros":           func(s *small, raw []byte) { s.put(s.at(s.work, 4), make([]byte, 90)) },
		"an earlier one":  func(s *small, raw []byte) { s.cutTo(s.at(s.work, 2), 60) },
		"a gap":           func(s *small, raw []byte) { s.gone(s.at(s.work, 3)); s.cutTo(s.at(s.work, 4), 60) },
		"two of them": func(s *small, raw []byte) {
			s.cutTo(s.at(s.work, 4), 60)
			s.put(s.at(s.work, 5), ownFrame(s.t, s.work, 5)[:60])
		},
		"another node wrote it": func(s *small, raw []byte) {
			node := s.work.Origin
			raw[bytes.LastIndex(raw[:200], node[:])] ^= 1 // the creator is behind the stream
			s.put(s.at(s.work, 4), raw[:200])
		},
		"beside a damaged journal": func(s *small, raw []byte) {
			s.cutTo(s.at(s.work, 4), 60)
			s.put(s.at(s.empty, 1), make([]byte, 90))
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSmall(t, vfs.Lose, vfs.Lose)
			s.cuts = true
			spoil(s, ownFrame(t, s.work, 4))
			if out, err := s.launch(nil).seal(t.Context()); !errors.Is(err, ErrReportDisk) {
				t.Fatalf("%+v, %v", out.Set.Cuts(), err)
			}
			if _, err := s.launch(nil).journals.earlierSources(t.Context(), s.auth, s.starts[0].Node, record.UUID{}); err == nil {
				t.Fatal("the ledger takes it")
			}
		})
	}
}

// Without the keys the end is what it was: a mark, and no name of it in the report.
func TestACutEndWithoutTheKeys(t *testing.T) {
	s := newCut(t, vfs.Lose, vfs.Lose, 60)
	s.cuts = false
	out := s.seals()
	if !out.Set.Unknown() || len(out.Set.Cuts()) != 0 || !strings.Contains(out.Report.Disk.Mark, "was cut off at frame 4") {
		t.Fatalf("mark %q, %+v", out.Report.Disk.Mark, out.Set.Cuts())
	}
	s.cuts = true // a report that stands is not made better by a key
	if again := s.seals(); !slices.Equal(again.Set.Refs, out.Set.Refs) || !again.Set.Unknown() {
		t.Fatal("another report")
	}
	if (&Node{}).takesCuts() || (&Node{takeover: &takeoverStart{}}).takesCuts() || !(&Node{takeover: &takeoverStart{fence: &fenceSide{}}}).takesCuts() {
		t.Fatal("other keys")
	}
}

// The answers to D4 and C2 name the last whole frame, and not without the keys. A journal of which only a cut first frame is
// there has none.
func TestTheLedgerBeforeACutEnd(t *testing.T) {
	disk := newSyncDisk(t)
	writeJournal(t, disk, earlierJournal(id(61)), 2)
	tear(t, disk, earlierJournal(id(61)), 3)
	writeJournal(t, disk, earlierJournal(id(62)), 0)
	tear(t, disk, earlierJournal(id(62)), 1)
	l := ledgerOn(disk)
	l.wantError(t, "without the keys", nil)
	l.journals.cuts.Store(true)
	l.wantLast(t, "with them", id(61), 2)
	if err := disk.Unlink(t.Context(), segment.OriginDirectory(earlierJournal(id(61)))+"/s00000000000000000001.hfsn"); err != nil {
		t.Fatal(err)
	}
	l.wantError(t, "and a hole", nil)
}

// Two nodes that each have a cut end of their own agree on one survey, which has both.
func TestThePairWithCutEnds(t *testing.T) {
	b, c := newCut(t, vfs.Lose, vfs.Lose, 60), newSmallOf(t, id(4), vfs.Lose, vfs.Lose)
	c.cuts = true
	c.cutTo(c.at(c.work, 4), 0)
	setB, setC := b.seals().Set, c.seals().Set
	for _, x := range []struct {
		s     *small
		other survey.Set
	}{{b, setC}, {c, setB}} {
		if _, err := x.s.launch(nil).forward(t.Context(), x.other.Frames); err != nil {
			t.Fatal(err)
		}
		x.s.crash()
		x.s.keeps([]survey.Set{setB, setC})
		again := x.s.seals() // what the other one says of its cut end denies nothing here
		if again.Set.Unknown() || len(again.Set.Cuts()) != 1 {
			t.Fatalf("mark %q", again.Report.Disk.Mark)
		}
	}
}
