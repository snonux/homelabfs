package daemoncli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/recovery/tornwitness"
)

// The birth record (docs/spec/Checkpoints-W3-noted-disks.md, "The birth record"; task
// cl5-traces). The fixtures of the other tests give their roots a record (catchUpCluster.born);
// these ask the start itself, and every disk that must not count.

func cl5Root(s *catchUpCluster, m int) string {
	return filepath.Join(s.configs[m].ControlDir, "normal-journal")
}

// cl5Launches gives the names in birth-v1 of node m, but for the one file that says when born
// last changed: it is there exactly if born is, and it names the time that the file system gives.
func cl5Launches(t *testing.T, s *catchUpCluster, m int) (names []string) {
	t.Helper()
	dir := filepath.Join(cl5Root(s, m), tornwitness.BirthTree)
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	var since []string
	for _, e := range entries {
		if text, ok := strings.CutPrefix(e.Name(), tornwitness.BirthSince); ok {
			since = append(since, text)
			continue
		}
		names = append(names, e.Name())
	}
	changed, err := bornChanged(dir)
	if born := slices.Contains(names, tornwitness.BirthFile); born != (len(since) == 1) || born && (err != nil || since[0] != strconv.FormatInt(changed, 10)) {
		t.Fatalf("node %d: the time files %q beside %q; born changed at %d, %v", m, since, names, changed, err)
	}
	return names
}

// The first start on a root without an entry makes the record, each start notes itself, and
// such a cluster is repaired. Nothing here is given by the test.
func TestCl5TheFirstStartMakesTheBirthRecord(t *testing.T) {
	s := newCatchUpCluster(t)
	for m := range s.configs {
		cl5Must(t, os.RemoveAll(cl5Root(s, m)))
	}
	s.run(retentionServeOptions)
	s.stop()
	for m := range s.configs {
		if got := cl5Launches(t, s, m); len(got) != 2 || got[0] != tornwitness.BirthFile {
			t.Fatalf("node %d after its first start: %q", m, got)
		}
	}
	stream := s.writeEarlier(1, uuidN(201), 5) // a journal of that first start, as the fixtures write one
	s.restart(retentionServeOptions)
	s.converged(1, stream, 5)
	s.stop()
	for m := range s.configs {
		if got := cl5Launches(t, s, m); len(got) != 3 || got[0] != tornwitness.BirthFile {
			t.Fatalf("node %d after two starts: %q", m, got)
		}
	}
	s.tear(1, stream, 6, nextFrame(t, stream, 6), 150)
	_, w := s.witness(2, stream, 6)
	if w.Disk.Birth == nil || len(w.Disk.Birth.Launches) != 2 || w.Disk.NotBorn() != "" {
		t.Fatalf("the witness: %+v, %q", w.Disk.Birth, w.Disk.NotBorn())
	}
	if planned, said := s.cl5Repair(1, stream, 6, false); !planned {
		t.Fatalf("no plan on a cluster that was born and never lost anything:\n%s", said)
	}
}

