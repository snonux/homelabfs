package daemoncli

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// Way 1 of docs/design/Core-client-release.md, "How a loss ends": the origin sends the whole
// frames of an earlier journal whose end is cut off.

// ownFiles are the files of stream on its origin's disk.
func (s *catchUpCluster) ownFiles(m int, stream record.OriginStream) map[string]string {
	s.t.Helper()
	dir := filepath.Dir(s.framePath(m, "origin-v3", stream, 1))
	entries, err := os.ReadDir(dir)
	if err != nil {
		s.t.Fatal(err)
	}
	out := map[string]string{}
	for _, e := range entries {
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			s.t.Fatal(err)
		}
		out[e.Name()] = string(raw)
	}
	return out
}

// drop removes frames of the copy on m, from the end on.
func (s *catchUpCluster) drop(m int, stream record.OriginStream, frames ...uint64) {
	s.t.Helper()
	for _, n := range frames {
		if err := os.Remove(s.framePath(m, "replica-v3", stream, n)); err != nil {
			s.t.Fatal(err)
		}
	}
}

// A lost frames 3 to 5, and in the middle of getting them back 4 and 5 again. The origin's
// journal is torn all the time, and nothing in it changes. To the origin it stays unknown.
func TestWay1TornJournalHealsALostCopy(t *testing.T) {
	s := newCatchUpCluster(t)
	earlier := s.writeEarlier(1, uuidN(201), 5)
	s.run(retentionServeOptions)
	s.converged(1, earlier, 5)
	s.stop()
	s.tear(1, earlier, 6, nextFrame(t, earlier, 6), 150)
	before := s.ownFiles(1, earlier)
	s.drop(0, earlier, 5, 4, 3)
	for range 2 {
		s.restart(retentionServeOptions)
		s.converged(1, earlier, 5)
		if !strings.Contains(s.logs[1].String(), "earlier journal "+earlier.Journal.String()) {
			t.Fatal("the origin no longer says that its journal is unknown")
		}
		s.stop()
		if !maps.Equal(before, s.ownFiles(1, earlier)) {
			t.Fatal("the torn journal was changed")
		}
		s.drop(0, earlier, 5, 4)
	}
	s.restart(retentionServeOptions)
	s.converged(1, earlier, 5)
	s.stop()
	if out, err := s.command(1, "journal-repair-tail", s.witnesses(earlier, 6)...); !errors.Is(err, ErrJournalRefused) || !strings.Contains(err.Error(), "once lost frames") {
		t.Fatalf("%v\n%s", err, out)
	}
}

// The origin's cut frame is one that both others confirmed. If A has it no more, A gets
// what is whole and stays lost. C has more than the origin can send, and that stops nothing.
func TestWay1OriginCutBeforeTheConfirmedFrame(t *testing.T) {
	s := newCatchUpCluster(t)
	earlier := s.writeEarlier(1, uuidN(201), 5)
	s.run(retentionServeOptions)
	s.converged(1, earlier, 5)
	s.stop()
	raw, err := os.ReadFile(s.framePath(1, "origin-v3", earlier, 5))
	if err != nil {
		t.Fatal(err)
	}
	s.tear(1, earlier, 5, raw, len(raw)-20)
	s.drop(0, earlier, 5, 4)
	s.restart(retentionServeOptions)
	s.await("frame 4", func() bool { return s.hasFrame(0, earlier, 4) })
	s.append(1, 3) // the other journals go on
	own := s.own(1)
	s.await("the own journal at both others", func() bool {
		o, _ := s.serves[1].catchUp.DeliveryObservation()
		if o.Stopped != nil {
			t.Fatal(o.Stopped)
		}
		return s.hasFrame(0, own, 3) && s.hasFrame(2, own, 3)
	})
	time.Sleep(20 * retentionServeOptions.tick)
	if n, err := s.serves[0].catchUp.CopyExtent(t.Context(), earlier); !errors.Is(err, normalnode.ErrCopyUnknown) {
		t.Errorf("A says %d, and lost frame 5: %v", n, err)
	}
	s.stop()
	if s.hasFrame(0, earlier, 5) || !s.hasFrame(2, earlier, 5) {
		t.Error("frame 5 is at A, or no more at C")
	}
	var args []string
	for _, m := range []int{0, 2} {
		file, _ := s.witness(m, earlier, 5)
		args = append(args, "--witness", file)
	}
	if out, err := s.command(1, "journal-repair-tail", args...); !errors.Is(err, ErrJournalRefused) {
		t.Errorf("%v\n%s", err, out)
	}
}

// A's own journal, in which it confirmed frame 5, is torn too. The daemon still sees the loss,
// notes it, and gets the frame back.
func TestWay1LossBehindATornOwnJournal(t *testing.T) {
	s := newCatchUpCluster(t)
	earlier := s.writeEarlier(1, uuidN(201), 5)
	s.run(retentionServeOptions)
	s.converged(1, earlier, 5)
	own := s.own(0)
	s.stop()
	last := s.lastFrame(0, own)
	s.tear(0, own, last+1, nextFrame(t, own, last+1), 150)
	s.tear(1, earlier, 6, nextFrame(t, earlier, 6), 150)
	s.drop(0, earlier, 5)
	s.restart(retentionServeOptions)
	s.await("frame 5 again", func() bool { return s.hasFrame(0, earlier, 5) })
	s.stop()
	if out, err := s.command(1, "journal-repair-tail", s.witnesses(earlier, 6)...); !errors.Is(err, ErrJournalRefused) || !strings.Contains(err.Error(), "once lost frames") {
		t.Fatalf("%v\n%s", err, out)
	}
}
