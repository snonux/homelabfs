package normalnode

import (
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of r15 slice 4d-4d, first part (d43f84c9), my own attacks. Report:
// REVIEW-r15-4d4d-look.md.

// lookTraffic counts the envelopes between A and B from now on.
func (r *runWorld) lookTraffic() func() int {
	var mu sync.Mutex
	n := 0
	a, b := r.nodes[roleA].launch.Node, r.nodes[roleB].launch.Node
	r.net.lose = func(f transport.Frame) bool {
		if f.Source == a && f.Destination == b || f.Source == b && f.Destination == a {
			mu.Lock()
			n++
			mu.Unlock()
		}
		return false
	}
	return func() int {
		mu.Lock()
		defer mu.Unlock()
		return n
	}
}

// The hang "carriers did not settle" by reasoning: the carriers settle only if the nodes
// stop talking. A recovery seals B's phase role while A may still live (a takeover; in the
// power tests A's old carrier lives until its node is booted). If A answered each word of a
// B that is sealed or lost with something that B answers with its word again, the two would
// talk for ever: no test would settle, and in the product both workers would spin. This
// counts what goes between A and B after B was sealed or lost, in a run and beside a write
// that B lacks, while A is driven: it must come to an end.
func TestLook4d4dASealedBAndALivingADoNotTalkForEver(t *testing.T) {
	for _, how := range []string{"sealed", "lost"} {
		for _, inRun := range []bool{false, true} {
			t.Run(how+map[bool]string{false: ", idle", true: ", in a run"}[inRun], func(t *testing.T) {
				r := newRunWorld(t, 100)
				r.ready()
				r.create("three") // B lacks its certificate
				a, cl := r.nodes[roleA].r, r.closure()
				if inRun {
					r.net.lose = func(f transport.Frame) bool { return r.lookBetweenAB(f) && f.Source == r.nodes[roleB].launch.Node }
					_ = r.rename(1, "one", "two")
					cl.drive(t.Context())
					r.net.settle()
				}
				count := r.lookTraffic()
				b := r.nodes[roleB].r
				p := b.roles.partners.kept[b.hash]
				if how == "sealed" {
					if _, err := b.roles.partners.Seal(a.hash); err != nil {
						t.Fatal(err)
					}
				} else if err := p.Locked(t.Context(), func() error { p.Phases().Lose(); return nil }); err != nil {
					t.Fatal(err)
				}
				r.net.carriers[roleB].TellOrder()
				seen, quiet := -1, 0
				for deadline := time.Now().Add(20 * time.Second); quiet < 5; {
					if time.Now().After(deadline) {
						t.Fatalf("A and a %s B still talk after %d envelopes", how, count())
					}
					cl.drive(t.Context())
					_ = cl.checkHolder(time.Now, time.Hour)
					time.Sleep(2 * time.Millisecond)
					if now := count(); now == seen {
						quiet++
					} else {
						seen, quiet = now, 0
					}
				}
				r.net.settle()
				t.Logf("%d envelopes, then quiet; runs blocked: %v", count(), cl.machine.RunsBlocked())
			})
		}
	}
}

// The mutant "trimmed goes on", properly. A recovery reads a journal from its first frame;
// one whose beginning was trimmed has lost grants, and with them serials and maybe answered
// transactions. This reads a journal that the real trim has cut, as the recovery reads a
// sealed disk. Without the check in diskLook.frames the read gives the rest of the journal
// and no error (tried with the check taken out, in the working tree only: this test fails).
func TestLook4d4dARecoveryDoesNotReadATrimmedJournal(t *testing.T) {
	f := newGCFixture(t, 8, 7)
	stream := deliveryStream(id(2))
	look := func() ([][]byte, string, error) {
		l := &diskLook{root: f.disk, node: stream.Origin}
		return l.frames(t.Context(), stream, gcLimits)
	}
	whole, cut, err := look()
	if err != nil || cut != "" || len(whole) != 8 {
		t.Fatalf("before the trim: %d frames, cut %q, %v", len(whole), cut, err)
	}
	n := f.start(t)
	waitGC(t, n, func(o RetentionObservation) bool { return o.Trims == 1 })
	rest, cut, err := look()
	if !errors.Is(err, fsapi.Unsupported) || !strings.Contains(err.Error(), "was trimmed") || cut != "" {
		t.Fatalf("after the trim: %d frames, cut %q, %v", len(rest), cut, err)
	}
	if len(rest) != 0 {
		t.Fatalf("the read of a trimmed journal hands out %d frames", len(rest))
	}
}

// lookLastFrame is lastFrame, or "" if A has no journal under its last authority.
func (w *powerWorld) lookLastFrame() string {
	w.t.Helper()
	hash, err := record.NormalAuthorityHash(w.lineage[len(w.lineage)-1])
	if err != nil {
		w.t.Fatal(err)
	}
	l := &diskLook{root: w.disks[roleA], node: w.nodes[roleA].launch.Node, authorities: w.lineage}
	if err := l.walk(w.t.Context()); err != nil {
		w.t.Fatal(err)
	}
	if len(l.streams[hash]) == 0 {
		return ""
	}
	return w.lastFrame()
}

// lookCutEnd cuts A's newest frame off after n bytes, as a write that the power ended.
// False: A has no frame.
func (w *powerWorld) lookCutEnd(n int64) bool {
	w.t.Helper()
	name := w.lookLastFrame()
	if name == "" {
		return false
	}
	f, err := w.disks[roleA].Open(w.t.Context(), name, os.O_RDWR, 0)
	if err != nil {
		w.t.Fatal(err)
	}
	if err := errors.Join(f.Truncate(w.t.Context(), n), f.Sync(w.t.Context()), f.Close()); err != nil {
		w.t.Fatal(err)
	}
	return true
}

// lookHighest is the highest serial under the last authority that frames speak of.
func (w *powerWorld) lookHighest(frames [][]byte) uint64 {
	w.t.Helper()
	hash, err := record.NormalAuthorityHash(w.lineage[len(w.lineage)-1])
	if err != nil {
		w.t.Fatal(err)
	}
	highest := map[record.Hash]uint64{}
	for _, raw := range frames {
		if err := raise(highest, raw); err != nil {
			w.t.Fatal(err)
		}
	}
	return highest[hash]
}

// The mutant "copies unread", properly. The serials of a successor go on behind every one
// that was given out. A's disk has them all, unless its end was cut off: then the recovery
// goes on only with B's copy, and only that copy may speak of the last serial. So A is cut
// at each message of a run, its newest frame is cut off, and the successor must begin behind
// the highest serial that B's copy speaks of, and do the client's work once.
func TestLook4d4dTheSerialsGoOnBehindWhatOnlyBsCopyHas(t *testing.T) {
	onlyB, refused, went := 0, 0, 0
	for at := 1; ; at++ {
		w := newPowerWorld(t, 101, vfs.Lose)
		w.cutAtMessage(at)
		if w.begin() && w.work(1) {
			break
		}
		w.net.lose = nil
		w.cut(false)
		if !w.lookCutEnd(100) {
			w.finish()
			continue
		}
		var copied [][]byte
		for _, c := range w.sealed {
			copied = append(copied, c.Frames...)
		}
		inCopy := w.lookHighest(copied)
		e, err := w.evidence(t.Context(), w.authority)
		if err != nil {
			t.Fatal(err)
		}
		a := w.nodes[roleA].r
		highest := map[record.Hash]uint64{}
		_, _, err = e.Disks[roleA].read(t.Context(), a.roles.cfg.Journals.(*SharedJournals).limits, w.authority, e, highest)
		if err != nil {
			t.Fatalf("message %d: A's disk: %v", at, err)
		}
		hash, _ := record.NormalAuthorityHash(w.lineage[len(w.lineage)-1])
		onDisk := highest[hash]
		w.lineage = append(w.lineage, w.authority)
		err = a.Install(w.authority)
		w.lineage = w.lineage[:len(w.lineage)-1]
		if err != nil {
			if !errors.Is(err, fsapi.Unavailable) || !errors.Is(err, ErrEarlierData) {
				t.Fatalf("message %d: %v", at, err)
			}
			refused++
			continue
		}
		base := a.roles.begins.base
		if inCopy > onDisk {
			onlyB++
		}
		if base < inCopy || base < onDisk {
			t.Fatalf("message %d: the successor goes on behind %d; A's disk speaks of serial %d and B's copy of %d", at, base, onDisk, inCopy)
		}
		w.finish()
		went++
	}
	t.Logf("%d recoveries went on, %d of them with a serial that only B's copy had; %d refused", went, onlyB, refused)
	// With one frame cut off no serial is in B's copy alone: A syncs the fragment, which has
	// the grant, before B hears of the choice. TestLook4d4dAnEndCutAtEachFrameOfTheJournal
	// loses more, and there the copies alone have serials.
}

// lookFrames are the frame files of A's own journal under its last authority, oldest first.
func (w *powerWorld) lookFrames() []string {
	w.t.Helper()
	last := w.lookLastFrame()
	if last == "" {
		return nil
	}
	dir := last[:strings.LastIndex(last, "/")]
	entries, err := readEntries(w.t.Context(), w.disks[roleA], dir)
	if err != nil {
		w.t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name, "s") {
			out = append(out, dir+"/"+e.Name)
		}
	}
	return out
}

