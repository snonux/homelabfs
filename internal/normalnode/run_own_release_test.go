package normalnode

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/replication/memory"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// These are the tests of what B's ordinary role holds, when it lets go and what a seal gives
// (docs/spec/Transactions/08-one-order-own-writes.md, item 4; M1 of the review of 4d-4g part
// 1 and C62 of the review of ad5's 6f-2).

// bDisk stands for B's own receiver: it says whether B's copy of A's stream has frames.
type bDisk struct {
	mu    sync.Mutex
	has   bool
	asked [][]record.NormalRef
}

func (d *bDisk) holds(_ context.Context, frames []record.NormalRef) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.asked = append(d.asked, slices.Clone(frames))
	if !d.has {
		return fmt.Errorf("%w: B's copy ends before it", receiver.ErrNotYet)
	}
	return nil
}

func (d *bDisk) set(has bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.has = has
}

// ownReleaseWorld is a run world whose B has the release, over disk.
func ownReleaseWorld(t *testing.T, seed uint64) (*runWorld, *bDisk) {
	disk := &bDisk{}
	r := newRunWorldWith(t, seed, func(role int, c *RoleConfig) {
		if role == roleB {
			c.holds = disk.holds
		}
	})
	r.ready()
	return r, disk
}

// framesToB are the frames of A's own stream among what went to B: fragment, choice, result.
func framesToB(t *testing.T, toB [][]byte) (frames [][]byte) {
	t.Helper()
	for _, f := range toB {
		ref, err := record.NormalReference(f)
		if err != nil {
			t.Fatal(err)
		}
		switch ref.Kind {
		case record.NormalFragmentKind, record.NormalChoiceKind, record.NormalResultKind:
			frames = append(frames, f)
		}
	}
	if len(frames) != 3 {
		t.Fatalf("A sent B %d frames of its own", len(frames))
	}
	return frames
}

func among(frames [][]byte, frame []byte) bool {
	return slices.ContainsFunc(frames, func(f []byte) bool { return bytes.Equal(f, frame) })
}

// C62: a seal gives what B's ordinary role holds of an own write of A: its fragment, its
// choice and its result. Before, it gave the frames of the phase role alone, and a recovery
// found a result in A's journal whose choice the copy of its holder did not have.
func TestASealGivesWhatBsOrdinaryRoleHolds(t *testing.T) {
	r := newRunWorld(t, 161)
	r.ready()
	sent := r.data()
	if err := r.published(r.asks("own"), "own"); err != nil {
		t.Fatal(err)
	}
	toB, _ := sent()
	b := r.nodes[roleB].r
	sealed, err := b.roles.partners.Seal(b.hash)
	if err != nil {
		t.Fatal(err)
	}
	for i, frame := range framesToB(t, toB) {
		if !among(sealed, frame) {
			t.Fatalf("the seal does not give frame %d of A's own write (fragment, choice, result)", i)
		}
	}
}

// A seal ends B's ordinary role: behind it B takes no choice of a slot that it holds, so
// what the seal gave is all that B accepted.
func TestASealedBTakesNothingMoreOfAnOwnWrite(t *testing.T) {
	r := newRunWorld(t, 162)
	r.ready()
	held := r.holdBack(true, true)
	w, ok := r.own("own")
	if !ok || w.err != nil {
		t.Fatal(ok, w.err)
	}
	_, choice, durable := held.get(t)
	b := r.nodes[roleB].r
	sealed, err := b.roles.partners.Seal(b.hash)
	if err != nil {
		t.Fatal(err)
	}
	if among(sealed, choice) {
		t.Fatal("the seal gives a choice that B did not accept")
	}
	errData := b.Data(t.Context(), r.net.b.header(roleA, roleB), choice)
	errDurable := b.Control(t.Context(), durable)
	if !errors.Is(errData, memory.ErrLost) || !errors.Is(errDurable, memory.ErrLost) {
		t.Fatalf("behind the seal: the choice %v, its DURABLE %v", errData, errDurable)
	}
	if h, _ := r.heldAtB(w); len(h.Accepted) != 1 {
		t.Fatalf("behind the seal B holds %d acceptances", len(h.Accepted))
	}
	again, err := b.roles.partners.Seal(b.hash)
	if err != nil || len(again) != len(sealed) {
		t.Fatalf("a second seal gives %d frames and the first gave %d: %v", len(again), len(sealed), err)
	}
}

