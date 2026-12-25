package segment

import (
	"bytes"
	"errors"
	"math/rand/v2"
	"testing"
)

// Review of r15 slice 4d-4 (0858cadd): the gap that the author found, a journal whose last
// file ends in zeros. Report: REVIEW-r15-4d4-look.md.

// What one create, one write of the whole frame and one fsync can leave after a power cut
// on a file system that makes length and bytes durable together (ZFS: both are in one
// transaction group, a large write may be split over several): no file, an empty file, a
// beginning of the frame, or all of it. Each of them is a cut end or a whole frame today;
// TestOwnCutEndAtEveryByte has that for every length. A tail of zeros needs a file system
// that makes the length durable before the bytes. This test holds what the look says to
// each shape of it now, so that a rule for zeros shows here what it changes:
//
//   - the beginning of the frame and then zeros, shorter than the frame: taken as a cut
//     frame already, if the header that is there is whole and right;
//   - the same up to the full length of the frame: refused;
//   - zeros from within the header on, or nothing but zeros: refused.
//
// Without its zeros at the end each of these files is a beginning of the frame, which the
// look takes: so "the last file without the zeros at its end" is a rule that needs no new
// check of bytes, only the conditions that a cut frame has today.
func TestLook4d4WhatATailOfZerosIs(t *testing.T) {
	frame := originFrame(t, 4)
	look := func(file []byte) (bool, error) {
		sim := keepAll(t)
		stream := ownDisk(t, sim, 3, originName(4), file)
		end, err := FindOwnCutEnd(t.Context(), sim, stream, rollLimit(2))
		return end != nil && err == nil, err
	}
	zeros := func(k, length int) []byte { return append(bytes.Clone(frame[:k]), make([]byte, length-k)...) }
	taken := map[string]int{}
	for k := 0; k < len(frame); k++ {
		for name, length := range map[string]int{"short": k + (len(frame)-k)/2, "full": len(frame)} {
			if length == k {
				continue
			}
			file := zeros(k, length)
			cut, err := look(file)
			if cut {
				taken[name]++
			}
			if name == "full" && cut {
				t.Fatalf("%d bytes of the frame and zeros up to its length are taken as a cut frame", k)
			}
			if name == "full" && err == nil {
				t.Fatalf("%d bytes of the frame and zeros up to its length open", k)
			}
			// the rule: without the zeros at its end it is a beginning of the frame
			stripped := bytes.TrimRight(file, "\x00")
			if !bytes.Equal(stripped, frame[:len(stripped)]) {
				t.Fatalf("%d bytes and zeros: not a beginning of the frame without them", k)
			}
			if cut, err := look(stripped); !cut {
				t.Fatalf("%d bytes and zeros, without the zeros: %v", k, err)
			}
		}
	}
	t.Logf("of %d beginnings with a tail of zeros: %d are taken as cut frames if the file is shorter than the frame, %d at full length", len(frame), taken["short"], taken["full"])
	if taken["short"] == 0 {
		t.Fatal("a short file with zeros behind a whole header is no cut frame any more: the docs say that it is")
	}
}

// Attack on the room of a run: the author's test gives a run the loosest room, each frame
// counted as the largest. Here the room is the tightest that is true: Bytes is the sum of
// the frames to come and Largest the largest of them, the largest frame comes last or
// first or anywhere, others take all they may between any two frames, and a second run
// follows the first at once. A run that got its room writes every frame; one that did
// not left the reserve as it was; after both the trim's release still fits.
func TestLook4d4TheTightestRoomOfARun(t *testing.T) {
	kept, refused, second := 0, 0, 0
	for seed := range uint64(120) {
		r := rand.New(rand.NewPCG(seed, 4)) //nolint:gosec // a seeded order
		f, s := roomFixture(t, 3+int(seed%3))
		for level := r.Uint64N(60); s.next <= level; {
			if _, err := s.Append(f.ctx, originFrame(t, s.next)); errors.Is(err, ErrNoRoom) {
				break
			} else if err != nil {
				t.Fatal(err)
			}
		}
		serial := 0
		for run := range 2 {
			slots := 1 + r.IntN(6)
			deps := make([]int, 3*slots)
			var room RunRoom
			for i := range deps {
				deps[i] = 1 + r.IntN(40)
				size := int64(len(phaseFrame(t, 1<<40, serial+1+i/3, 1+i%3, deps[i])))
				room.Frames, room.Bytes, room.Largest = room.Frames+1, room.Bytes+size, max(room.Largest, size)
			}
			before := s.Reserve()
			release, err := s.KeepRun(room)
			if errors.Is(err, ErrNoRoom) || errors.Is(err, ErrNeverFits) {
				if refused++; s.Reserve() != before {
					t.Fatalf("seed %d: a refusal changed %+v into %+v", seed, before, s.Reserve())
				}
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			kept, second = kept+1, second+run
			for i, d := range deps {
				if (run == 1 || seed%2 == 1) && r.IntN(3) > 0 {
					f.fillUp(t, s) // on even seeds the first run is alone, so that a second one has room
				}
				if _, err := f.phase(t, s, serial+1+i/3, 1+i%3, d); err != nil {
					t.Fatalf("seed %d, run %d: frame %d of %d (room %+v, left %+v): %v", seed, run, i+1, len(deps), room, s.run, err)
				}
			}
			serial += slots
			if run == 1 || seed%2 == 1 {
				f.fillUp(t, s)
			}
			release()
			if got := s.Reserve(); got.Open != 0 || got.Owed != 0 || got.Short {
				t.Fatalf("seed %d, run %d: after the run %+v", seed, run, got)
			}
		}
		f.fillUp(t, s)
		if len(s.sealed) > 0 {
			last, err := s.readFrame(f.ctx, s.sealed[0].last)
			if err != nil {
				t.Fatal(err)
			}
			f.frames[s.sealed[0].last] = last
			if _, err := s.AppendSpooled(f.ctx, f.releaseFrame(t, s.next, s.sealed[0].last, 0), "tmp-release"); err != nil {
				t.Fatalf("seed %d: the trim's release: %v", seed, err)
			}
		}
	}
	t.Logf("%d runs kept their room, %d of them right behind another; %d were refused", kept, second, refused)
	if kept < 20 || refused < 5 || second < 10 {
		t.Fatalf("%d kept, %d second ones, %d refused", kept, second, refused)
	}
}
