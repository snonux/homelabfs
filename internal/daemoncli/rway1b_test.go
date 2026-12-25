package daemoncli

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Second look at 9d5-lost-way1 (REVIEW-9d5-way1.md on 9d5-review-way1), now 77967f70.

// Finding 5. Only B's disk is faulty. At a power cut it loses the ends of two of its own
// journals: of one, frame 5, which A and C have, and of the torn one the rest of frame 6, whose
// write was acknowledged by B's sync and A's memory. A's and C's disks show that B lost a
// synced frame, and the repair asks this of the origin as of a witness (shorter). It refuses, and frame 6
// stays. (The test stated the fault before.)
func TestRway1bOriginLostItsOwnFrames(t *testing.T) {
	s := newCatchUpCluster(t)
	b, second := s.writeEarlier(1, uuidN(201), 5), s.writeEarlier(1, uuidN(203), 5)
	s.run(retentionServeOptions)
	s.converged(1, b, 5)
	s.converged(1, second, 5)
	s.stop()
	s.tear(1, b, 6, nextFrame(t, b, 6), 150)
	if err := os.Remove(s.framePath(1, "origin-v3", second, 5)); err != nil {
		t.Fatal(err)
	}
	if !s.hasFrame(0, second, 5) || !s.hasFrame(2, second, 5) || s.lastFrame(1, second) != 4 {
		t.Fatal("the others do not have more of B's journal than B")
	}
	refused := func(when string) {
		t.Helper()
		if planned, said := s.repair(b); planned || !strings.Contains(said, "has its own journal "+second.Journal.String()+" up to frame 4, and another disk has it up to frame 5") {
			t.Fatalf("%s: planned %v, %s", when, planned, said)
		}
		if _, err := os.Stat(s.framePath(1, "origin-v3", b, 6)); err != nil {
			t.Fatalf("%s: frame 6: %v", when, err)
		}
	}
	refused("after the power cut")
	// B starts, and nobody gives it its frame back.
	s.restart(retentionServeOptions)
	s.stop()
	refused("after another start of B")
}

// The author's rule for the origin's own disk, after a daemon healed the copy: B's note for its
// own torn journal is what is left, and it must refuse.
func TestRway1bOriginHealedItsCopy(t *testing.T) {
	s, b, c := rway1(t)
	s.drop(0, b, 6)
	s.drop(1, c, 5)
	s.restart(retentionServeOptions)
	s.await("frame 5 of C's journal at B again", func() bool { return s.hasFrame(1, c, 5) })
	s.stop()
	if planned, said := s.repair(b); planned || !strings.Contains(said, "node "+s.configs[1].NodeID+" once lost frames") {
		t.Fatalf("planned %v, %s", planned, said)
	}
}

// A witness of the earlier state of the branch (15b4ce68) has format 3, and no field for a
// loss that no daemon has seen. A lost C's frame 5; the older program says nothing of it. Its file
// is refused for the format, and the same disk asked with the present program for the loss.
// (Finding 6; the test stated the fault before.)
func TestRway1bWitnessOfTheEarlierBranchState(t *testing.T) {
	s, b, c := rway1(t)
	s.drop(0, b, 6)
	s.drop(0, c, 5)
	if planned, said := s.repair(b); planned {
		t.Fatal(said)
	}
	_, w := s.witness(0, b, 6)
	if len(w.Disk.Short) != 1 {
		t.Fatalf("%+v", w.Disk)
	}
	w.Format, w.Disk.Short, w.Check = "homelabfs.journal-witness/3", nil, "" // what 15b4ce68 writes for this disk
	raw, err := json.Marshal(w)
	if err != nil {
		t.Fatal(err)
	}
	w.Check = fmt.Sprintf("%x", sha256.Sum256(raw))
	if raw, err = json.Marshal(w); err != nil {
		t.Fatal(err)
	}
	args := s.witnesses(b, 6)
	args[1] = s.file(string(raw))
	if out, err := s.command(1, "journal-repair-tail", args...); err == nil || !strings.Contains(err.Error(), "another format") {
		t.Fatalf("%v\n%s", err, out)
	}
}

// The cost of finding 2's cure. Nothing was lost anywhere; A's closure store cannot be read at
// one start, however often it is tried (normalnode's TestStoreReadAgainAtTheOpen has the read that fails for a moment). The journals of that time are never repaired any more. One that begins later was, until the cure of REVIEW-cl5.md L1: A's disk has notes now, and its copy of B's later journal has no frame that names a journal which A began after them, so A is no witness for it either.
func TestRway1bCostOfOneFailedRead(t *testing.T) {
	s := newCatchUpCluster(t)
	first := s.writeEarlier(1, uuidN(201), 5)
	s.run(retentionServeOptions)
	s.converged(1, first, 5)
	s.stop()
	store := filepath.Join(s.configs[0].ControlDir, "normal-journal", "closure-v3")
	dir := filepath.Join(store, uuidN(1).String(), uuidN(12).String()) // without CURRENT: it was lost
	if err := errors.Join(os.MkdirAll(dir, 0o700), os.WriteFile(filepath.Join(dir, "manifest-x"), []byte("x"), 0o600)); err != nil {
		t.Fatal(err)
	}
	s.restart(retentionServeOptions)
	during := s.own(1)
	s.append(1, 1)
	s.await("B's journal of this time at A", func() bool { return s.hasFrame(0, during, 1) })
	s.stop()
	if err := os.Rename(store, filepath.Join(t.TempDir(), "store")); err != nil {
		t.Fatal(err)
	}
	s.restart(retentionServeOptions)
	after := s.own(1)
	s.append(1, 1)
	s.await("B's next journal at A", func() bool { return s.hasFrame(0, after, 1) })
	s.stop()
	for _, k := range []struct {
		name    string
		stream  record.OriginStream
		refusal string
	}{{"before the failed read", first, "once lost frames"}, {"of that start", during, "once lost frames"}, {"after it", after, "noted a loss"}} {
		last := s.lastFrame(1, k.stream)
		s.tear(1, k.stream, last+1, nextFrame(t, k.stream, last+1), 150)
		out, err := s.command(1, "journal-repair-tail", s.witnesses(k.stream, last+1)...)
		if err == nil || !strings.Contains(err.Error(), k.refusal) {
			t.Errorf("a journal %s: %v\n%s", k.name, err, out)
		}
		if err := os.Remove(s.framePath(1, "origin-v3", k.stream, last+1)); err != nil {
			t.Fatal(err)
		}
	}
}