// M1: B lets an own write go when it accepted the result and its own disk has A's three
// frames, and not before. Its room is free again, a repeat of each frame gets the answer
// that B gave, byte for byte, and the seal still gives the choice.
func TestBLetsAnOwnWriteGoWhenItsDiskHasIt(t *testing.T) {
	r, disk := ownReleaseWorld(t, 163)
	b := r.nodes[roleB].r
	empty := r.partner().Writes().Usage().Used.Operations
	sent := r.data()
	w := r.asks("own")
	if err := r.published(w, "own"); err != nil {
		t.Fatal(err)
	}
	toB, answers := sent()
	frames, grant := framesToB(t, toB), *w.status().Grant
	if _, err := b.releaseOwn(); err != nil {
		t.Fatalf("a release over a disk that is behind: %v", err)
	}
	if _, held := r.partner().Writes().Holding(grant); !held {
		t.Fatal("B let the write go, and its disk does not have it")
	}
	if n := len(r.partner().receipts.choices) + len(r.partner().receipts.answers); n != 0 {
		t.Fatalf("B keeps %d parts of a receipt for a slot that it did not let go", n)
	}
	disk.set(true)
	if _, err := b.releaseOwn(); err != nil {
		t.Fatal(err)
	}
	if _, held := r.partner().Writes().Holding(grant); held {
		t.Fatal("B still holds the write, and its disk has it")
	}
	if used := r.partner().Writes().Usage().Used.Operations; used != empty {
		t.Fatalf("after the release the role has %d operations, and %d before the write", used, empty)
	}
	disk.mu.Lock()
	asked := disk.asked[len(disk.asked)-1]
	disk.mu.Unlock()
	for i, frame := range frames {
		if ref, _ := record.NormalReference(frame); !slices.Contains(asked, ref) {
			t.Fatalf("B's disk was not asked for frame %d", i)
		}
	}
	// Each frame again, with its DURABLE: the answer that B gave.
	header := r.net.b.header(roleA, roleB)
	for i, frame := range frames {
		again := r.data()
		if err := b.Data(t.Context(), header, frame); err != nil {
			t.Fatalf("frame %d again: %v", i, err)
		}
		ref, _ := record.NormalReference(frame)
		d := record.Durable{Stream: ref.Stream, Through: ref.Sequence, Last: ref}
		if err := b.Control(t.Context(), record.NormalControl{Header: header, Payload: d}); err != nil {
			t.Fatalf("the DURABLE of frame %d again: %v", i, err)
		}
		r.net.settle()
		if _, got := again(); len(got) != 1 || !bytes.Equal(got[0], answers[i]) {
			t.Fatalf("frame %d again got %d answers; the one that B gave: %v", i, len(got), len(got) == 1 && bytes.Equal(got[0], answers[i]))
		}
	}
	sealed, err := b.roles.partners.Seal(b.hash)
	if err != nil || !among(sealed, frames[1]) || among(sealed, frames[0]) {
		t.Fatalf("the seal of a released slot: its choice %v, its fragment %v: %v", among(sealed, frames[1]), among(sealed, frames[0]), err)
	}
	r.carriersWell()
}

// The limit (M1). Without the release the room of B's ordinary role fills: it has room for
// so many own writes, and the next one B refuses by name, behind A's grant, which ends the
// session and leaves A's slot open (item 4; that A asks for the room before the grant is an
// open condition). The write is not published and not shown. With the release the same
// writes and more go through.
func TestBsRoomFillsWithoutTheReleaseAndNotWithIt(t *testing.T) {
	room := int(memoryLimits.Global.Operations / 3)
	for _, releases := range []bool{false, true} {
		t.Run(fmt.Sprintf("B releases %v", releases), func(t *testing.T) {
			r, disk := ownReleaseWorld(t, 164)
			disk.set(releases)
			b := r.nodes[roleB].r
			for i := range room + 2 {
				name := fmt.Sprintf("own%d", i)
				w := r.asks(name)
				err := r.published(w, name)
				switch {
				case releases || i < room:
					if err != nil {
						t.Fatalf("write %d of %d that B has room for: %v", i, room, err)
					}
				case err == nil:
					t.Fatalf("write %d went through, and B has room for %d", i, room)
				default:
					if refusal := r.net.carriers[roleB].LastError(); !errors.Is(refusal, memory.ErrCapacity) {
						t.Fatalf("write %d: B's refusal is %v", i, refusal)
					}
					if r.shows(name) || w.status().State == origin.Replied {
						t.Fatalf("write %d is shown, or has its reply: %+v", i, w.status())
					}
					return
				}
				if _, err := b.releaseOwn(); err != nil {
					t.Fatal(err)
				}
			}
			r.carriersWell()
		})
	}
}