// lookEdit changes one file of A's disk, durably.
func (w *powerWorld) lookEdit(name string, edit func(old []byte) []byte) {
	w.t.Helper()
	ctx := w.t.Context()
	f, err := w.disks[roleA].Open(ctx, name, os.O_RDWR, 0)
	if err != nil {
		w.t.Fatal(err)
	}
	info, err := f.(vfs.Statter).Stat(ctx)
	if err != nil {
		w.t.Fatal(err)
	}
	old := make([]byte, info.Size)
	if _, err := f.ReadAt(ctx, old, 0); err != nil && len(old) > 0 {
		w.t.Fatal(err)
	}
	now := edit(old)
	if err := f.Truncate(ctx, 0); err != nil {
		w.t.Fatal(err)
	}
	if len(now) > 0 {
		if _, err := f.WriteAt(ctx, now, 0); err != nil {
			w.t.Fatal(err)
		}
	}
	if err := errors.Join(f.Sync(ctx), f.Close()); err != nil {
		w.t.Fatal(err)
	}
}

// lookRecover installs the next authority on A after its disk was changed. If the recovery
// goes on, the serials must be behind all that B's copy speaks of, each answer that the
// client had must come again and each rename must be there once. It returns the refusal.
func (w *powerWorld) lookRecover(what string) error {
	w.t.Helper()
	var copied [][]byte
	for _, c := range w.sealed {
		copied = append(copied, c.Frames...)
	}
	inCopy := w.lookHighest(copied)
	a := w.nodes[roleA].r
	w.lineage = append(w.lineage, w.authority)
	err := a.Install(w.authority)
	w.lineage = w.lineage[:len(w.lineage)-1]
	if err != nil {
		if !errors.Is(err, fsapi.Unavailable) || !errors.Is(err, ErrEarlierData) || !errors.Is(a.Ready(), ErrNotReady) {
			w.t.Fatalf("%s: %v, ready %v", what, err, a.Ready())
		}
		return err
	}
	if base := a.roles.begins.base; base < inCopy {
		w.t.Fatalf("%s: the successor goes on behind %d, and B's copy speaks of serial %d", what, base, inCopy)
	}
	w.finish()
	return nil
}

