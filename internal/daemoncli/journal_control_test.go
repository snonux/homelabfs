package daemoncli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/tornwitness"
)

// tornAlone is an earlier journal of daemon 1 that is torn at frame 6, on nodes that never
// ran, with the control directories made.
func tornAlone(t *testing.T) (*catchUpCluster, record.OriginStream) {
	t.Helper()
	s := newCatchUpCluster(t)
	stream := s.writeEarlier(1, uuidN(201), 5)
	for _, m := range []int{0, 2} {
		if err := s.disk(m).Close(); err != nil {
			t.Fatal(err)
		}
	}
	s.tear(1, stream, 6, nextFrame(t, stream, 6), 150)
	return s, stream
}

func askFile(n int) string {
	return fmt.Sprintf("asks-v1/%s/%s/a%020d.hfsnask", uuidN(1), uuidN(60), n)
}

// Every name beside the journal is known to hold no record, or is read, or refuses. This
// is so on the origin and where a witness is made.
func TestJournalScanKnowsTheControlDirectory(t *testing.T) {
	s, stream := tornAlone(t)
	for m := range s.configs {
		s.configs[m].AllOriginAdmin, s.configs[m].AllOriginAdminPolicy = true, filepath.Join(s.configs[m].ControlDir, "policy")
		writeAllOrigin(t, configName(s.configs[m]), s.configs[m])
	}
	names := tornwitness.StreamText(stream) // as text it counts wherever it is read
	const pass, find, refuse, damaged = "", "names the journal as text", "does not know the name", "promise store entry"
	for name, want := range map[string]string{
		"node.json.tmp": pass, "cluster.json": pass, "admin-x.sock": pass, "admin-x.audit.jsonl": pass, serveAdminAudit: pass, "policy": pass,
		snapshotBookName: find, snapshotOldLogName: find, "snapshot-let-go-x.log": find, ".authority-install-00": find,
		"promise-v2": refuse, "authority.old": refuse, "snapshot-records.log.old": refuse, "policy2": refuse,
		"promise-v1/x": damaged,
		"asks-v2":      refuse, "participant-v2": refuse, "transition-v2": refuse,
		"asks-v1/x": "outside of the directory of an attempt", "participant-v1/x": "outside of the directory of an attempt", "transition-v1/x": "outside of a log",
		askFile(1): "a00000000000000000001", askFile(1) + ".tmp": find,
		"takeover-report-v1/x": "UUID", sealFile(".seal"): "put this file back from a copy", sealFile(".tmp"): pass, "takeover-report-v2": refuse,
	} {
		for _, m := range []int{0, 1} {
			file, data := filepath.Join(s.configs[m].ControlDir, name), names
			if want != find && strings.Contains(name, "-v1/") {
				data = "nothing about any journal"
			}
			if err := errors.Join(os.MkdirAll(filepath.Dir(file), 0o700), os.WriteFile(file, []byte(data), 0o600)); err != nil {
				t.Fatal(err)
			}
			var out string
			var err error
			if m == 1 {
				// Since Q7 a plan that is refused for the node's own disk names the nodes to ask too; only this
				// sentence says that nothing was found here.
				if out, err = s.command(1, "journal-repair-tail"); err != nil && strings.Contains(out, "missing: node ") && strings.Contains(out, "Nothing on this node's disk names it") {
					err = nil // it came past its own disk
				}
			} else if out, err = s.command(0, "journal-witness", s.ask(stream, 6)...); err == nil && strings.Contains(out, find) {
				err = errors.New(find)
			}
			switch {
			case want == pass && err != nil, want != pass && err == nil,
				err != nil && !strings.Contains(err.Error(), want):
				t.Errorf("%s on node %d: %v, want %q", name, m, err, want)
			}
			if err := os.Remove(file); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// A witness is of one state of the origin. After another end of the same frame, or a start
// of the origin, it is out of date.
func TestJournalRepairRefusesOldWitnesses(t *testing.T) {
	s, stream := tornAlone(t)
	args := s.witnesses(stream, 6)
	s.dryRun(args)
	old := func(why string) {
		t.Helper()
		if out, err := s.command(1, "journal-repair-tail", args...); !errors.Is(err, ErrJournalRefused) || !strings.Contains(err.Error(), "out of date") {
			t.Errorf("%s: %v\n%s", why, err, out)
		}
	}
	raw := nextFrame(t, stream, 6)
	s.tear(1, stream, 6, raw, 149)
	old("another end")
	s.tear(1, stream, 6, raw, 150)
	s.dryRun(args)
	dir := filepath.Join(s.configs[1].ControlDir, incarnationsName)
	if err := errors.Join(os.MkdirAll(dir, 0o700), os.WriteFile(filepath.Join(dir, uuidN(77).String()+".json"), nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	// A start notes itself in the birth record too; without that the disk is refused for the start alone.
	node, err := fsapi.ParseUUID(s.configs[1].NodeID)
	if err = errors.Join(err, noteLaunch(filepath.Join(s.configs[1].ControlDir, "normal-journal"), cluster.Identity{Cluster: uuidN(1), Node: node, Incarnation: uuidN(77)})); err != nil {
		t.Fatal(err)
	}
	old("a start of the origin")
	args = s.witnesses(stream, 6)
	s.dryRun(args)
	if err := os.WriteFile(filepath.Join(dir, "x"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.command(1, "journal-repair-tail", args...); !errors.Is(err, tornwitness.ErrUnread) {
		t.Errorf("a foreign name among the starts: %v", err)
	}
}

// The operator reads what the plan rests on: the kind of the cut record and whether a write
// can depend on it, when each node was asked, and that no authority is installed.
func TestJournalPlanSaysWhatItRestsOn(t *testing.T) {
	s, stream := tornAlone(t)
	args := s.witnesses(stream, 6)
	out, err := s.command(1, "journal-repair-tail", args...)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"authority: NONE is installed", "record kind 2, OriginSeal: bookkeeping", "asked 20", "after 0 starts"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if got := kindShown(record.NormalChoiceKind); !strings.Contains(got, "OriginChoice: a client's write can depend on it") {
		t.Error(got)
	}
	if got := kindShown(9999); !strings.Contains(got, "a client's write can depend on it") {
		t.Error(got)
	}
}

// One disk that still has a journal of a node which nothing names any more is enough to
// ask for that node: the origin's, or that of a witness.
func TestJournalRepairAsksWhomOneDiskKnows(t *testing.T) {
	for _, m := range []int{0, 1} {
		s, stream := tornAlone(t)
		gone := stream
		gone.Origin, gone.Journal = uuidN(211), uuidN(212)
		name := s.framePath(m, "replica-v3", gone, 1)
		raw, err := record.EncodeNormal(record.NormalRecord{Stream: gone, Sequence: 1, Operation: uuidN(123), Creator: record.Launch{Node: gone.Origin, Incarnation: uuidN(99)},
			Payload: record.OriginOpen{Segment: uuidN(70), MaximumBytes: 1024}})
		if err := errors.Join(err, os.MkdirAll(filepath.Dir(name), 0o700), os.WriteFile(name, raw, 0o600)); err != nil {
			t.Fatal(err)
		}
		out, err := s.command(1, "journal-repair-tail", s.witnesses(stream, 6)...)
		if !errors.Is(err, ErrJournalRefused) || strings.Count(out, "missing: node ") != 1 || !strings.Contains(out, "missing: node "+gone.Origin.String()+", which only a disk still knows") {
			t.Errorf("on the disk of node %d: %v\n%s", m, err, out)
		}
	}
}

// The disk that has more of a node's own journal than the node can be that of a witness. A
// node that has as much as the others is no reason to refuse.
func TestJournalRepairComparesTheWitnesses(t *testing.T) {
	s, stream := tornAlone(t)
	other := s.writeEarlier(2, uuidN(212), 3)
	give := func(n uint64) {
		t.Helper()
		raw, err := os.ReadFile(s.framePath(2, "origin-v3", other, n))
		name := s.framePath(0, "replica-v3", other, n)
		if err := errors.Join(err, os.MkdirAll(filepath.Dir(name), 0o700), os.WriteFile(name, raw, 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	for n := uint64(1); n <= 3; n++ {
		give(n)
	}
	s.dryRun(s.witnesses(stream, 6))
	if err := os.Remove(s.framePath(2, "origin-v3", other, 3)); err != nil {
		t.Fatal(err)
	}
	if out, err := s.command(1, "journal-repair-tail", s.witnesses(stream, 6)...); !errors.Is(err, ErrJournalRefused) || !strings.Contains(err.Error(), "up to frame 2, and another disk has it up to frame 3") {
		t.Errorf("%v\n%s", err, out)
	}
}
