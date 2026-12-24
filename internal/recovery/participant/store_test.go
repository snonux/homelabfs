package participant

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

const answerName = "s00034.hfsntpa"

func answerDir() string { return Directory + "/" + cluster.String() + "/" + id(9).String() }

var lossModes = []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Tear, vfs.Random}

// A power cut before each operation on the disk leaves the whole answer or
// none; one that was given is there, byte for byte, and stays the only one.
func TestStorePowerCutAtEveryOperation(t *testing.T) {
	a := rightsAnswer(t)
	other := rightsAnswer(t)
	other.Results[0].Rights[0].Frontier++
	kept := map[bool]int{}
	for _, mode := range lossModes {
		for seed := uint64(1); seed <= 4; seed++ {
			for at := 1; ; at++ {
				name := fmt.Sprintf("mode%d/seed%d/at%d", mode, seed, at)
				disk := newDisk(t, seed, mode)
				s := openStore(t, disk)
				fired := disk.crashAt(at)
				raw, err := s.put(t.Context(), a)
				if (err == nil) == *fired {
					t.Fatalf("%s: cut %v, put %v", name, *fired, err)
				}
				disk.set(nil)
				if !*fired {
					disk.Crash() // the cut comes right after the answer
				}
				again := openStore(t, disk)
				got, ok := again.get(a.Key)
				switch {
				case !*fired && (!ok || !bytes.Equal(got.raw, raw)):
					t.Fatalf("%s: a given answer is gone or another", name)
				case ok:
					if want, _ := EncodeAnswer(a); !bytes.Equal(got.raw, want) {
						t.Fatalf("%s: a part of an answer", name)
					}
					if _, err := again.put(t.Context(), other); !errors.Is(err, ErrFailed) {
						t.Fatalf("%s: a second answer: %v", name, err)
					}
				default:
					if _, err := again.put(t.Context(), a); err != nil {
						t.Fatalf("%s: after the cut: %v", name, err)
					}
				}
				if *fired {
					kept[ok]++
					continue
				}
				if at < 10 {
					t.Fatalf("%s: only %d operations", name, at-1)
				}
				break
			}
		}
	}
	if kept[true] == 0 || kept[false] == 0 {
		t.Fatalf("cuts with and without the answer: %v", kept)
	}
}

// The process ends at each operation, the disk goes on. The next one gives
// what it finds; then the power goes. The third must find the same.
func TestStoreProcessEndThenPowerCut(t *testing.T) {
	a := rightsAnswer(t)
	found := 0
	for at := 1; ; at++ {
		disk := newDisk(t, 1, vfs.Lose)
		s := openStore(t, disk)
		fired := false
		disk.set(func(n int, _, _ string) error {
			if fired = fired || n == at; fired {
				return errCut
			}
			return nil
		})
		_, err := s.put(t.Context(), a)
		if (err == nil) == fired {
			t.Fatalf("operation %d: %v", at, err)
		}
		disk.set(nil)
		got, ok := openStore(t, disk).get(a.Key)
		disk.Crash()
		last, still := openStore(t, disk).get(a.Key)
		if ok != still || !bytes.Equal(got.raw, last.raw) {
			t.Fatalf("operation %d: found %v, after the power cut %v", at, ok, still)
		}
		if !fired {
			break
		}
		if ok {
			found++
		}
	}
	if found == 0 {
		t.Fatal("no end of the process between the rename and its sync")
	}
}

// Without room no answer is given and nothing is lost: the same store takes
// it once there is room. From the rename on the result is unknown, and only a
// new store may say what is there.
func TestStoreWithoutRoom(t *testing.T) {
	a := rightsAnswer(t)
	unknown := 0
	for at := 1; ; at++ {
		disk := newDisk(t, 1, vfs.Lose)
		s := openStore(t, disk)
		op := ""
		disk.set(func(n int, o, name string) error {
			if n != at {
				return nil
			}
			if op = o; strings.HasSuffix(name, id(9).String()) && o == "syncdir" {
				op = "last sync"
			}
			return syscall.ENOSPC
		})
		_, err := s.put(t.Context(), a)
		disk.set(nil)
		if op == "" {
			if err != nil {
				t.Fatal(err)
			}
			break
		}
		if !errors.Is(err, syscall.ENOSPC) {
			t.Fatalf("operation %d (%s): %v", at, op, err)
		}
		if _, ok := s.get(a.Key); ok {
			t.Fatalf("operation %d (%s): an answer that is not stored", at, op)
		}
		_, retry := s.put(t.Context(), a)
		if op == "rename" || op == "last sync" {
			unknown++
			if !errors.Is(err, ErrFailed) || !errors.Is(retry, ErrFailed) {
				t.Fatalf("operation %d (%s): %v, then %v", at, op, err, retry)
			}
			s = openStore(t, disk)
			if _, ok := s.get(a.Key); !ok {
				if _, err := s.put(t.Context(), a); err != nil {
					t.Fatal(err)
				}
			}
		} else if retry != nil {
			t.Fatalf("operation %d (%s): with room again: %v", at, op, retry)
		}
		disk.Crash()
		if _, ok := openStore(t, disk).get(a.Key); !ok {
			t.Fatalf("operation %d (%s): not durable", at, op)
		}
	}
	if unknown != 2 {
		t.Fatalf("%d operations with an unknown result, want the rename and the last sync", unknown)
	}
}

