package normalnode

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Task 8r3: a pass begins to read a stream where an earlier one was.

// journalReads counts the frames that are read from A's own journal.
type journalReads struct {
	segment.Backend
	frames *atomic.Int64
}

func (d journalReads) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	if flag == os.O_RDONLY && strings.HasSuffix(name, ".hfsn") {
		d.frames.Add(1)
	}
	return d.Backend.Open(ctx, name, flag, mode)
}

// marksWorld is a world whose passes set a mark every few frames and read a few of the older
// ones again, so that a short history shows what a long one does.
type marksWorld struct {
	*retireWorld
	own  atomic.Int64
	file fsapi.ObjectID
	sent [roles]int // how many frames of each origin A's receiver got
}

func newMarksWorld(t *testing.T, seed uint64) *marksWorld {
	t.Helper()
	w := &marksWorld{}
	w.retireWorld = newRetireWorld(t, seed, 8, func(rc *RoleConfig) {
		j := rc.Journals.(SegmentJournals)
		j.Backend = journalReads{j.Backend, &w.own}
		rc.Journals = j
	})
	w.p.seen = streamsSeen{every: 8, again: 16}
	w.file = w.retireWorld.file(roleC, "file")
	return w
}

// round makes n slots and gives A's receiver their frames, each one once.
func (w *marksWorld) round(n int) {
	w.t.Helper()
	for i := range n {
		if code := w.done([]int{roleB, roleC}[i%2], fsapi.Command{Operation: fsapi.Write, Object: w.file, Data: []byte("data")}).Code; code != fsapi.OK {
			w.t.Fatal(code)
		}
	}
	w.net.settle()
	for _, i := range []int{roleB, roleC} {
		frames := w.copies.journal(i)
		for _, raw := range frames[w.sent[i]:] {
			if _, err := w.copies.rcv.Ingest(w.t.Context(), w.nodes[i].launch.Node, raw); err != nil {
				w.t.Fatal(err)
			}
		}
		w.sent[i] = len(frames)
	}
}

// passReads is how many frames one pass reads, of A's own journal and of its copies.
func (w *marksWorld) passReads() (own, copies int64) {
	w.t.Helper()
	w.own.Store(0)
	w.copies.disk.frames.Store(0)
	w.mustPass(w.p)
	if live := w.live(); len(live) > 0 {
		w.t.Fatalf("the pass left %v: %v", live, w.p.observed().Kept)
	}
	return w.own.Load(), w.copies.disk.frames.Load()
}

// The frames that a pass reads do not become more with the history.
func TestAPassReadsWhatIsNew(t *testing.T) {
	w := newMarksWorld(t, 87300)
	var early [2]int64
	for n := range 60 {
		w.round(8)
		own, copies := w.passReads()
		switch {
		case n == 9:
			early = [2]int64{own, copies}
		case n > 9 && (own > early[0]+16 || copies > early[1]+32): // where the marks lie differs a little
			t.Fatalf("pass %d reads %d frames of A's journal and %d of the copies, and pass 9 read %v", n, own, copies, early)
		case n == 59:
			t.Logf("pass 9 read %v frames and pass 59 [%d %d], of %d in A's journal", early, own, copies, w.closureOfA().serial.Next()-1)
		}
	}
	w.holds(w.newest(), w.everyClaim())
}

// Every manifest is that of the whole streams, wherever the marks lie, also after a pass that
// published nothing, after a turn that left the claims and with a new producer.
func TestAPassFromAMarkGivesTheSameManifest(t *testing.T) {
	for _, every := range []uint64{1, 3, 8, 50} {
		w := newMarksWorld(t, 87310+every)
		seen := streamsSeen{every: every, again: 5}
		w.p.seen = seen
		for n := range 24 {
			w.round(8)
			pass := func() { w.wholeStreams(func() { w.mustPass(w.p) }) }
			switch {
			case n%6 == 2: // it reads, and cannot write
				fail := func(string) error { return errInjected }
				w.disk.step.Store(&fail)
				if err := w.p.pass(t.Context()); !errors.Is(err, errInjected) {
					t.Fatal(err)
				}
				w.disk.step.Store(nil)
			case n%6 == 4:
				w.without(pass)
				if len(w.live()) == 0 {
					t.Fatal("no claim is left")
				}
			case n == 15:
				w.again()
				w.p.seen = seen
				pass()
			default:
				pass()
			}
		}
		w.mustPass(w.p)
		w.keeps("the last pass")
		w.holds(w.newest(), w.everyClaim())
	}
}

// damageFrame changes one frame of the copy of node i's stream; mend gives it back.
func (w *marksWorld) damageFrame(i int, sequence string) (mend func()) {
	w.t.Helper()
	disk, origin := w.copies.disk.Simulator, w.nodes[i].launch.Node.String()
	change := func() {
		spared := map[string]string{}
		for name, data := range diskFiles(w.t, disk) {
			if !strings.Contains(name, origin) || !strings.HasSuffix(name, sequence+".hfsn") {
				spared[name] = data
			}
		}
		if n := damage(w.t, disk, ".hfsn", spared); n != 1 {
			w.t.Fatalf("%d frames changed", n)
		}
	}
	change()
	return change // the same bit again
}