// A start that may not make the record writes none, and none later: a root with entries (an
// older version's disk), and a root that is empty while the node started before (a tree that
// is gone, a dataset that is not mounted: REVIEW-cl5-6.md, Q3). The daemon runs; the disk
// refuses, and the refusal says why and what to do.
func TestCl5AStartThatIsNotTheFirstMakesNoBirthRecord(t *testing.T) {
	for name, prepare := range map[string]func(s *catchUpCluster){
		"a root with entries": func(s *catchUpCluster) {
			cl5Must(s.t, os.RemoveAll(filepath.Join(cl5Root(s, 2), tornwitness.BirthTree)))
		},
		"an empty root of a node that started before": func(s *catchUpCluster) {
			s.run(retentionServeOptions)
			s.stop()
			for _, c := range s.configs {
				cl5Must(s.t, os.Remove(c.AllOriginAuthority))
			}
			cl5Must(s.t, os.RemoveAll(cl5Root(s, 2)), os.Mkdir(cl5Root(s, 2), 0o700))
			// The node was killed before, so no note of the ends tells the next start that the journals are gone:
			// with one the disk gets the trace (TestCl5TheEndsOfAllJournalsAreNotedAndCompared), and here the
			// birth record alone has to refuse.
			s.killed(2)
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newCatchUpCluster(t)
			stream := s.writeEarlier(1, uuidN(201), 5)
			s.writeEarlier(2, uuidN(202), 1)
			prepare(s)
			s.run(retentionServeOptions)
			s.converged(1, stream, 5)
			s.restart(retentionServeOptions)
			s.stop()
			if got := cl5Launches(t, s, 2); len(got) != 0 {
				t.Fatalf("the start wrote into the birth record: %q", got)
			}
			s.tear(1, stream, 6, nextFrame(t, stream, 6), 150)
			_, w := s.witness(2, stream, 6)
			if w.Disk.Birth != nil || w.Disk.NotBorn() == "" {
				t.Fatalf("the witness: %+v", w.Disk.Birth)
			}
			planned, said := s.cl5Repair(1, stream, 6, false)
			cl5Refused(t, planned, said, "has no birth record", "begun by a version before the record", "its dataset not mounted", "What to do", "Never make or change birth-v1 by hand")
		})
	}
}

// cl5Unborn is one disk that must not count, made from a born and healthy one. root is the
// journal root and control the node's control directory.
type cl5Unborn struct {
	name   string
	spoil  func(t *testing.T, root, control string)
	unread bool     // the disk cannot be read at all
	says   []string // what the refusal says
}

func cl5UnbornDisks(other fsapi.UUID) []cl5Unborn {
	born := func(root string) string { return filepath.Join(root, tornwitness.BirthTree, tornwitness.BirthFile) }
	start := func(control string, id byte) string {
		return filepath.Join(control, incarnationsName, uuidN(id).String()+".json")
	}
	return []cl5Unborn{
		{name: "the record is gone", says: []string{"has no birth record"}, spoil: func(t *testing.T, root, _ string) {
			cl5Must(t, os.RemoveAll(filepath.Join(root, tornwitness.BirthTree)))
		}},
		{name: "the journal was copied file by file", says: []string{"this is a copy of a journal, not the journal"}, spoil: func(t *testing.T, root, _ string) {
			raw, err := os.ReadFile(born(root))
			cl5Must(t, err, os.Rename(born(root), born(root)+"-moved"), os.WriteFile(born(root), raw, 0o600), os.Remove(born(root)+"-moved"))
		}},
		{name: "the mode of the record's file was changed", says: []string{"the file was made or changed since"}, spoil: func(t *testing.T, root, _ string) {
			cl5Must(t, os.Chmod(born(root), 0o640), os.Chmod(born(root), 0o600)) // the same file, number and bytes: only its change time moved (S3)
		}},
		{name: "the record has no time", says: []string{"has 0 files since-TIME"}, spoil: func(t *testing.T, root, _ string) {
			since, err := filepath.Glob(filepath.Join(root, tornwitness.BirthTree, tornwitness.BirthSince+"*"))
			cl5Must(t, err, os.Remove(since[0]))
		}},
		{name: "the journal of another node", says: []string{"not of this node"}, spoil: func(t *testing.T, root, _ string) {
			cl5Must(t, os.RemoveAll(filepath.Join(root, tornwitness.BirthTree)), giveBirth(root, uuidN(1), other))
		}},
		{name: "the journal of another cluster", says: []string{"not of this node"}, spoil: func(t *testing.T, root, _ string) {
			raw, err := os.ReadFile(born(root))
			var b struct{ Node string }
			cl5Must(t, err, jsonInto(raw, &b))
			node, err := fsapi.ParseUUID(b.Node)
			cl5Must(t, err, os.RemoveAll(filepath.Join(root, tornwitness.BirthTree)), giveBirth(root, uuidN(99), node))
		}},
		{name: "a start that did not note itself (an older version, or another disk in its place)", says: []string{"is not in the record", "an older version ran on it"}, spoil: func(t *testing.T, _, control string) {
			cl5Must(t, os.MkdirAll(filepath.Dir(start(control, 78)), 0o700), os.WriteFile(start(control, 78), nil, 0o600))
		}},
		{name: "a start that the control directory does not know (the journal of a later time)", says: []string{"is not in the control directory"}, spoil: func(t *testing.T, root, _ string) {
			cl5Must(t, os.WriteFile(filepath.Join(root, tornwitness.BirthTree, tornwitness.BirthLaunch+uuidN(79).String()), nil, 0o600))
		}},
		{name: "a birth that was cut off", says: []string{"the start that began it was cut off"}, spoil: func(t *testing.T, root, _ string) {
			cl5Must(t, os.Rename(born(root), born(root)+".tmp"))
		}},
		{name: "half a record", says: []string{"does not count"}, spoil: func(t *testing.T, root, _ string) {
			cl5Must(t, os.Truncate(born(root), 40))
		}},
		{name: "a changed record", says: []string{"does not count"}, spoil: func(t *testing.T, root, _ string) {
			raw, err := os.ReadFile(born(root))
			cl5Must(t, err, os.WriteFile(born(root), []byte(strings.Replace(string(raw), `"file":`, `"file":1`, 1)), 0o600))
		}},
		{name: "a file that nobody wrote there", unread: true, says: []string{"cannot be read", "birth-v1/note"}, spoil: func(t *testing.T, root, _ string) {
			cl5Must(t, os.WriteFile(filepath.Join(root, tornwitness.BirthTree, "note"), nil, 0o600))
		}},
		{name: "a launch file with bytes", unread: true, says: []string{"cannot be read", "birth-v1/launch-"}, spoil: func(t *testing.T, root, _ string) {
			cl5Must(t, os.WriteFile(filepath.Join(root, tornwitness.BirthTree, tornwitness.BirthLaunch+uuidN(79).String()), []byte("x"), 0o600))
		}},
		{name: "the record is a link", unread: true, says: []string{"cannot be read", "birth-v1"}, spoil: func(t *testing.T, root, _ string) {
			dir := filepath.Join(root, tornwitness.BirthTree)
			cl5Must(t, os.Rename(dir, dir+"-moved"), os.Symlink(dir+"-moved", dir))
		}},
		{name: "the record is a file", unread: true, says: []string{"cannot be read", "birth-v1"}, spoil: func(t *testing.T, root, _ string) {
			dir := filepath.Join(root, tornwitness.BirthTree)
			cl5Must(t, os.RemoveAll(dir), os.WriteFile(dir, nil, 0o600))
		}},
	}
}