// B keeps the choice and its answers of at most so many released slots; then it releases
// nothing more.
func TestBKeepsABoundedNumberOfReleasedSlots(t *testing.T) {
	r, disk := ownReleaseWorld(t, 165)
	disk.set(true)
	b := r.nodes[roleB].r
	r.partner().receipts.limit = 2
	var grants []record.NormalRef
	for i := range 3 {
		name := fmt.Sprintf("own%d", i)
		w := r.asks(name)
		if err := r.published(w, name); err != nil {
			t.Fatal(err)
		}
		grants = append(grants, *w.status().Grant)
		if _, err := b.releaseOwn(); err != nil {
			t.Fatal(err)
		}
	}
	for i, g := range grants {
		if _, held := r.partner().Writes().Holding(g); held != (i == 2) {
			t.Fatalf("slot %d is held %v", i, held)
		}
	}
}

// A B that is stopped or sealed lets nothing go, at each step of a release: before it, and
// inside its question to B's disk, which has no lock and no right. The step that forgets
// asks for B's right as the memory and looks for the seal under B's lock (part 8, item 4;
// Takeover part 14). So what a drained B holds does not change behind the drain, which is
// what D4 and a seal read: the slot stays in the role, no receipt is kept, and the seal
// gives the write's three frames, each once.
func TestAStoppedOrSealedBLetsNothingGo(t *testing.T) {
	for _, at := range []string{"a stop before", "a stop inside the question to the disk", "a seal before", "a seal inside the question to the disk"} {
		t.Run(at, func(t *testing.T) {
			var b *Replication
			var inside func()
			var once sync.Once
			r := newRunWorldWith(t, 166, func(role int, c *RoleConfig) {
				withRunRights(c)
				if role == roleB {
					c.holds = func(context.Context, []record.NormalRef) error {
						once.Do(func() {
							if inside != nil {
								inside()
							}
						})
						return nil
					}
				}
			})
			r.ready()
			b = r.nodes[roleB].r
			sent := r.data()
			w := r.asks("own")
			if err := r.published(w, "own"); err != nil {
				t.Fatal(err)
			}
			toB, _ := sent()
			frames, grant := framesToB(t, toB), *w.status().Grant
			var sealed [][]byte
			stop := func() { stopAll(t, b, fence.PartnerMemory) }
			seal := func() {
				var err error
				if sealed, err = b.roles.partners.Seal(b.hash); err != nil {
					t.Error(err)
				}
			}
			switch at {
			case "a stop before":
				stop()
			case "a stop inside the question to the disk":
				inside = stop
			case "a seal before":
				seal()
			default:
				inside = seal
			}
			before := r.partner().Writes().Retained()
			if _, err := b.releaseOwn(); err != nil {
				t.Fatal(err)
			}
			if _, held := r.partner().Writes().Holding(grant); !held || len(r.partner().Writes().Retained()) != len(before) {
				t.Fatal("B let the write go behind its stop or its seal")
			}
			if n := len(r.partner().receipts.choices) + len(r.partner().receipts.answers); n != 0 {
				t.Fatalf("B keeps %d parts of a receipt for a slot that it holds", n)
			}
			if sealed == nil {
				seal()
			}
			for i, frame := range frames {
				n := 0
				for _, f := range sealed {
					if bytes.Equal(f, frame) {
						n++
					}
				}
				if n != 1 {
					t.Fatalf("the seal gives frame %d of the write %d times", i, n)
				}
			}
		})
	}
}