// An old frame that the disk damages later is found by one of the next passes. That one and
// those after it fail and retire nothing, the status names the copy, and it ends with the damage.
func TestAnOldFrameIsReadAgain(t *testing.T) {
	w := newMarksWorld(t, 87320)
	past := func() bool { // the frame to damage was just read again
		for stream, s := range w.p.seen.streams {
			if stream.Origin == w.nodes[roleC].launch.Node && s.at.Sequence > 3 {
				return true
			}
		}
		return false
	}
	for n := 0; n < 12 || !past(); n++ {
		w.round(8)
		w.passReads()
	}
	mend := w.damageFrame(roleC, "0000000003")
	passes := 0
	for ; ; passes++ {
		if passes == 40 {
			t.Fatal("nobody found it")
		}
		w.round(8)
		if err := w.p.pass(t.Context()); err != nil {
			t.Log(err)
			break
		}
	}
	if passes == 0 {
		t.Fatal("this pass read the oldest frames, so the test shows nothing: ", w.p.observed().Err)
	}
	live := len(w.live())
	if state, _, refused := w.status(); state != "WARNING(one-disk)" || len(refused) != 1 || !strings.Contains(refused[0], w.nodes[roleC].launch.Node.String()) || live != 8 {
		t.Fatal(state, refused, live)
	}
	if w.p.pass(t.Context()) == nil || len(w.live()) != live {
		t.Fatal("the next pass passed it over")
	}
	mend()
	w.mustPass(w.p)
	w.keeps("mended")
	if state, _, refused := w.status(); state != "OK" {
		t.Fatal(state, refused)
	}
	t.Logf("found after %d passes", passes)
}

// The status says since when all old frames were read, not when the last pass began.
func TestStatusSaysWhenTheOldFramesWereRead(t *testing.T) {
	w := newMarksWorld(t, 87330)
	w.p.seen.again = 40
	r := &w.nodes[roleA].r.retired
	for range 12 {
		w.round(8)
		w.passReads()
	}
	at, moved := r.read, 0
	for range 30 {
		w.round(8)
		w.passReads()
		if r.read.Before(at) {
			t.Fatal("it went back")
		}
		if r.read.After(at) {
			at, moved = r.read, moved+1
		}
	}
	if moved == 0 || moved > 15 {
		t.Fatalf("it moved in %d of 30 passes, each of which reads a small part", moved)
	}
}

// A mark whose frame cannot be read, or a stream that begins elsewhere, does not count: then
// the whole stream is read, and says itself what it lacks.
func TestAMarkThatDoesNotHoldIsNotUsed(t *testing.T) {
	for name, change := range map[string]func(*streamSeen){
		"another frame":     func(s *streamSeen) { s.marks[len(s.marks)-1].last.SHA256[0]++; s.marks = s.marks[len(s.marks)-1:] },
		"another beginning": func(s *streamSeen) { s.first++ },
		"none before it":    func(s *streamSeen) { s.marks = nil },
	} {
		t.Run(name, func(t *testing.T) {
			w := newMarksWorld(t, 87340)
			for range 8 {
				w.round(8)
				w.passReads()
			}
			for _, s := range w.p.seen.streams {
				if len(s.marks) == 0 {
					t.Fatal("no marks")
				}
				change(s)
			}
			w.round(8)
			own, copies := w.passReads()
			if own < int64(w.closureOfA().serial.Next())-1 || copies < int64(w.closureOfA().serial.Next())/2 {
				t.Fatalf("%d and %d frames were read", own, copies)
			}
			w.round(8)
			if again, _ := w.passReads(); again > own/2 {
				t.Fatalf("the pass after it read %d frames", again)
			}
		})
	}
}

// The limit of a stream counts what was read earlier.
func TestTheLimitOfAStreamCountsAllOfIt(t *testing.T) {
	for _, own := range []bool{true, false} {
		w := newMarksWorld(t, 87350)
		for range 8 {
			w.round(8)
			w.passReads()
		}
		mine := w.closureOfA().serial.Stream()
		for stream, s := range w.p.seen.streams {
			if (stream == mine) != own {
				continue
			}
			for i := range s.marks {
				s.marks[i].bytes = maxSnapshotOwnBytes - 100
			}
		}
		w.round(8)
		want := map[bool]string{true: "it exceeds", false: "the copies exceed"}[own]
		if err := w.p.pass(t.Context()); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatal(err)
		}
	}
}

// The floor of C's return is the same from a mark as from the first frame: its digest is that
// of C's journal up to there, also with a return below it.
func TestFloorFromAMark(t *testing.T) {
	w, f := newReturnMount(t, 87360, 0)
	w.p.seen = streamsSeen{every: 5, again: 3}
	last := uint64(0)
	for i := range 80 {
		w.writesSynced(f, "data")
		if i%8 != 7 {
			continue
		}
		if err := w.round(); err != nil {
			t.Fatal(err)
		}
		b := w.floor()
		if b == nil || b.Floor.Slot <= last {
			t.Fatalf("change %d: %+v after slot %d", i, b, last)
		}
		last = b.Floor.Slot
		var sums []record.Hash
		for _, raw := range w.copies.journal(roleC)[:b.Floor.Through] {
			ref, err := record.NormalReference(raw)
			if err != nil {
				t.Fatal(err)
			}
			sums = append(sums, ref.SHA256)
		}
		if b.Floor.Prefix != recovery.PrefixDigest(sums) || b.Floor.Last.SHA256 != sums[len(sums)-1] {
			t.Fatalf("change %d: another digest up to %d", i, b.Floor.Through)
		}
	}
}