// A cut-off end that is in truth the loss of more: A's journal ends in the beginning of
// frame k, and all behind it is gone, for each k. The disk cannot tell that from a write that
// the power ended, and B's copy lets the recovery go on. Then nothing that the client was
// told may be gone or changed. And the same without the loss behind it, which is damage in
// the middle: that is refused each time.
func TestLook4d4dAnEndCutAtEachFrameOfTheJournal(t *testing.T) {
	for _, middle := range []bool{false, true} {
		t.Run(map[bool]string{false: "the rest gone", true: "the rest there"}[middle], func(t *testing.T) {
			went, refused, said := 0, 0, map[string]bool{}
			for k := 0; ; k++ {
				w := newPowerWorld(t, 102, vfs.Lose)
				if !w.begin() || !w.work(2) {
					t.Fatal("dark")
				}
				w.cut(false)
				files := w.lookFrames()
				if k >= len(files) || middle && k == len(files)-1 {
					break
				}
				w.lookEdit(files[k], func(old []byte) []byte { return old[:min(100, len(old))] })
				if !middle {
					for _, name := range files[k+1:] {
						if err := w.disks[roleA].Unlink(t.Context(), name); err != nil {
							t.Fatal(err)
						}
					}
					if err := w.disks[roleA].SyncDir(t.Context(), files[k][:strings.LastIndex(files[k], "/")]); err != nil {
						t.Fatal(err)
					}
				}
				err := w.lookRecover("frame " + files[k][strings.LastIndex(files[k], "/")+1:])
				switch {
				case err != nil:
					refused++
					if text := err.Error(); !said[text] && len(said) < 6 {
						said[text] = true
						t.Logf("frame %d of %d: %v", k+1, len(files), err)
					}
				case middle:
					t.Fatalf("frame %d of %d is cut off, the frames behind it are there, and the recovery goes on", k+1, len(files))
				default:
					went++
					t.Logf("frame %d of %d cut and the rest gone: the recovery went on, with every answer as it was", k+1, len(files))
				}
			}
			t.Logf("%d recoveries went on, %d refused", went, refused)
		})
	}
}