// Each of them on a witness and on the origin: no plan, and the refusal says which it is.
func TestCl5DisksWithoutABirthThatCounts(t *testing.T) {
	for _, d := range cl5UnbornDisks(uuidN(98)) {
		for _, m := range []int{2, 1} {
			t.Run(d.name+map[int]string{2: ", a witness", 1: ", the origin"}[m], func(t *testing.T) {
				t.Parallel()
				s, stream := rcl5Torn(t)
				if planned, said := s.cl5Repair(1, stream, 6, false); !planned {
					t.Fatalf("no plan before the disk is spoiled:\n%s", said)
				}
				d.spoil(t, cl5Root(s, m), s.configs[m].ControlDir)
				args := []string{"--journal", stream.Journal.String()}
				for _, x := range []int{0, 2} {
					out, err := s.command(x, "journal-witness", s.ask(stream, 6)...)
					if (err != nil) != (d.unread && x == m) {
						t.Fatalf("the witness of node %d: %v\n%s", x, err, out)
					}
					if err == nil {
						args = append(args, "--witness", s.file(out))
					}
				}
				out, err := s.command(1, "journal-repair-tail", args...)
				if err == nil {
					t.Fatalf("a plan:\n%s", out)
				}
				for _, want := range append(d.says, map[bool]string{false: "What to do"}[d.unread]) {
					if said := out + err.Error(); !d.unread && !strings.Contains(said, want) || d.unread && m == 1 && !strings.Contains(said, want) {
						t.Errorf("the refusal does not say %q:\n%s", want, said)
					}
				}
			})
		}
	}
}

func jsonInto(raw []byte, v any) error { return json.Unmarshal(raw, v) }
