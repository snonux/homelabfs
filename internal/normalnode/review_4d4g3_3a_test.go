package normalnode

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of r15 4d-4g part 3, slice 3a (r15-one-order-4d4g3, 2101cdd7), my own attacks: the
// recovery reads a chosen own write of A. Report: REVIEW-r15-4d4g-2.md, part 2g.

// lookOwn is what the recovery with the switch on says: the own writes that it read, or
// began (it read none and a successor would begin), or its refusal.
func (w *powerWorld) lookOwn() (own []origintxn.OwnWrite, began bool, refused error) {
	w.t.Helper()
	// Slice 3b changed the rule that this helper read from: fsservice.OwnWritesRead is gone,
	// a successor over own writes begins, and the history names them.
	start, err := w.recoverOwn()
	if err != nil {
		return nil, false, err
	}
	own = start.history.OwnWrites()
	return own, len(own) == 0, nil
}

// lookName is the name of a refusal, as far as the test tells them apart.
func lookName(err error) string {
	switch {
	case errors.Is(err, origintxn.ErrOwnUndecided):
		return "own undecided"
	case errors.Is(err, fsapi.Unsupported):
		return "unsupported"
	case errors.Is(err, fsapi.Invalid):
		return "invalid"
	}
	return "unavailable"
}

// lookSay writes what a recovery said, with each result by its value.
func lookSay(own []origintxn.OwnWrite, began bool, refused error) string {
	out := fmt.Sprint(began, refused)
	for _, w := range own {
		result := "no result"
		if w.Result != nil {
			result = fmt.Sprint(*w.Result)
		}
		w.Result = nil
		// Since slice 3b a write carries its grant's redo, which has pointers: it is said by its value too.
		redo, err := json.Marshal(w.Mutation)
		if err != nil {
			panic(err)
		}
		w.Mutation = record.Mutation{}
		out += fmt.Sprint(w, result, string(redo))
	}
	return out
}

// lookTold is what the client of an own write was answered.
func lookTold(w ownAsk) (s origin.Status, effect bool) {
	s = w.status()
	return s, s.State == origin.Replied && !s.NoEffect && s.Denied == nil
}

// The recovery over an own write that went A's whole way (the hand-over, B's acceptances,
// the certificate), on disks that keep, tear or lose at random what was not synced, with
// A's power cut at each sync, alone or with B. Held against what the client was answered:
//   - an answered write is read once, as COMMIT with its result, under its operation, or
//     the recovery is refused by a name; it never reads nothing and lets a successor begin;
//   - a second recovery from the same evidence says the same;
//   - what is read is one write at most, and it is this one.
func TestLook4d4g33aAnAnsweredOwnWriteOnEachDisk(t *testing.T) {
	for _, mode := range []vfs.LossMode{vfs.Keep, vfs.Tear, vfs.Random} {
		for _, both := range []bool{false, true} {
			t.Run(fmt.Sprintf("mode %d, B too %v", mode, both), func(t *testing.T) {
				t.Parallel()
				read, none, refusals, answered := 0, 0, map[string]int{}, 0
				for at := 1; ; at++ {
					w := newPowerWorld(t, 220, mode)
					if !w.begin() || !w.work(1) {
						t.Fatal("dark")
					}
					p := w.power[roleA]
					p.mu.Lock()
					p.at = p.syncs + at
					p.mu.Unlock()
					write := w.asks("own")
					cut := w.dark()
					told, effect := lookTold(write)
					w.net.lose.set(nil)
					w.cut(both)
					own, began, refused := w.lookOwn()
					again, beganAgain, refusedAgain := w.lookOwn()
					if lookSay(own, began, refused) != lookSay(again, beganAgain, refusedAgain) {
						t.Fatalf("cut %d: two recoveries from the same evidence: %v %v %v, then %v %v %v", at, own, began, refused, again, beganAgain, refusedAgain)
					}
					switch {
					case refused != nil:
						if !errors.Is(refused, fsapi.Unavailable) && !errors.Is(refused, fsapi.Unsupported) && !errors.Is(refused, fsapi.Invalid) {
							t.Fatalf("cut %d: a refusal without a name: %v", at, refused)
						}
						refusals[lookName(refused)]++
					case began && effect:
						t.Fatalf("cut %d: the client was answered %+v, and the recovery reads no own write", at, told)
					case began:
						none++
					case len(own) != 1 || own[0].Operation != write.operation:
						t.Fatalf("cut %d: the recovery reads %+v for operation %v", at, own, write.operation)
					case effect && (!own[0].Commit || own[0].Result == nil):
						t.Fatalf("cut %d: the client was answered %+v, and the recovery reads %+v", at, told, own[0])
					case told.State == origin.Replied && told.NoEffect && own[0].Commit:
						t.Fatalf("cut %d: the client was answered no effect, and the recovery reads a COMMIT", at)
					default:
						read++
					}
					if effect {
						answered++
					}
					if !cut {
						t.Logf("%d cuts: %d read nothing, %d read the write, %d answered, refused %v", at, none, read, answered, refusals)
						if answered == 0 {
							t.Fatal("no cut is behind an answer")
						}
						return
					}
				}
			})
		}
	}
}

