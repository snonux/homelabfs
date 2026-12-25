package participant

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"os"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of ad5-t5, 0ff49408 (REVIEW-ad5-t5.md on ad5-review-t5). Its tests showed the findings; with the cure
// of a finding its test was turned round.

func otherAnswer(t *testing.T) Answer {
	a := rightsAnswer(t)
	a.Results[0].Rights[0].Frontier++
	return a
}

// Finding 1. Two stores over one directory gave two answers to one key. Now the second is refused, in the same
// process and through another root of the same directory, until the first is closed or its process ended.
func TestReviewT5SecondWriterIsRefused(t *testing.T) {
	path := t.TempDir()
	roots := map[string][2]Root{}
	disk := newDisk(t, 1, vfs.Lose)
	roots["one root"] = [2]Root{disk, disk}
	var real [2]Root
	for i := range real {
		root, err := vfs.NewOS(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = root.Close() })
		real[i] = root
	}
	roots["two roots of a real directory"] = real
	for name, root := range roots {
		open := func(i int) (*Store, error) { return OpenStore(t.Context(), root[i], cluster, id(nodeC)) }
		first, err := open(0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := open(1); !errors.Is(err, vfs.ErrLocked) {
			t.Fatalf("%s: a second store: %v", name, err)
		}
		one, err := first.put(t.Context(), rightsAnswer(t))
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(first.Close(), first.Close()); err != nil {
			t.Fatal(err)
		}
		second, err := open(1)
		if err != nil {
			t.Fatalf("%s: after the first was closed: %v", name, err)
		}
		if two, err := second.put(t.Context(), otherAnswer(t)); err != nil || !bytes.Equal(one, two) {
			t.Fatalf("%s: another answer: %v", name, err)
		}
		gate := gateAnswer(t, 8)
		if _, err := first.put(t.Context(), gate); !errors.Is(err, errClosed) {
			t.Fatalf("%s: the closed store writes: %v", name, err)
		}
		if err := first.open(gate.Key.Attempt); !errors.Is(err, errClosed) {
			t.Fatalf("%s: the closed store answers: %v", name, err)
		}
	}
	disk.Crash() // ends every lock with its process
	openStore(t, disk)
}

