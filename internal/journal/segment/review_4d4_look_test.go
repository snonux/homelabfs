package segment

import (
	"bytes"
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