// Two own writes: the first is answered, the second is cut at each sync of A. The recovery
// reads the first each time, first, as COMMIT with its result; the second behind it or
// not; never three, and never one of them twice.
func TestLook4d4g33aTwoOwnWrites(t *testing.T) {
	for _, both := range []bool{false, true} {
		t.Run(fmt.Sprintf("B too %v", both), func(t *testing.T) {
			t.Parallel()
			two := 0
			for at := 1; ; at++ {
				w := newPowerWorld(t, 221, vfs.Lose)
				if !w.begin() || !w.work(1) {
					t.Fatal("dark")
				}
				first := w.asks("first")
				if _, effect := lookTold(first); !effect {
					t.Fatalf("the first write was not answered: %+v", first.status())
				}
				p := w.power[roleA]
				p.mu.Lock()
				p.at = p.syncs + at
				p.mu.Unlock()
				second := w.asks("second")
				cut := w.dark()
				_, effect := lookTold(second)
				w.net.lose.set(nil)
				w.cut(both)
				own, began, refused := w.lookOwn()
				if began || refused != nil || len(own) == 0 || len(own) > 2 {
					t.Fatalf("cut %d: the recovery reads %+v, began %v, refused %v", at, own, began, refused)
				}
				if own[0].Operation != first.operation || !own[0].Commit || own[0].Result == nil {
					t.Fatalf("cut %d: the first write is read as %+v", at, own[0])
				}
				if len(own) == 2 {
					two++
					if own[1].Operation != second.operation || own[1].Serial <= own[0].Serial || own[1].Grant == own[0].Grant {
						t.Fatalf("cut %d: the second write is read as %+v behind %+v", at, own[1], own[0])
					}
				}
				if effect && (len(own) != 2 || !own[1].Commit || own[1].Result == nil) {
					t.Fatalf("cut %d: the second write was answered, and the recovery reads %+v", at, own)
				}
				if !cut {
					t.Logf("%d cuts, behind %d of them the second write is read too", at, two)
					return
				}
			}
		})
	}
}