// A damaged frame taken for a cut one. A's newest frame is changed in ways that a power cut
// does not leave: a wrong byte at its end, in its middle, in its first bytes, its end made
// zeros, a byte more. B's copy is there, which opens the way for a cut-off end. If the
// recovery goes on, nothing that the client was told may be gone.
func TestLook4d4dADamagedFrameAtTheEnd(t *testing.T) {
	for _, x := range []struct {
		name string
		edit func([]byte) []byte
	}{
		{"the last byte is wrong", func(b []byte) []byte { b[len(b)-1] ^= 0x40; return b }},
		{"a byte in the middle is wrong", func(b []byte) []byte { b[len(b)/2] ^= 0x40; return b }},
		{"the fifth byte is wrong", func(b []byte) []byte { b[4] ^= 0x40; return b }},
		{"the second half is zeros", func(b []byte) []byte { clear(b[len(b)/2:]); return b }},
		{"all but 100 bytes are zeros", func(b []byte) []byte { clear(b[100:]); return b }},
		{"all zeros", func(b []byte) []byte { clear(b); return b }},
		{"a byte more", func(b []byte) []byte { return append(b, 0) }},
		{"the last byte is gone", func(b []byte) []byte { return b[:len(b)-1] }},
		{"empty", func([]byte) []byte { return nil }},
		{"one byte", func(b []byte) []byte { return b[:1] }},
		{"cut, and a wrong byte in what is left", func(b []byte) []byte { b[50] ^= 0x40; return b[:100] }},
	} {
		t.Run(x.name, func(t *testing.T) {
			w := newPowerWorld(t, 103, vfs.Lose)
			if !w.begin() || !w.work(2) {
				t.Fatal("dark")
			}
			w.cut(false)
			w.lookEdit(w.lastFrame(), x.edit)
			if err := w.lookRecover(x.name); err != nil {
				t.Logf("refused: %v", err)
			} else {
				t.Log("the recovery went on, with every answer as it was")
			}
		})
	}
}

