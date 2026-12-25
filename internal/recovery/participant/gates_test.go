package participant

import (
	"context"
	"errors"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// look is what a node without the store finds. It fails the test if the look changes or syncs
// anything, or takes the lock.
func look(t *testing.T, disk *faultFS, authority record.Hash) error {
	t.Helper()
	before := disk.hook
	disk.set(func(_ int, op, name string) error {
		t.Errorf("a look did %s %s", op, name)
		return errCut
	})
	defer disk.set(before)
	g, err := Look(t.Context(), noLock{disk, t}, cluster, id(nodeC))
	if err != nil {
		return err
	}
	return g.Held(authority)
}

type noLock struct {
	*faultFS
	t *testing.T
}

func (n noLock) Rmdir(context.Context, string) error {
	n.t.Error("a look removed a directory")
	return errCut
}

// Every answer holds its predecessors and no other authority, in the store and for a look.
func TestGatesOfEachAnswer(t *testing.T) {
	mine, other := hashOf(t, authority(0x20)), hashOf(t, authority(0x40))
	never := record.Hash{7}
	for name, change := range map[string]func(*Answer){
		"D3": func(a *Answer) { *a = gateAnswer(t, 9) },
		"D4": func(a *Answer) { *a = gateAnswer(t, 9); a.Key.Code, a.Results[0].RAM = StepPreserve, RAMEmpty },
		"C2": func(*Answer) {},
		"C1 superseded": func(a *Answer) {
			a.Key.Code = StepPromise
			a.Results[0] = Result{Predecessor: mine, Promise: a.Results[0].Promise, Outcome: Superseded, Epoch: 5, Term: 5}
		},
		"two predecessors": func(a *Answer) {
			*a = gateAnswer(t, 9)
			a.Results = append(a.Results, Result{Predecessor: other, Outcome: Done})
			if string(mine[:]) > string(other[:]) {
				a.Results[0], a.Results[1] = a.Results[1], a.Results[0]
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			disk := newDisk(t, 1, vfs.Lose)
			if err := look(t, disk, mine); err != nil {
				t.Fatalf("no store: %v", err)
			}
			if _, err := disk.Stat(t.Context(), Directory); err == nil {
				t.Fatal("the look made a store")
			}
			s := openStore(t, disk)
			if err := s.Held(mine); err != nil {
				t.Fatalf("an empty store: %v", err)
			}
			a := rightsAnswer(t)
			change(&a)
			if _, err := s.put(t.Context(), a); err != nil {
				t.Fatal(err)
			}
			check := func(what string, held func(record.Hash) error) {
				t.Helper()
				if err := held(mine); !errors.Is(err, ErrGatesStopped) {
					t.Errorf("%s: %v", what, err)
				}
				if err := held(never); err != nil {
					t.Errorf("%s, an authority without an answer: %v", what, err)
				}
				if err := held(other); errors.Is(err, ErrGatesStopped) != (len(a.Results) == 2) {
					t.Errorf("%s, the other authority: %v", what, err)
				}
			}
			check("the same store", s.Held)
			disk.Crash()
			check("a look after a power cut", func(h record.Hash) error { return look(t, disk, h) })
			check("the next store", openStore(t, disk).Held)
			if err := disk.open.Close(); err != nil {
				t.Fatal(err)
			}
			if err := s.Held(never); !errors.Is(err, errClosed) {
				t.Errorf("a closed store: %v", err)
			}
		})
	}
}

// The power is cut before each operation of a D3. If it was answered, a look finds it; a
// write whose end is not known holds every authority in the same launch.
func TestGatesPowerCutAtEveryOperation(t *testing.T) {
	mine := hashOf(t, authority(0x20))
	for _, mode := range []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Tear} {
		for at := 1; ; at++ {
			disk := newDisk(t, uint64(at), mode)
			s := openStore(t, disk)
			fired := disk.crashAt(at)
			_, err := s.put(t.Context(), gateAnswer(t, 9))
			disk.set(nil)
			if !*fired {
				if err != nil || at < 6 {
					t.Fatalf("only %d operations: %v", at-1, err)
				}
				disk.Crash()
				if err := look(t, disk, mine); !errors.Is(err, ErrGatesStopped) {
					t.Fatalf("mode %d: answered, and after the power cut %v", mode, err)
				}
				break
			}
			if err == nil {
				t.Fatalf("mode %d, operation %d: answered without power", mode, at)
			}
			if errors.Is(err, ErrFailed) && !errors.Is(s.Held(record.Hash{7}), ErrFailed) {
				t.Fatalf("mode %d, operation %d: a write without a known end holds nothing", mode, at)
			}
			found := look(t, disk, mine)
			if found != nil && !errors.Is(found, ErrGatesStopped) {
				t.Fatalf("mode %d, operation %d: %v", mode, at, found)
			}
			if next := openStore(t, disk).Held(mine); (next == nil) != (found == nil) {
				t.Fatalf("mode %d, operation %d: the look says %v, the store %v", mode, at, found, next)
			}
		}
	}
}

// What another version wrote, a bad sector and a caller that gave up: nobody knows.
func TestGatesThatCannotBeRead(t *testing.T) {
	mine := hashOf(t, authority(0x20))
	disk := newDisk(t, 1, vfs.Lose)
	plant(t, disk, "participant-v2/x", []byte("later"))
	if err := look(t, disk, mine); !errors.Is(err, ErrNewer) {
		t.Fatalf("a later version alone: %v", err)
	}

	disk = newDisk(t, 1, vfs.Lose)
	if _, err := openStore(t, disk).put(t.Context(), rightsAnswer(t)); err != nil {
		t.Fatal(err)
	}
	disk.badSector = answerDir() + "/" + answerName
	if err := look(t, disk, record.Hash{7}); !errors.Is(err, ErrBlocked) || !errors.Is(err, syscall.EIO) {
		t.Fatalf("bad sector: %v", err)
	}
	g, err := Look(t.Context(), disk, cluster, id(nodeC))
	if err != nil || g.Known() {
		t.Fatalf("a look over a bad sector says that it knows all: %v", err)
	}
	disk.badSector = ""
	if g, err = Look(t.Context(), disk, cluster, id(nodeC)); err != nil || !g.Known() {
		t.Fatalf("the next look: %v", err)
	}
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Look(ended, disk, cluster, id(nodeC)); !errors.Is(err, context.Canceled) {
		t.Fatalf("the caller gave up: %v", err)
	}
}