// A disk of B that hangs in a release holds no Drain of B's right up: the question to the
// disk has no right. When the disk answers behind the drain, nothing is let go.
func TestAReleaseOnAHangingDiskHoldsNoDrainUp(t *testing.T) {
	asked, answer := make(chan struct{}), make(chan struct{})
	var once sync.Once
	r := newRunWorldWith(t, 167, func(role int, c *RoleConfig) {
		withRunRights(c)
		if role == roleB {
			c.holds = func(context.Context, []record.NormalRef) error {
				once.Do(func() { close(asked) })
				<-answer
				return nil
			}
		}
	})
	r.ready()
	b := r.nodes[roleB].r
	w := r.asks("own")
	if err := r.published(w, "own"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := b.releaseOwn()
		done <- err
	}()
	t.Cleanup(func() {
		once.Do(func() {})
		select {
		case <-answer:
		default:
			close(answer)
		}
	})
	<-asked
	stopAll(t, b, fence.PartnerMemory) // it fails if the drain waits for the disk
	close(answer)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, held := r.partner().Writes().Holding(*w.status().Grant); !held {
		t.Fatal("B let the write go behind the drain of its right")
	}
}

// The step that forgets takes B's own word for exactly the frames that the release found
// on B's disk right before. With one of the write's frames not looked for, the role keeps
// the slot, no receipt stays, and a repeat is answered by the role as before.
func TestBForgetsOnlyWhatItsDiskWasAskedFor(t *testing.T) {
	r, disk := ownReleaseWorld(t, 168)
	disk.set(true)
	w := r.asks("own")
	if err := r.published(w, "own"); err != nil {
		t.Fatal(err)
	}
	p, grant := r.partner(), *w.status().Grant
	held := p.Writes().Retained()
	if len(held) != 1 {
		t.Fatalf("B holds %d slots", len(held))
	}
	frames, err := framesOf(held[0])
	if err != nil {
		t.Fatal(err)
	}
	right := func() (func(), error) { return func() {}, nil }
	for lacks := range frames {
		some := slices.Delete(slices.Clone(frames), lacks, lacks+1)
		if lacks == len(frames)-1 {
			some = append(some, frames[lacks-1]) // the coverage ends at a frame that was looked for
		}
		_, err := p.forget(right, held[0], some)
		if !errors.Is(err, receiver.ErrNotYet) && lacks != len(frames)-1 || err == nil {
			t.Fatalf("without frame %d on the disk: %v", lacks, err)
		}
		if _, still := p.Writes().Holding(grant); !still {
			t.Fatalf("without frame %d on the disk B let the write go", lacks)
		}
		if n := len(p.receipts.choices) + len(p.receipts.answers); n != 0 {
			t.Fatalf("without frame %d on the disk B keeps %d parts of a receipt", lacks, n)
		}
	}
	if full, err := p.forget(right, held[0], frames); err != nil || full {
		t.Fatal(full, err)
	}
	if _, still := p.Writes().Holding(grant); still {
		t.Fatal("with all three on the disk B keeps the write")
	}
}

// F1: releases at once lose no receipt. Eight of them run over three slots that may go.
// Afterwards each slot is in the receipts and not in the role, a seal gives its choice
// once, and a repeat of its result gets B's answer.
func TestReleasesAtOnceLoseNoReceipt(t *testing.T) {
	r, disk := ownReleaseWorld(t, 169)
	disk.set(true)
	b := r.nodes[roleB].r
	var grants []record.NormalRef
	for i := range 3 {
		name := fmt.Sprintf("own%d", i)
		w := r.asks(name)
		if err := r.published(w, name); err != nil {
			t.Fatal(err)
		}
		grants = append(grants, *w.status().Grant)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 {
		wg.Go(func() {
			_, err := b.releaseOwn()
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	p := r.partner()
	sealed, err := b.roles.partners.Seal(b.hash)
	if err != nil {
		t.Fatal(err)
	}
	for i, g := range grants {
		_, held := p.Writes().Holding(g)
		choice, receipt := p.receipts.choices[g]
		if held || !receipt {
			t.Fatalf("slot %d: in the role %v, in the receipts %v", i, held, receipt)
		}
		n := 0
		for _, f := range sealed {
			if bytes.Equal(f, choice) {
				n++
			}
		}
		if n != 1 {
			t.Fatalf("slot %d: the seal gives its choice %d times", i, n)
		}
	}
	if len(p.receipts.answers) != 9 {
		t.Fatalf("B keeps %d answers of three slots", len(p.receipts.answers))
	}
}