// B's copy opens the way for a cut-off end of A's journal (sealedDisk.read). So a copy that
// is not the one of B's launch under that authority for A's node must not: one of another
// launch of B, of a third node, for another node's journal, of another epoch. Each has the
// right hash where it can. B lost its RAM with A, so no true copy exists.
func TestLook4d4dACopyThatIsNotBsDoesNotOpenACutEnd(t *testing.T) {
	type world struct {
		*powerWorld
		hash   record.Hash
		a, b   record.Launch // of the authority whose end is cut
		bLater record.Launch
		first  []origintxn.Equivalent // true copies of the authority before it
	}
	for _, x := range []struct {
		name string
		copy func(w *world) origintxn.Equivalent
	}{
		{"of B's next launch", func(w *world) origintxn.Equivalent {
			return origintxn.Equivalent{Authority: w.hash, Holder: w.bLater, Missing: w.a.Node}
		}},
		{"of the third node", func(w *world) origintxn.Equivalent {
			return origintxn.Equivalent{Authority: w.hash, Holder: w.nodes[roleC].launch, Missing: w.a.Node}
		}},
		{"of A itself", func(w *world) origintxn.Equivalent {
			return origintxn.Equivalent{Authority: w.hash, Holder: w.a, Missing: w.a.Node}
		}},
		{"for B's journal", func(w *world) origintxn.Equivalent {
			return origintxn.Equivalent{Authority: w.hash, Holder: w.a, Missing: w.b.Node}
		}},
		{"of the epoch before", func(w *world) origintxn.Equivalent { return w.first[0] }},
		{"of the epoch before, under this hash", func(w *world) origintxn.Equivalent {
			c := w.first[0]
			c.Authority = w.hash
			return c
		}},
	} {
		t.Run(x.name, func(t *testing.T) {
			w := &world{powerWorld: newPowerWorld(t, 104, vfs.Lose)}
			if !w.begin() || !w.work(1) {
				t.Fatal("dark")
			}
			w.cut(false) // B lives and seals: a true copy of the first epoch
			w.first = slices.Clone(w.sealed)
			if len(w.first) != 1 || !w.begin() || !w.work(2) {
				t.Fatalf("%d copies", len(w.first))
			}
			w.a, w.b = w.nodes[roleA].launch, w.nodes[roleB].launch
			var err error
			if w.hash, err = record.NormalAuthorityHash(w.authority); err != nil {
				t.Fatal(err)
			}
			w.cut(true)
			w.bLater = w.nodes[roleB].launch
			w.lookCutEnd(100)
			w.hide = func(e *runEvidence) { e.Copies = append(e.Copies, x.copy(w)) }
			a := w.nodes[roleA].r
			w.lineage = append(w.lineage, w.authority)
			err = a.Install(w.authority)
			w.lineage = w.lineage[:len(w.lineage)-1]
			if err == nil || !errors.Is(err, ErrEarlierData) || !errors.Is(a.Ready(), ErrNotReady) {
				t.Fatalf("the recovery goes on over a cut end with a copy %s: %v", x.name, err)
			}
			t.Log(lookShort(err))
		})
	}
}

// lookShort is the end of a refusal, where its reason is.
func lookShort(err error) string {
	s := err.Error()
	if i := strings.LastIndex(s, "\n"); i >= 0 {
		s = s[i+1:] // begin joins the refusal of the earlier data and the reason of the recovery
	}
	if len(s) > 700 {
		s = "..." + s[len(s)-700:]
	}
	return s
}

// B's copy is older than A's journal: B is sealed while A lives and does not
// hear of it, and A goes on with a request that it can write but never select. The client hears nothing of it. After the
// recovery the request gets one answer, which stays, and the rename is there once.
func TestLook4d4dBsCopyIsOlderThanAsJournal(t *testing.T) {
	w := newPowerWorld(t, 105, vfs.Lose)
	if !w.begin() || !w.work(1) {
		t.Fatal("dark")
	}
	hash, err := record.NormalAuthorityHash(w.authority)
	if err != nil {
		t.Fatal(err)
	}
	bNode := w.nodes[roleB].launch.Node
	w.net.lose = func(f transport.Frame) bool { return f.Source == bNode } // A does not hear of the seal
	if _, err := w.nodes[roleB].r.roles.partners.Seal(hash); err != nil {
		t.Fatal(err)
	}
	before := len(w.lookFrames())
	c := w.rename(2, script[1][0], script[1][1])
	w.asked = append(w.asked, asked{2, 1})
	cl := w.closure()
	for i := 0; i < 20; i++ {
		cl.drive(t.Context())
		_ = cl.checkHolder(time.Now, time.Hour)
		w.net.settle()
	}
	select {
	case <-c.Done():
		out, err := c.Wait(t.Context())
		if err != nil || out.State == fsapi.Committed {
			t.Fatalf("a write beside a sealed B: %+v, %v", out, err)
		}
		t.Logf("beside the sealed B the client heard %+v", out)
		if out.Claimed {
			w.told[2] = out // else the request was not taken, and the client asks again
		}
	default:
		t.Log("beside the sealed B the client heard nothing")
	}
	wrote := len(w.lookFrames()) - before
	if t.Logf("A wrote %d frames after B was sealed", wrote); wrote == 0 {
		t.Fatal("A wrote nothing behind B's copy, so the copy is not older")
	}
	w.net.lose = nil
	w.cut(false)
	w.finish()
	t.Logf("after the recovery: request 2 %+v, %d aborted", w.told[2], w.aborts)
	w.cut(true) // and once more, from the disks alone
	w.finish()
}