// Finding 2. A copy of the directory is put back by a plain copy, without a sync. The next process gives the
// answer from it, so it must outlast a power cut: the files and the name in the control root are synced too.
func TestReviewT5ACopyPutBackIsDurableBeforeItIsGiven(t *testing.T) {
	good, err := EncodeAnswer(rightsAnswer(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, synced := range []bool{false, true} {
		disk := newDisk(t, 1, vfs.Lose)
		for _, dir := range []string{Directory, Directory + "/" + cluster.String(), answerDir()} {
			if err := disk.Mkdir(t.Context(), dir, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		f, err := disk.Open(t.Context(), answerDir()+"/"+answerName, os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteAt(t.Context(), good, 0); err != nil {
			t.Fatal(err)
		}
		if synced {
			if err := f.Sync(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		if got, ok := openStore(t, disk).get(rightsAnswer(t).Key); !ok || !bytes.Equal(got.raw, good) {
			t.Fatal("the copy is not read")
		}
		disk.Crash()
		s, err := OpenStore(t.Context(), disk, cluster, id(nodeC))
		if err != nil {
			t.Fatalf("files synced %v: after the power cut: %v", synced, err)
		}
		if raw, err := s.put(t.Context(), otherAnswer(t)); err != nil || !bytes.Equal(raw, good) {
			t.Fatalf("files synced %v: another answer after the power cut: %v", synced, err)
		}
	}
}

// Finding 3. A caller that changes what it gave to put or got from get does not change the answer.
func TestReviewT5ACallerCannotChangeAStoredAnswer(t *testing.T) {
	s := openStore(t, newDisk(t, 1, vfs.Lose))
	a := rightsAnswer(t)
	raw, err := s.put(t.Context(), a)
	if err != nil {
		t.Fatal(err)
	}
	a.Results[0].Rights[0].Frontier = 99 // the caller goes on with its own value
	got, _ := s.get(a.Key)
	got.raw[len(got.raw)-1] ^= 1
	got.answer.Results[0].Rights[0].Frontier = 98
	again, _ := s.get(a.Key)
	if !bytes.Equal(again.raw, raw) || again.answer.Results[0].Rights[0].Frontier != 41 {
		t.Fatal("the stored answer changed")
	}
}

// Finding 4. A second answer under an answered key does not end the store: the same request gets the stored
// bytes, another one is refused, and other attempts go on.
func TestReviewT5ASecondPutDoesNotEndTheStore(t *testing.T) {
	disk := newDisk(t, 1, vfs.Lose)
	s := openStore(t, disk)
	first, err := s.put(t.Context(), rightsAnswer(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range []Answer{rightsAnswer(t), otherAnswer(t)} {
		raw, err := s.put(t.Context(), a)
		if err != nil || !bytes.Equal(raw, first) {
			t.Fatalf("the same request: %v", err)
		}
		raw[0] ^= 1
	}
	other := rightsAnswer(t)
	other.Request[0] ^= 1
	if _, err := s.put(t.Context(), other); !errors.Is(err, ErrOtherRequest) {
		t.Fatalf("another request: %v", err)
	}
	if _, err := s.put(t.Context(), gateAnswer(t, 8)); err != nil {
		t.Fatalf("another attempt: %v", err)
	}
	if got, ok := openStore(t, disk).get(rightsAnswer(t).Key); !ok || !bytes.Equal(got.raw, first) {
		t.Fatal("the first answer changed")
	}
}

// Finding 5. What no honest node writes is refused. The decoder with bytes that no encoder makes is in
// TestDecoderHoldsTheRules.
func TestReviewT5RefusalsAreChecked(t *testing.T) {
	r := rightsRequest(t)
	r.Closes = r.Closes[:1]
	asked := r.Closes[0]
	for name, res := range map[string]Result{
		"conflict with bytes that are no promise": {Outcome: Conflict, Existing: []byte("x")},
		"conflict with the same promise":          {Outcome: Conflict, Existing: asked.Promise},
		"conflict at other counters":              {Outcome: Conflict, Existing: promiseBytes(t, asked.Predecessor, 8, 7)},
		"superseded by the floor 0":               {Outcome: Superseded},
		"superseded by a lower floor":             {Outcome: Superseded, Epoch: 1, Term: 1},
	} {
		res.Predecessor, res.Promise = asked.Predecessor, asked.Promise
		if _, err := EncodeAnswer(Answer{Cluster: r.Cluster, Key: r.Key, Launch: r.To, Request: r.digest(), Results: []Result{res}}); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// One set of frames has one form.
	a := rightsAnswer(t)
	a.Key.Code = StepPreserve
	a.Results = []Result{{Predecessor: asked.Predecessor, Outcome: Done, RAM: RAMFlushed, Frames: []record.NormalRef{ref(nodeC, 6), ref(nodeC, 5), ref(nodeC, 6)}}}
	if _, err := EncodeAnswer(a); !errors.Is(err, ErrCorrupt) {
		t.Errorf("frames in any order and twice: %v", err)
	}
	t.Logf("a ref has %d bytes, so D4 can name at most about %d frames", record.NormalRefSize, (maxRecordBytes-300)/record.NormalRefSize)
}

// Finding 6. What an older build does with what a newer one left. A new version or a new step blocks its attempt, by
// an error of its own. A mark that is no answer's name refuses the store, and so does the directory
// of another version, by the error for a newer build.
func TestReviewT5ANewerBuildLeftSomething(t *testing.T) {
	good, err := EncodeAnswer(rightsAnswer(t))
	if err != nil {
		t.Fatal(err)
	}
	sealAgain := func(b []byte) []byte {
		end := len(b) - 4
		binary.BigEndian.PutUint32(b[end:], crc32.Checksum(b[:end], castagnoli))
		return b
	}
	minor, major, step := bytes.Clone(good), bytes.Clone(good), bytes.Clone(good)
	minor[11], major[9] = 1, 2
	step[headerBytes+33] = 35 // C3
	eight, nine := id(8), id(9)
	other := Directory + "/" + cluster.String() + "/" + id(8).String()
	for name, tc := range map[string]struct {
		path string
		data []byte
		want error        // of OpenStore
		stop *record.UUID // the attempt that is blocked, by ErrNewer
	}{
		"minor version":           {other + "/" + answerName, sealAgain(minor), nil, &eight},
		"major version":           {other + "/" + answerName, sealAgain(major), nil, &eight},
		"step":                    {answerDir() + "/s00035.hfsntpa", sealAgain(step), nil, &nine},
		"unfinished file of it":   {answerDir() + "/s00035.hfsntpa.tmp", step[:40], nil, nil},
		"another top directory":   {"participant-v2/" + cluster.String() + "/x", good, ErrNewer, nil},
		"a file of that name":     {"participant-v12", good, ErrNewer, nil},
		"a copy that was put by":  {"participant-v1.old/x", good, nil, nil},
		"somebody else's":         {"participants/x", good, nil, nil},
		"mark in the directory":   {Directory + "/format-2", []byte("2"), ErrCorrupt, nil},
		"mark beside the answers": {answerDir() + "/format-2", []byte("2"), ErrCorrupt, nil},
	} {
		disk := newDisk(t, 1, vfs.Lose)
		plant(t, disk, answerDir()+"/"+answerName, good)
		plant(t, disk, tc.path, tc.data)
		s, err := OpenStore(t.Context(), disk, cluster, id(nodeC))
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: %v", name, err)
		}
		if err != nil {
			continue
		}
		for _, attempt := range []record.UUID{eight, nine} {
			err, stop := s.open(attempt), tc.stop != nil && *tc.stop == attempt
			if stop != errors.Is(err, ErrNewer) || stop != errors.Is(err, ErrBlocked) || errors.Is(err, ErrCorrupt) {
				t.Errorf("%s: attempt %s: %v", name, attempt, err)
			}
		}
	}
}

// A changed version byte without a CRC that fits is damage, not a newer build.
func TestReviewT5DamagedVersionIsDamage(t *testing.T) {
	good, err := EncodeAnswer(rightsAnswer(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, at := range []int{8, 9, 10, 11} {
		b := bytes.Clone(good)
		b[at] ^= 4
		if _, err := DecodeAnswer(b); !errors.Is(err, ErrCorrupt) || errors.Is(err, ErrNewer) {
			t.Errorf("byte %d: %v", at, err)
		}
	}
}

// F8. A later launch hands on the stored CLOSED(P) of an earlier one, also after power cuts at every point of
// its start. The answer closes the rights of the earlier launch and nothing of the later one; it is no answer
// to a request to the later one, and the other way round.
func TestReviewT5AHandedOnAnswerSpeaksForItsLaunchOnly(t *testing.T) {
	r := rightsRequest(t)
	a := Answer{Cluster: r.Cluster, Key: r.Key, Launch: r.To, Request: r.digest()}
	var promises []record.TransitionPromise
	var inventory []fence.Domain
	later := r
	later.To = launch(nodeC, life2)
	for _, c := range r.Closes {
		a.Results = append(a.Results, Result{Predecessor: c.Predecessor, Promise: c.Promise, Outcome: Done, Rights: []Right{{fence.OriginChoice, 4}, {fence.PartnerMemory, 5}}, LastState: NoLast})
		p, err := record.DecodeTransitionPromise(c.Promise)
		if err != nil {
			t.Fatal(err)
		}
		promises = append(promises, p)
		for _, l := range []record.Launch{r.To, later.To} {
			for _, k := range []fence.Kind{fence.OriginChoice, fence.PartnerMemory} {
				inventory = append(inventory, fence.Domain{Key: fence.Key{Kind: k, Launch: l, Predecessor: c.Predecessor}})
			}
		}
	}
	disk := newDisk(t, 3, vfs.Random)
	raw, err := openStore(t, disk).put(t.Context(), a)
	if err != nil {
		t.Fatal(err)
	}
	for at := 1; at < 12; at++ {
		disk.crashAt(at)
		_, _ = OpenStore(t.Context(), disk, cluster, id(nodeC))
		disk.set(nil)
		disk.Crash()
	}
	got, ok := openStore(t, disk).get(r.Key)
	if !ok || !bytes.Equal(got.raw, raw) {
		t.Fatal("the answer did not last")
	}
	if _, err := readAnswerTo(later, got.raw); !errors.Is(err, ErrInvalid) {
		t.Fatalf("as an answer of the later launch: %v", err)
	}
	read, err := readAnswerTo(r, got.raw)
	if err != nil {
		t.Fatal(err)
	}
	c, err := fence.NewCloser(fence.CloserConfig{Promises: promises, Inventory: inventory, Log: noLog{}, Verifier: noLog{}})
	if err != nil {
		t.Fatal(err)
	}
	for _, reply := range read.Replies() {
		if err := c.Reply(t.Context(), reply); err != nil {
			t.Fatal(err)
		}
	}
	waiting := c.Status().Waiting
	if len(waiting) != 4 {
		t.Fatalf("%d domains wait, want the four of the later launch", len(waiting))
	}
	for _, k := range waiting {
		if k.Launch != later.To {
			t.Fatalf("%s of the earlier launch waits", k)
		}
	}
}

type noLog struct{}

func (noLog) AppendCompletion(context.Context, fence.Completion) error { return nil }
func (noLog) Verify(fence.Attestation) error                           { return nil }

// Several answers in several attempts, with a power cut at every operation: each one that was given stays, and none
// is ever another.
func TestReviewT5ManyAnswersAndManyCuts(t *testing.T) {
	cuts := 0
	for seed := uint64(1); seed <= 40; seed++ {
		disk := newDisk(t, seed, lossModes[seed%4])
		given := map[transition.Key][]byte{}
		for life := 1; life <= 12; life++ {
			s := openStore(t, disk)
			for k, raw := range given {
				if got, ok := s.get(k); !ok || !bytes.Equal(got.raw, raw) {
					t.Fatalf("seed %d, life %d: a given answer is gone or another", seed, life)
				}
			}
			fired := disk.crashAt(1 + int(seed*7+uint64(life)*5)%31)
			for n := byte(1); n <= 4 && !*fired; n++ {
				a := rightsAnswer(t)
				a.Key = key(n, StepGate, nodeC)
				a.Request = record.Hash{byte(life)} // each life would answer something else
				a.Results = []Result{{Predecessor: a.Results[0].Predecessor, Outcome: Done}}
				if got, ok := s.get(a.Key); ok { // as a repeat gets it
					if old := given[a.Key]; old != nil && !bytes.Equal(old, got.raw) {
						t.Fatalf("seed %d, life %d: two answers", seed, life)
					}
					given[a.Key] = got.raw
				} else if raw, err := s.put(t.Context(), a); err == nil {
					given[a.Key] = raw
				}
			}
			if *fired {
				cuts++
			}
			disk.set(nil)
			disk.Crash()
		}
	}
	if cuts == 0 {
		t.Fatal("no power cut")
	}
	t.Logf("%d power cuts", cuts)
}
