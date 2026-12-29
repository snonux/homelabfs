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
	other.Request[0] ^= 1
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
					if _, err := again.put(t.Context(), other); !errors.Is(err, ErrOtherRequest) {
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

// An unknown name refuses the whole store. A file with the name of an answer
// that is none blocks its attempt and no other one. Both stay as they are.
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
		a.Results[0].Last, a.Results[0].LastState = nil, NoLast
	})
	for name, tc := range map[string]struct {
		path  string
		data  []byte
		store bool // the whole store is refused
	}{
		"torn":           {answerDir() + "/" + answerName, good[:len(good)/2], false},
		"empty":          {answerDir() + "/" + answerName, nil, false},
		"zeros":          {answerDir() + "/" + answerName, make([]byte, len(good)), false},
		"changed":        {answerDir() + "/" + answerName, flipped, false},
		"longer":         {answerDir() + "/" + answerName, append(bytes.Clone(good), 0), false},
		"too large":      {answerDir() + "/" + answerName, make([]byte, maxRecordBytes+1), false},
		"another record": {answerDir() + "/" + answerName, append([]byte("HFSNPRM\x00"), good[8:]...), false},
		"another step":   {answerDir() + "/s00033.hfsntpa", good, false},
		"other attempt":  {Directory + "/" + cluster.String() + "/" + id(8).String() + "/" + answerName, good, false},
		"another node":   {answerDir() + "/" + answerName, otherNode, false},
		"other cluster": {answerDir() + "/" + answerName, change(func(a *Answer) {
			a.Cluster = id(2)
			a.Results[0].Last, a.Results[0].LastState = nil, NoLast
		}), false},
		"name":                  {answerDir() + "/s34.hfsntpa", good, true},
		"no answer's leftover":  {answerDir() + "/x.tmp", good, true},
		"directory of nobody":   {Directory + "/x/y", good, true},
		"directory of another":  {Directory + "/" + id(2).String() + "/" + id(9).String() + "/" + answerName, good, true},
		"file for a directory":  {Directory + "/" + cluster.String() + "/" + id(9).String(), good, true},
		"directory for an file": {answerDir() + "/" + answerName + "/x", good, false},
	} {
		disk := newDisk(t, 1, vfs.Lose)
		plant(t, disk, tc.path, tc.data)
		if err := look(t, disk, record.Hash{7}); err == nil || errors.Is(err, ErrGatesStopped) {
			t.Errorf("%s: a look says of any authority: %v", name, err)
		}
		healthy := rightsAnswer(t)
		healthy.Key.Attempt = id(7)
		healthy.Results[0].Promise = promiseBytes(t, healthy.Results[0].Predecessor, 7, 2)
		kept, err := EncodeAnswer(healthy)
		if err != nil {
			t.Fatal(err)
		}
		if tc.store {
			if _, err := openNext(t, disk, id(nodeC)); !errors.Is(err, ErrCorrupt) {
				t.Errorf("%s: %v", name, err)
			}
			if l, err := disk.LockDir(t.Context(), Directory); err != nil {
				t.Errorf("%s: the refused store keeps the lock: %v", name, err)
			} else if err := l.Close(); err != nil {
				t.Error(err)
			}
		} else {
			plant(t, disk, Directory+"/"+cluster.String()+"/"+id(7).String()+"/"+answerName, kept)
			blocked := id(9)
			if name == "other attempt" {
				blocked = id(8)
			}
			for range 2 { // it stays so
				s := openStore(t, disk)
				if b := s.Blocked(); len(b) != 1 || !errors.Is(b[blocked], ErrCorrupt) {
					t.Errorf("%s: blocked %v", name, b)
				}
				if err := s.Held(record.Hash{7}); !errors.Is(err, ErrBlocked) {
					t.Errorf("%s: the store says of any authority: %v", name, err)
				}
				for _, step := range steps {
					a := gateAnswer(t, blocked[15])
					a.Key.Code = step // whatever it says, it is refused before
					if step == StepGate || step == StepPreserve {
						if step == StepPreserve {
							a.Results[0].RAM = RAMEmpty
						}
						if _, err := s.put(t.Context(), a); !errors.Is(err, ErrBlocked) {
							t.Errorf("%s, step %d of the blocked attempt: %v", name, step, err)
						}
					}
				}
				if got, ok := s.get(healthy.Key); !ok || !bytes.Equal(got.raw, kept) {
					t.Errorf("%s: the answer of another attempt is not given", name)
				}
				if _, err := s.put(t.Context(), gateAnswer(t, 6)); err != nil {
					t.Errorf("%s: another attempt is blocked too: %v", name, err)
				}
				disk.Crash()
			}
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

func gateAnswer(t testing.TB, attempt byte) Answer {
	a := rightsAnswer(t)
	a.Key = key(attempt, StepGate, nodeC)
	a.Results = []Result{{Predecessor: a.Results[0].Predecessor, Outcome: Done}}
	return a
}

// A read error of the disk is damage of one file. A sync that fails, or a
// caller that gave up, says nothing about any: no store, and no lock is left.
func TestStoreOpenErrors(t *testing.T) {
	disk := newDisk(t, 1, vfs.Lose)
	s := openStore(t, disk)
	for _, a := range []Answer{rightsAnswer(t), gateAnswer(t, 8)} {
		if _, err := s.put(t.Context(), a); err != nil {
			t.Fatal(err)
		}
	}
	disk.badSector = answerDir() + "/" + answerName
	s = openStore(t, disk)
	if b := s.Blocked(); len(b) != 1 || !errors.Is(b[id(9)], syscall.EIO) {
		t.Fatalf("bad sector: blocked %v", b)
	}
	if _, ok := s.get(gateAnswer(t, 8).Key); !ok {
		t.Fatal("bad sector: the other attempt is gone")
	}
	disk.badSector = ""
	ops := 0
	for at := 1; ; at++ {
		hit := ""
		disk.set(func(n int, op, name string) error {
			if n == at {
				hit = op + " " + name
				return errCut
			}
			return nil
		})
		_, err := openNext(t, disk, id(nodeC))
		disk.set(nil)
		if hit == "" {
			if err != nil {
				t.Fatal(err)
			}
			break
		}
		ops++
		if !errors.Is(err, errCut) {
			t.Errorf("%s fails: %v", hit, err)
		}
		if l, err := disk.LockDir(t.Context(), Directory); err != nil {
			t.Fatalf("%s fails: a lock is left: %v", hit, err)
		} else if err := l.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if ops < 8 { // mkdir, the root, two levels, two attempts, two files
		t.Fatalf("only %d operations when the store is opened", ops)
	}
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	if err := disk.open.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenStore(ended, disk, cluster, id(nodeC)); !errors.Is(err, context.Canceled) {
		t.Fatalf("the caller gave up: %v", err)
	}
}

func TestStoreIsBounded(t *testing.T) {
	defer func(n int) { maxAnswers = n }(maxAnswers)
	maxAnswers = 1
	s := openStore(t, newDisk(t, 1, vfs.Lose))
	a := rightsAnswer(t)
	if err := s.Takes(); err != nil {
		t.Fatalf("an empty store: %v", err)
	}
	if _, err := s.put(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	a.Key.Code, a.Results = StepGate, []Result{{Predecessor: record.Hash{1}, Outcome: Done}}
	if _, err := s.put(t.Context(), a); !errors.Is(err, ErrFull) || !errors.Is(s.Takes(), ErrFull) {
		t.Fatalf("over the bound: %v, %v", err, s.Takes())
	}
	if _, ok := s.get(rightsAnswer(t).Key); !ok {
		t.Fatal("a full store forgot an answer")
	}
	// A file that cannot be read takes a place too.
	disk := newDisk(t, 1, vfs.Lose)
	plant(t, disk, answerDir()+"/"+answerName, []byte("damage"))
	s = openStore(t, disk)
	if _, err := s.put(t.Context(), gateAnswer(t, 8)); !errors.Is(err, ErrFull) || !errors.Is(s.Takes(), ErrFull) {
		t.Fatalf("over the bound with a damaged file: %v, %v", err, s.Takes())
	}
	if err := s.Close(); err != nil || !errors.Is(s.Takes(), errClosed) {
		t.Fatalf("closed: %v, %v", err, s.Takes())
	}
}

// A caller that gave up does not cut a write short, and the store takes no
// answer that it would refuse when it is opened again.
func TestStorePut(t *testing.T) {
	disk := newDisk(t, 1, vfs.Lose)
	s := openStore(t, disk)
	foreign := rightsAnswer(t)
	foreign.Launch, foreign.Key.Instance, foreign.Results[0].Last, foreign.Results[0].LastState = launch(nodeB, life1), id(nodeB), nil, NoLast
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