// Damage and foreign files refuse the whole store by name and stay as they are.
func TestStoreRefusesDamage(t *testing.T) {
	good, err := EncodeAnswer(rightsAnswer(t))
	if err != nil {
		t.Fatal(err)
	}
	change := func(f func(*Answer)) []byte {
		a := rightsAnswer(t)
		f(&a)
		b, err := EncodeAnswer(a)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	flipped := bytes.Clone(good)
	flipped[len(flipped)/2] ^= 1
	otherNode := change(func(a *Answer) {
		a.Launch, a.Key.Instance = launch(nodeB, life1), id(nodeB)
		a.Results[0].Last = nil
	})
	for name, tc := range map[string]struct {
		path string
		data []byte
	}{
		"torn":           {answerDir() + "/" + answerName, good[:len(good)/2]},
		"empty":          {answerDir() + "/" + answerName, nil},
		"zeros":          {answerDir() + "/" + answerName, make([]byte, len(good))},
		"changed":        {answerDir() + "/" + answerName, flipped},
		"longer":         {answerDir() + "/" + answerName, append(bytes.Clone(good), 0)},
		"too large":      {answerDir() + "/" + answerName, make([]byte, maxRecordBytes+1)},
		"another record": {answerDir() + "/" + answerName, append([]byte("HFSNPRM\x00"), good[8:]...)},
		"another step":   {answerDir() + "/s00033.hfsntpa", good},
		"other attempt":  {Directory + "/" + cluster.String() + "/" + id(8).String() + "/" + answerName, good},
		"another node":   {answerDir() + "/" + answerName, otherNode},
		"other cluster": {answerDir() + "/" + answerName, change(func(a *Answer) {
			a.Cluster = id(2)
			a.Results[0].Last = nil
		})},
		"name":                  {answerDir() + "/s34.hfsntpa", good},
		"no answer's leftover":  {answerDir() + "/x.tmp", good},
		"directory of nobody":   {Directory + "/x/y", good},
		"directory of another":  {Directory + "/" + id(2).String() + "/" + id(9).String() + "/" + answerName, good},
		"file for a directory":  {Directory + "/" + cluster.String() + "/" + id(9).String(), good},
		"directory for an file": {answerDir() + "/" + answerName + "/x", good},
	} {
		disk := newDisk(t, 1, vfs.Lose)
		plant(t, disk, tc.path, tc.data)
		if _, err := OpenStore(t.Context(), disk, cluster, id(nodeC)); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: %v", name, err)
		}
		if info, err := disk.Stat(t.Context(), tc.path); err != nil || info.Size != int64(len(tc.data)) {
			t.Errorf("%s: the file did not stay: %v %v", name, info.Size, err)
		}
	}
	// The control: the same file under its own name is an answer, and a
	// leftover of a write that was cut is none.
	disk := newDisk(t, 1, vfs.Lose)
	plant(t, disk, answerDir()+"/"+answerName, good)
	plant(t, disk, answerDir()+"/s00033.hfsntpa.tmp", good[:9])
	if got, ok := openStore(t, disk).get(rightsAnswer(t).Key); !ok || !bytes.Equal(got.raw, good) {
		t.Fatal("control: the good answer is not read")
	}
}

func TestStoreIsBounded(t *testing.T) {
	defer func(n int) { maxAnswers = n }(maxAnswers)
	maxAnswers = 1
	s := openStore(t, newDisk(t, 1, vfs.Lose))
	a := rightsAnswer(t)
	if _, err := s.put(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	a.Key.Code, a.Results = StepGate, []Result{{Predecessor: record.Hash{1}, Outcome: Done}}
	if _, err := s.put(t.Context(), a); !errors.Is(err, ErrFull) {
		t.Fatalf("over the bound: %v", err)
	}
	if _, ok := s.get(rightsAnswer(t).Key); !ok {
		t.Fatal("a full store forgot an answer")
	}
}

// A caller that gave up does not cut a write short, and the store takes no
// answer that it would refuse when it is opened again.
func TestStorePut(t *testing.T) {
	disk := newDisk(t, 1, vfs.Lose)
	s := openStore(t, disk)
	foreign := rightsAnswer(t)
	foreign.Launch, foreign.Key.Instance, foreign.Results[0].Last = launch(nodeB, life1), id(nodeB), nil
	if _, err := s.put(t.Context(), foreign); !errors.Is(err, ErrInvalid) {
		t.Fatalf("answer of another node: %v", err)
	}
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.put(ended, rightsAnswer(t)); err != nil {
		t.Fatalf("the caller gave up: %v", err)
	}
	disk.Crash()
	if _, ok := openStore(t, disk).get(rightsAnswer(t).Key); !ok {
		t.Fatal("the answer is not durable")
	}
}
