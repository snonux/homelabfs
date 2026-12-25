package normalnode

// Review of T6 slice 6i-1 (18fb7058): the pointer to a checkpoint and the right of A. "Shows" in a
// name: it passes while its finding is open. See REVIEW-ad5-t6-4.md, part 15.

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/recovery/fence"
)

// pointer returns a function that reads the pointer alone, also beside a pass, whose spools come and go.
func (g *gateLife) pointer() func() string {
	g.t.Helper()
	for name, data := range diskFiles(g.t, g.disk) {
		if strings.HasSuffix(name, "/CURRENT") {
			return func() string {
				f, err := g.disk.Simulator.Open(context.Background(), name, os.O_RDONLY, 0)
				if err != nil {
					return err.Error()
				}
				raw := make([]byte, len(data)) // each pointer has the same length
				_, err = f.ReadAt(context.Background(), raw, 0)
				if err = errors.Join(err, f.Close()); err != nil && !errors.Is(err, io.EOF) {
					return err.Error()
				}
				return string(raw)
			}
		}
	}
	g.t.Fatal("no pointer")
	return nil
}

// A stop at each call to the disk around the move of the pointer, and at some others of a pass, with a pointer that is whole, one whose rename
// fails, one whose sync fails, and one that goes bad once it moved. Drain ends each time, and from
// then on the pointer has the same bytes; only a damaged one is written again, to those before.
func TestReviewT66i1AStopAtEachStepOfAPass(t *testing.T) {
	moved, kept, repaired := 0, 0, 0
	for i, fault := range []string{"", "rename", "syncdir", "damage"} {
		first := 1 << 20 // the first call that moves the pointer, which a round without a stop finds
		for at := 0; ; at++ {
			if at > 0 && (at < first-1 || at > first+3) && at%9 != 0 {
				if at > first+60 {
					break
				}
				continue
			}
			g := newGateLife(t, 7600+uint64(i), withRights)
			g.fed(3)
			if err := g.p.pass(t.Context()); err != nil {
				t.Fatal(err)
			}
			g.fed(3)
			pointer := g.pointer()
			before, right := pointer(), rightOf(t, g.nodes[roleA].r, fence.SequencerGate)
			drained, n, pointed, damaged := make(chan string, 1), 0, false, false
			step := func(op string) error {
				isPointer := strings.HasPrefix(op, "rename ") && strings.HasSuffix(op, "/CURRENT")
				if n++; isPointer && n < first {
					first = n
				}
				if n == at {
					right.Stop()
					go func() {
						if err := right.Drain(context.Background()); err != nil {
							t.Error(err)
						}
						drained <- pointer()
					}()
					select { // with the right in no hand it ends before this call goes on
					case now := <-drained:
						drained <- now
					case <-time.After(5 * time.Millisecond):
					}
				}
				if isPointer && fault == "rename" || pointed && fault == "syncdir" {
					pointed = false
					return errInjected
				}
				if pointed && fault == "damage" && !damaged {
					damaged = damage(t, g.disk.Simulator, "/CURRENT", nil) == 1
				}
				pointed = isPointer
				return nil
			}
			g.disk.step.Store(&step)
			err := g.p.pass(t.Context())
			g.disk.step.Store(nil)
			if at == 0 {
				continue
			}
			if n < at {
				break // no such call
			}
			var then string
			select {
			case then = <-drained:
			case <-time.After(gcWait):
				t.Fatalf("%q at %d: Drain never ends", fault, at)
			}
			now := pointer()
			switch {
			case now == then && now == before:
				kept++
			case now == then:
				moved++
			case fault == "damage":
				repaired++ // the bytes that this launch had made current, below
			default:
				t.Errorf("%q at %d: the pointer moved after Drain: %v", fault, at, err)
			}
			if live := len(g.live()); now == before && live < 3 {
				t.Errorf("%q at %d: claims are gone without a pointer: %d", fault, at, live)
			}
			// Nothing moves it later either.
			_ = g.p.pass(t.Context())
			if pointer() != now {
				t.Errorf("%q at %d: a later pass moved the pointer", fault, at)
			}
		}
	}
	if t.Logf("%d moved before the end of Drain, %d stayed, %d repaired after it", moved, kept, repaired); moved < 3 || kept < 5 {
		t.Fatal("hardly any stop that counts")
	}
}

// The rename of the pointer hangs, without a right and with one. The sequencer goes on: a write of
// another node, a read and the status wait for nothing. With a right a Drain waits as long as its own
// time, and ends once the disk goes on.
func TestReviewT66i1APointerThatHangs(t *testing.T) {
	for _, sync := range []bool{false, true} {
		for _, key := range []bool{false, true} {
			edit := []func(*RoleConfig){}
			if key {
				edit = append(edit, withRights)
			}
			g := newGateLife(t, 7650, edit...)
			g.writes(roleC, "one")
			g.fed(3)
			inside, let := make(chan struct{}), make(chan struct{})
			pointers, was := 0, false
			step := func(op string) error {
				is := strings.HasPrefix(op, "rename ") && strings.HasSuffix(op, "/CURRENT")
				if is {
					pointers++
				}
				if pointers == 2 && is != sync && (is || was) {
					close(inside)
					<-let
					pointers++
				}
				was = is
				return nil
			}
			g.disk.step.Store(&step)
			passed := make(chan error, 1)
			go func() { passed <- g.p.pass(context.Background()) }()
			select {
			case <-inside:
			case err := <-passed:
				t.Fatal("no pointer:", err)
			}
			if r, err := g.create(roleC, "beside"); err != nil || g.code(r) != fsapi.OK {
				t.Fatalf("a write beside it: %v", err)
			}
			if code := g.read(roleC); code != fsapi.OK {
				t.Fatal("a read beside it:", code)
			}
			_, _, _ = g.status()
			if key {
				right := rightOf(t, g.nodes[roleA].r, fence.SequencerGate)
				right.Stop()
				ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
				if err := right.Drain(ctx); !errors.Is(err, context.DeadlineExceeded) {
					t.Fatal("Drain beside a pointer that hangs:", err)
				}
				cancel()
				if g.nodes[roleA].r.SnapshotCurrent(g.generation()) == nil {
					t.Fatal("current after the stop")
				}
			}
			close(let)
			if err := <-passed; !key && err != nil {
				t.Fatal(err)
			}
			g.disk.step.Store(nil)
			if key {
				stopAndDrain(t, rightOf(t, g.nodes[roleA].r, fence.SequencerGate))
			}
		}
	}
}