// X1 with a journal of A that is there and lost its end. An own write is answered, A loses
// its power, alone or with B, and then the newest k frames of A's journal are gone (a disk
// that went back). The author's test of X1 has no journal of A at all. The recovery reads
// the write as COMMIT, or is refused by a name; it never reads nothing and begins.
func TestLook4d4g33aAnAnsweredOwnWriteAndAJournalThatWentBack(t *testing.T) {
	for _, both := range []bool{false, true} {
		t.Run(fmt.Sprintf("B too %v", both), func(t *testing.T) {
			t.Parallel()
			read, refusals := 0, map[string]int{}
			for k := 1; ; k++ {
				w := newPowerWorld(t, 222, vfs.Lose)
				if !w.begin() || !w.work(1) {
					t.Fatal("dark")
				}
				write := w.asks("own")
				if _, effect := lookTold(write); !effect {
					t.Fatalf("the write was not answered: %+v", write.status())
				}
				w.cut(both)
				frames := w.lookFrames()
				if k > len(frames) {
					t.Logf("%d frames of A; the write is read %d times; refused: %v", len(frames), read, refusals)
					if read+len(refusals) == 0 {
						t.Fatal("nothing was tried")
					}
					return
				}
				for _, name := range frames[len(frames)-k:] {
					w.lookEdit(name, func([]byte) []byte { return nil })
				}
				own, began, refused := w.lookOwn()
				switch {
				case began:
					t.Fatalf("without the newest %d of %d frames of A: the client was answered, the recovery reads no own write, and a successor would begin", k, len(frames))
				case refused != nil:
					if !errors.Is(refused, fsapi.Unavailable) && !errors.Is(refused, fsapi.Unsupported) && !errors.Is(refused, fsapi.Invalid) {
						t.Fatalf("without the newest %d frames: a refusal without a name: %v", k, refused)
					}
					refusals[lookName(refused)]++
				case len(own) != 1 || own[0].Operation != write.operation || !own[0].Commit:
					t.Fatalf("without the newest %d frames the recovery reads %+v", k, own)
				default:
					read++
				}
			}
		})
	}
}

// What B sealed is handed in changed: each frame twice; without its choice; without its
// result; under another holder; and twice as two copies. An answered own write is read
// once all the same, or the recovery is refused by a name.
func TestLook4d4g33aBsSealChanged(t *testing.T) {
	kind := func(f []byte) uint16 {
		ref, err := record.NormalReference(f)
		if err != nil {
			t.Fatal(err)
		}
		return ref.Kind
	}
	for name, change := range map[string]func(w *powerWorld, e *runEvidence){
		"each frame twice": func(_ *powerWorld, e *runEvidence) {
			for i := range e.Copies {
				e.Copies[i].Frames = append(slices.Clone(e.Copies[i].Frames), e.Copies[i].Frames...)
			}
		},
		"without the choices": func(_ *powerWorld, e *runEvidence) {
			for i := range e.Copies {
				e.Copies[i].Frames = slices.DeleteFunc(slices.Clone(e.Copies[i].Frames), func(f []byte) bool { return kind(f) == record.NormalChoiceKind })
			}
		},
		"without the results": func(_ *powerWorld, e *runEvidence) {
			for i := range e.Copies {
				e.Copies[i].Frames = slices.DeleteFunc(slices.Clone(e.Copies[i].Frames), func(f []byte) bool { return kind(f) == record.NormalResultKind })
			}
		},
		"of another holder": func(w *powerWorld, e *runEvidence) {
			for i := range e.Copies {
				e.Copies[i].Holder = w.nodes[roleC].launch
			}
		},
		"as two copies": func(_ *powerWorld, e *runEvidence) {
			e.Copies = append(e.Copies, e.Copies...)
		},
		"no copy and B not ended": func(_ *powerWorld, e *runEvidence) {
			e.Copies = nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newPowerWorld(t, 223, vfs.Lose)
			if !w.begin() || !w.work(1) {
				t.Fatal("dark")
			}
			write := w.asks("own")
			if _, effect := lookTold(write); !effect {
				t.Fatalf("the write was not answered: %+v", write.status())
			}
			w.cut(false)
			if len(w.sealed) == 0 {
				t.Fatal("B sealed nothing")
			}
			w.hide = func(e *runEvidence) { change(w, e) }
			own, began, refused := w.lookOwn()
			switch {
			case began:
				t.Fatal("the client was answered, the recovery reads no own write, and a successor would begin")
			case refused != nil:
				if !errors.Is(refused, fsapi.Unavailable) && !errors.Is(refused, fsapi.Unsupported) && !errors.Is(refused, fsapi.Invalid) {
					t.Fatalf("a refusal without a name: %v", refused)
				}
				t.Logf("refused: %v", refused)
			case len(own) != 1 || own[0].Operation != write.operation || !own[0].Commit || own[0].Result == nil:
				t.Fatalf("the recovery reads %+v", own)
			default:
				t.Log("read once, as COMMIT with its result")
			}
		})
	}
}
