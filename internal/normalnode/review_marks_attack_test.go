package normalnode

import (
	"os"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of 8r3. The copies share one limit. That of B did not grow since its last mark; that of C did, so
// that both together are over the limit. A reading of the whole streams refuses that.
func TestReviewTheLimitOverAStreamWithoutNewFrames(t *testing.T) {
	for _, silent := range []int{roleB, roleC} {
		w := newMarksWorld(t, 87700)
		w.p.seen.every = 1
		for range 3 {
			w.round(8)
			w.passReads()
		}
		talks := roleB + roleC - silent
		w.done(talks, writeOf(w))
		w.net.settle()
		w.copies.feedAll()
		w.mustPass(w.p) // not due: one slot
		for stream, s := range w.p.seen.streams {
			n := 0
			switch stream.Origin {
			case w.nodes[silent].launch.Node:
				n = maxSnapshotOwnBytes / 2
			case w.nodes[talks].launch.Node:
				n = maxSnapshotOwnBytes/2 + 1
			}
			for i := range s.marks {
				s.marks[i].bytes += n
			}
		}
		for range 7 {
			w.done(talks, writeOf(w))
		}
		w.net.settle()
		w.copies.feedAll()
		err := w.p.pass(t.Context())
		t.Logf("silent %d: %v", silent, err)
		if err == nil || !strings.Contains(err.Error(), "the copies exceed") {
			t.Errorf("silent %d: more than the limit passes: %v", silent, err)
		}
	}
}

// Claims stay for a while (A's copies are not released), and the cut goes on. Once the window of marks is past the
// oldest claim, each pass reads the whole history again.
func TestReviewPinnedBeforeTheWindow(t *testing.T) {
	for _, every := range []uint64{1, 8} { // a window of 32 and of 256 frames
		w := newMarksWorld(t, 87710)
		w.p.seen = streamsSeen{every: every, again: 4}
		for range 30 {
			w.round(8)
			w.passReads()
		}
		all := func() int64 { return int64(w.closureOfA().serial.Next()) - 1 }
		normal, _ := w.passReads2(false)
		t.Logf("every %d: a pass with nothing left reads %d of %d", every, normal, all())
		for i := range 5 {
			w.round(8)
			own, copies := w.passReads2(true)
			t.Logf("every %d, pass %d with claims left: %d claims, reads %d of %d own frames, and %d of the copies", every, i, len(w.live()), own, all(), copies)
			if own > all()*2/3 {
				t.Errorf("every %d, pass %d reads all: %d of %d", every, i, own, all())
			}
		}
	}
}

func (w *marksWorld) passReads2(stay bool) (own, copies int64) {
	w.own.Store(0)
	w.copies.disk.frames.Store(0)
	if stay {
		w.without(func() { w.mustPass(w.p) })
	} else {
		w.mustPass(w.p)
	}
	return w.own.Load(), w.copies.disk.frames.Load()
}

// An old frame of A's copy of C's stream is another valid one now. Is that found, and what does the floor say?
func TestReviewAnotherValidOldFrame(t *testing.T) {
	w, f := newReturnMount(t, 87720, 0)
	w.p.seen = streamsSeen{every: 5, again: 64}
	for i := range 40 {
		w.writesSynced(f, "data")
		if i%8 == 7 {
			if err := w.round(); err != nil {
				t.Fatal(err)
			}
		}
	}
	raw := w.copies.journal(roleC)[2]
	r, err := record.DecodeNormal(raw)
	if err != nil {
		t.Fatal(err)
	}
	r.Observed.Seconds++
	other, err := record.EncodeNormal(r)
	if err != nil || len(other) != len(raw) {
		t.Fatal(err, len(other), len(raw))
	}
	name := w.copies.copyFile(3)
	h, err := w.copies.disk.Simulator.Open(t.Context(), name, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.WriteAt(t.Context(), other, 0); err != nil {
		t.Fatal(err)
	}
	_ = h.Close()
	for i := range 160 {
		w.writesSynced(f, "data")
		if i%8 == 7 {
			w.net.settle()
			for _, frame := range w.copies.journal(roleC)[len(w.copies.journal(roleC))-60:] {
				if _, err := w.copies.rcv.Ingest(t.Context(), w.nodes[roleC].launch.Node, frame); err != nil {
					t.Log(err)
					break
				}
			}
			if err := w.closureOfA().releasePublished(); err != nil {
				t.Fatal(err)
			}
			if err := w.p.pass(t.Context()); err != nil {
				t.Log("found: ", err)
				return
			}
		}
	}
	w.writesSynced(f, "data")
	w.net.settle()
	for _, frame := range w.copies.journal(roleC)[len(w.copies.journal(roleC))-60:] {
		if _, err := w.copies.rcv.Ingest(t.Context(), w.nodes[roleC].launch.Node, frame); err != nil {
			t.Fatal(err)
		}
	}
	whole, err := reviewMarksRead(t, w.p, w.closureOfA(), false, &streamsSeen{})
	if err != nil {
		t.Fatal(err)
	}
	marked, err := reviewMarksRead(t, w.p, w.closureOfA(), false, &w.p.seen)
	if err != nil {
		t.Fatal(err)
	}
	t.Errorf("nobody found it in 20 passes; the same floor as from the whole copy: %v", whole.floor == marked.floor)
}

func writeOf(w *marksWorld) fsapi.Command {
	return fsapi.Command{Operation: fsapi.Write, Object: w.file, Data: []byte("data")}
}

// The successor of C stages the open slot itself, so the floor of the next checkpoint has C's report below it. An
// earlier reading had that report already, and the next one begins behind it.
func TestReviewFloorOverAReportThatWasReadBefore(t *testing.T) {
	compared := 0
	for k := range int64(14) {
		for _, early := range []bool{false, true} {
			w, f := newReturnMount(t, 87730+uint64(k), 11)
			w.p.slots = 1
			w.p.seen = streamsSeen{every: 1, again: 3}
			w.net.settle()
			if err := w.copies.feed(roleC, nil); err != nil {
				t.Fatal(err)
			}
			w.mustPass(w.p)
			w.stopsAt(k+1, fsapi.Command{Operation: fsapi.Write, Object: f, Data: []byte("open")}, true)
			o := w.returns(nil)
			whole := w.reviewWhole()
			if !o.seal(o.tail) {
				t.Fatal("no seal")
			}
			report := o.s.Reports[0]
			node := w.nodes[roleC].launch.Node
			unstaged := o.ticket.Unstaged() != nil
			if !unstaged {
				continue
			}
			at := report.Ref.Sequence + 1
			open := o.stage(o.ticket.Unstaged(), at, o.x.successor)
			choice := o.choice(open, 2, at+1, o.x.successor)
			if err := o.ticket.applyPublished(t.Context(), o.x, report.Raw, [][]byte{open.Fragment, choice}, false); err != nil {
				t.Fatal(err)
			}
			if early {
				if _, err := w.copies.rcv.Ingest(t.Context(), node, report.Raw); err != nil {
					t.Fatal(err)
				}
				if _, err := reviewMarksRead(t, w.p, w.closureOfA(), true, &w.p.seen); err != nil {
					t.Fatal(err)
				}
				seen := w.p.seen.streams[report.Ref.Stream]
				if last := seen.marks[len(seen.marks)-1].last; !seen.reports[report.Ref] || last != report.Ref {
					t.Fatalf("the report was not read: %v", last)
				}
			}
			result := o.result(open, choice, at+2, o.x.successor)
			if err := o.ticket.finish(t.Context(), result); err != nil {
				t.Fatal(err)
			}
			scan := recovery.Scan{Frames: whole}
			for _, raw := range [][]byte{report.Raw, open.Fragment, choice, result} {
				scan.Frames = append(scan.Frames, frameOf(t, raw))
			}
			for _, fr := range scan.Frames {
				if _, err := w.copies.rcv.Ingest(t.Context(), node, fr.Raw); err != nil {
					t.Fatal(err)
				}
			}
			if err := w.closureOfA().releasePublished(); err != nil {
				t.Fatal(err)
			}
			before := w.floor()
			reviewSame(t, "behind the return", w.p, w.closureOfA(), false, false)
			w.mustPass(w.p)
			b := w.floor()
			if b == before || b.Floor.Through < report.Ref.Sequence {
				t.Fatalf("message %d, early %v: the floor is at %d, the report at %d", k+1, early, b.Floor.Through, report.Ref.Sequence)
			}
			reviewAbove(t, scan.Frames, &b.Floor)
			compared++
		}
	}
	if compared == 0 {
		t.Fatal("nothing compared")
	}
	t.Log(compared)
}

// One read of the mark's frame fails. Then the pass reads the whole stream, which fails too if the disk
// is still slow there, and nothing is remembered any more: the next good pass reads the whole history.
func TestReviewAHiccupAtTheMark(t *testing.T) {
	w := newMarksWorld(t, 87740)
	stream := w.copies.streamOfC()
	for range 20 {
		w.round(8)
		w.passReads()
	}
	lost := 0
	for i := range 6 {
		w.round(8)
		marks := w.p.seen.streams[stream].marks
		at := marks[len(marks)-1-i].last.Sequence
		w.copies.disk.seq.Store(at)
		w.copies.disk.failRead.Store(true)
		err := w.p.pass(t.Context())
		w.copies.disk.failRead.Store(false)
		w.copies.disk.seq.Store(0)
		gone := len(w.p.seen.streams) < 3
		_, copies := w.passReads()
		t.Logf("frame %d fails: %v; forgotten: %v; the next pass reads %d of the copies, of %d frames of C", at, err != nil, gone, copies, len(w.copies.journal(roleC)))
		if gone {
			lost++
		}
		w.round(8)
		w.passReads()
	}
	if lost > 0 {
		t.Errorf("one failed read made the producer forget the stream, %d times", lost)
	}
}

// The store's disk is full or broken for a while. The view takes no more changes, but syncs go on and leave frames behind
// the last good checkpoint. Once these are more than the window of marks, each pass reads the whole history.
func TestReviewSyncsWhileNoCheckpointIsWritten(t *testing.T) {
	w, f := newReturnMount(t, 87750, 0)
	w.p.slots = 1
	w.p.seen = streamsSeen{every: 1, again: 3} // a window of 32 frames
	for range 20 {
		for range 8 {
			w.writesSynced(f, "data")
		}
		if err := w.round(); err != nil {
			t.Fatal(err)
		}
	}
	base := len(w.copies.journal(roleC))
	w.writesSynced(f, "due")
	fail := func(string) error { return errInjected }
	w.disk.step.Store(&fail)
	for i := range 8 {
		for range 15 {
			w.ok(fsapi.Command{Operation: fsapi.Sync, Object: f, Durability: fsapi.FileDurability})
		}
		w.net.settle()
		have := w.copies.journal(roleC)
		for _, raw := range have[max(0, len(have)-20):] {
			if _, err := w.copies.rcv.Ingest(t.Context(), w.nodes[roleC].launch.Node, raw); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.closureOfA().releasePublished(); err != nil {
			t.Fatal(err)
		}
		w.copies.disk.frames.Store(0)
		if err := w.p.pass(t.Context()); err == nil {
			t.Fatal("it writes")
		}
		reads, since := w.copies.disk.frames.Load(), len(have)-base
		t.Logf("pass %d reads %d of C's %d frames; %d are behind the last checkpoint", i, reads, len(have), since)
		if reads > int64(since)+100 { // of the old ones twice what the pass before took is read again
			t.Errorf("pass %d reads the history: %d frames, and %d are new", i, reads, since)
		}
	}
}

// An old frame is gone from A's copy, or damaged in A's own journal. The rereading gets there, and then no pass goes through.
func TestReviewAnOldFrameIsGone(t *testing.T) {
	for _, own := range []bool{false, true} {
		w := newMarksWorld(t, 87760)
		w.p.seen.again = 64 // more than a round adds, else see TestReviewLoadOutrunTheRereading
		for range 12 {
			w.round(8)
			w.passReads()
		}
		if !own {
			w.copies.drops(3, 3)
		} else {
			disk := w.disks[roleA].(*vfs.Simulator)
			spared := map[string]string{}
			for name, data := range diskFiles(t, disk) {
				if !strings.Contains(name, w.nodes[roleA].launch.Node.String()) || !strings.HasSuffix(name, "0000000003.hfsn") {
					spared[name] = data
				}
			}
			if n := damage(t, disk, ".hfsn", spared); n != 1 {
				t.Fatalf("%d frames damaged", n)
			}
		}
		passes := 0
		for ; ; passes++ {
			if passes == 60 {
				t.Fatalf("own %v: nobody found it", own)
			}
			w.round(8)
			if err := w.p.pass(t.Context()); err != nil {
				t.Logf("own %v: found in pass %d: %v", own, passes, err)
				break
			}
		}
		live, k := len(w.live()), w.newest().serial()
		for range 5 {
			if err := w.p.pass(t.Context()); err == nil {
				t.Fatalf("own %v: a later pass goes through", own)
			}
		}
		if len(w.live()) != live || w.newest().serial() != k {
			t.Fatalf("own %v: %d claims, then %d; checkpoint %d, then %d", own, live, len(w.live()), k, w.newest().serial())
		}
	}
}

// With the real constants, and the limits of a lab mount with a large view (daemoncli/labmount.go: 256 claims): does the
// rereading of A's stream get through?
func TestReviewLoadOutrunTheRereading(t *testing.T) {
	for _, k := range [][2]int{{64, 120}} { // bytes of a write, writes between two passes
		size, slots := k[0], k[1]
		limits := ledgerLimits(8000)
		limits.MaxSnapshotBytes, limits.Versions, limits.Claims, limits.Identities, limits.Dependencies = 512<<10, 256, 256, 1024, 128
		c := newClientWorldLimited(t, 87770, ClientOptions{ReadTimeout: time.Second, HolderWait: testHolderWait, Retirement: true}, limits, rolls, func(rc *RoleConfig) { rc.Budget = reviewLargeBudget(t) })
		copies := copiesFor(c)
		copies.asInventory()
		w := &retireWorld{claimWorld: &claimWorld{clientWorld: c, disk: newStoreDisk(t, vfs.Config{})}, copies: copies, every: 16}
		w.p = w.producerAt(roleA, w.disk, 16)
		w.writes(roleB, "b")
		f := w.file(roleC, "file")
		if size > w.clients[roleC].limit {
			t.Fatal(w.clients[roleC].limit)
		}
		sent := 0
		mine := w.closureOfA().serial.Stream()
		ended, before, at := 0, time.Time{}, uint64(0)
		const passes = 10
		for n := range passes {
			for range slots {
				if r := w.done(roleC, fsapi.Command{Operation: fsapi.Write, Object: f, Data: make([]byte, size)}); r.Code != fsapi.OK {
					t.Fatal(size, n, r.Code)
				}
			}
			w.net.settle()
			if n == 0 {
				if err := w.copies.feed(roleB, nil); err != nil {
					t.Fatal(err)
				}
			}
			all := w.copies.journal(roleC)
			for _, raw := range all[sent:] {
				if _, err := w.copies.rcv.Ingest(t.Context(), w.nodes[roleC].launch.Node, raw); err != nil {
					t.Fatal(size, n, err)
				}
			}
			sent = len(all)
			if err := w.p.pass(t.Context()); err != nil {
				t.Logf("%d bytes, pass %d: %v", size, n, err)
				break
			}
			s := w.p.seen.streams[mine]
			if s.whole.After(before) {
				before, ended = s.whole, n
			}
			at = s.at.Sequence
			if n == passes-1 || n%3 == 2 {
				t.Logf("%d writes of %d bytes, pass %d: A's stream has %d frames, %d MiB at the last mark; reread up to %d, last whole rereading ended in pass %d", slots, size, n, w.closureOfA().serial.Next()-1, s.marks[max(0, len(s.marks)-1)].bytes>>20, at, ended)
			}
		}
		if ended < passes/2 {
			t.Errorf("%d writes of %d bytes a pass: no rereading of A's stream ended after pass %d", slots, size, ended)
		}
	}
}

func reviewLargeBudget(t *testing.T) *admission.Budget {
	t.Helper()
	config := admission.DefaultConfig()
	for _, class := range []admission.Class{admission.Memory, admission.Recovery} {
		pool := &config.Pools[class]
		for _, r := range []*admission.Resources{&pool.Global, &pool.PerPeer, &pool.PerVolume} {
			r.Bytes, r.OwnerRAM = 1<<30, 1<<30
		}
	}
	budget, err := admission.New(config)
	if err != nil {
		t.Fatal(err)
	}
	return budget
}
