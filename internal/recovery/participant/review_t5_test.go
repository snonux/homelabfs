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

// Review of ad5-t5, 0ff49408 (REVIEW-ad5-t5.md on ad5-review-t5). A test named "Shows" passes while its finding
// is open, and says so when it is cured.

func otherAnswer(t *testing.T) Answer {
	a := rightsAnswer(t)
	a.Results[0].Rights[0].Frontier++
	return a
}

// Finding 1. Two stores over one directory: both found no answer, both give one, and they differ.
func TestReviewT5ShowsTwoWritersGiveTwoAnswers(t *testing.T) {
	for _, at := range []string{"open", "rename"} {
		t.Run("the other comes before "+at, func(t *testing.T) {
			disk := newDisk(t, 1, vfs.Lose)
			first, second := openStore(t, disk), openStore(t, disk)
			var one []byte
			var errOne error
			// open: the first writes its whole answer after the second looked for the file.
			// rename: the process of the second ends there; the first renames the file of the second.
			busy := false
			disk.set(func(_ int, op, _ string) error {
				if busy || op != at {
					return nil
				}
				busy = true
				if at == "open" {
					one, errOne = first.put(t.Context(), rightsAnswer(t))
					return nil
				}
				inner := disk.hook
				disk.hook = func(_ int, op, _ string) error {
					if op == "rename" {
						return errCut
					}
					return nil
				}
				if _, err := second.put(t.Context(), otherAnswer(t)); err == nil {
					t.Error("the second did not end at its rename")
				}
				disk.hook = inner
				return nil
			})
			var two []byte
			var errTwo error
			if at == "open" {
				two, errTwo = second.put(t.Context(), otherAnswer(t))
			} else {
				one, errOne = first.put(t.Context(), rightsAnswer(t))
			}
			disk.set(nil)
			if errOne != nil || errTwo != nil {
				t.Fatalf("cured? turn this test round: %v, %v", errOne, errTwo)
			}
			got, ok := openStore(t, disk).get(rightsAnswer(t).Key)
			if !ok || bytes.Equal(got.raw, one) || at == "open" && !bytes.Equal(got.raw, two) {
				t.Fatalf("the disk has the first answer: %v; turn this test round", ok)
			}
		})
	}
}

// Finding 2. A copy of the directory is put back by a plain copy, without a sync. The next process gives the
// answer from it, a power cut takes it away, and another is made. OpenStore syncs the directories,
// but neither the files nor the control root, which holds the name of the first directory.
func TestReviewT5ShowsACopyPutBackIsGivenBeforeItIsDurable(t *testing.T) {
	good, err := EncodeAnswer(rightsAnswer(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, synced := range []bool{false, true} { // the files; the name in the root is not synced in both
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
		if _, err := s.put(t.Context(), otherAnswer(t)); err != nil {
			t.Fatalf("files synced %v: cured; turn this test round: %v", synced, err)
		}
	}
}

// Finding 3. What get returns is the store's own memory: a caller that changes it changes the answer.
func TestReviewT5ShowsACallerCanChangeAStoredAnswer(t *testing.T) {
	s := openStore(t, newDisk(t, 1, vfs.Lose))
	a := rightsAnswer(t)
	raw, err := s.put(t.Context(), a)
	if err != nil {
		t.Fatal(err)
	}
	a.Results[0].Rights[0].Frontier = 99 // the caller goes on with its own value
	got, _ := s.get(a.Key)
	got.raw[len(got.raw)-1] ^= 1
	again, _ := s.get(a.Key)
	if bytes.Equal(again.raw, raw) || again.answer.Results[0].Rights[0].Frontier != 99 {
		t.Fatal("cured; turn this test round")
	}
}

// Finding 4. An answer under an answered key, even the same one, ends the store for every other attempt.
func TestReviewT5ShowsASecondPutEndsTheStore(t *testing.T) {
	s := openStore(t, newDisk(t, 1, vfs.Lose))
	if _, err := s.put(t.Context(), rightsAnswer(t)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.put(t.Context(), rightsAnswer(t)); err == nil {
		t.Fatal("cured; turn this test round")
	}
	next := rightsAnswer(t)
	next.Key = key(8, StepGate, nodeC)
	next.Results = []Result{{Predecessor: next.Results[0].Predecessor, Outcome: Done}}
	if _, err := s.put(t.Context(), next); !errors.Is(err, ErrFailed) {
		t.Fatalf("cured; turn this test round: %v", err)
	}
}

// Finding 5. Bytes that no honest node writes, taken by the decoder and by the asker.
func TestReviewT5ShowsRefusalsThatAreNotChecked(t *testing.T) {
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
		raw, err := EncodeAnswer(Answer{Cluster: r.Cluster, Key: r.Key, Launch: r.To, Request: r.digest(), Results: []Result{res}})
		if err != nil {
			t.Fatalf("%s: cured; turn this test round: %v", name, err)
		}
		if _, err := ReadAnswer(r, raw); err != nil {
			t.Errorf("%s: cured; turn this test round: %v", name, err)
		}
	}
	// One set of frames has many forms: any order, and one of them twice.
	a := rightsAnswer(t)
	a.Key.Code = StepPreserve
	a.Results = []Result{{Predecessor: asked.Predecessor, Outcome: Done, Frames: []record.NormalRef{ref(nodeC, 6), ref(nodeC, 5), ref(nodeC, 6)}}}
	raw, err := EncodeAnswer(a)
	if err != nil {
		t.Fatalf("cured; turn this test round: %v", err)
	}
	if _, err := DecodeAnswer(raw); err != nil {
		t.Fatal(err)
	}
	t.Logf("a ref has %d bytes, so D4 can name at most about %d frames", record.NormalRefSize, (maxRecordBytes-300)/record.NormalRefSize)
}

// Finding 6. What an older build does with what a newer one left. A new minor version or a new step stops it,
// also for the answers that it can read, and by the same error as damage. A new directory it does not see.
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
	minor, step := bytes.Clone(good), bytes.Clone(good)
	minor[11] = 1
	step[headerBytes+33] = 35 // C3
	other := Directory + "/" + cluster.String() + "/" + id(8).String()
	for name, tc := range map[string]struct {
		path string
		data []byte
		want error
	}{
		"minor version":           {other + "/" + answerName, sealAgain(minor), ErrCorrupt},
		"step":                    {answerDir() + "/s00035.hfsntpa", sealAgain(step), ErrCorrupt},
		"unfinished file of it":   {answerDir() + "/s00035.hfsntpa.tmp", step[:40], nil},
		"another top directory":   {"participant-v2/" + cluster.String() + "/x", good, nil},
		"mark in the directory":   {Directory + "/format-2", []byte("2"), ErrCorrupt},
		"mark beside the answers": {answerDir() + "/format-2", []byte("2"), ErrCorrupt},
	} {
		disk := newDisk(t, 1, vfs.Lose)
		plant(t, disk, answerDir()+"/"+answerName, good)
		plant(t, disk, tc.path, tc.data)
		if _, err := OpenStore(t.Context(), disk, cluster, id(nodeC)); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v", name, err)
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
		a.Results = append(a.Results, Result{Predecessor: c.Predecessor, Promise: c.Promise, Outcome: Done, Rights: []Right{{fence.OriginChoice, 4}, {fence.PartnerMemory, 5}}})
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
	if _, err := ReadAnswer(later, got.raw); !errors.Is(err, ErrInvalid) {
		t.Fatalf("as an answer of the later launch: %v", err)
	}
	read, err := ReadAnswer(r, got.raw)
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
