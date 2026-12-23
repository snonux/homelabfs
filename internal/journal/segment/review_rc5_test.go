package segment

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"math/rand/v2"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of rc5 (e8a38ba9): C6 from kept prefix checksums. The old C6 (43700adb) is
// copied here as the reference. The rule: the new one never allows a tail that the
// old one refused.

func oldEndsAt(tail []byte, end int) bool {
	if end < frameExtra {
		return false
	}
	header := bytes.Clone(tail[:frameHeader])
	binary.BigEndian.PutUint32(header[20:], uint32(end))
	binary.BigEndian.PutUint32(header[24:], uint32(end-frameExtra))
	sum := crc32.Update(crc32.Checksum(header, castagnoli), castagnoli, tail[frameHeader:end-4])
	return sum == binary.BigEndian.Uint32(tail[end-4:])
}

func oldWholeFrame(stream Stream, n uint64, b []byte) (uint64, bool) {
	if len(b) < frameExtra {
		return 0, false
	}
	sequence := binary.BigEndian.Uint64(b[88:])
	total := int64(binary.BigEndian.Uint32(b[20:]))
	if sequence < n || total < frameExtra || total > int64(len(b)) {
		return 0, false
	}
	if !begins(b, 32, slices.Concat(stream.Volume[:], stream.Generation[:], stream.Configuration[:], binary.BigEndian.AppendUint64(nil, stream.Epoch))) {
		return 0, false
	}
	_, err := record.Decode(b[:total])
	return sequence, err == nil
}

// oldRefuses is the old checkNoWholeFrame, as a yes or no.
func oldRefuses(stream Stream, n uint64, tail []byte) bool {
	for part := range len(frameMagic) {
		if end := len(tail) - part; bytes.HasSuffix(tail, []byte(frameMagic[:part])) && oldEndsAt(tail, end) {
			return true
		}
	}
	for at := 1; at < len(tail); at++ {
		next := bytes.Index(tail[at:], []byte(frameMagic))
		if next < 0 {
			return false
		}
		at += next
		if _, ok := oldWholeFrame(stream, n, tail[at:]); ok {
			return true
		}
		if oldEndsAt(tail, at) {
			return true
		}
	}
	return false
}

// checksumOnly is what the new rule adds on purpose: an inner frame of this stream
// from n on with its right checksum that record.Decode does not take.
func checksumOnly(stream Stream, n uint64, tail []byte) bool {
	for at := 1; at+frameExtra <= len(tail); at++ {
		if !bytes.HasPrefix(tail[at:], []byte(frameMagic)) {
			continue
		}
		b := tail[at:]
		sequence := binary.BigEndian.Uint64(b[88:])
		total := int(binary.BigEndian.Uint32(b[20:]))
		if sequence < n || total < frameExtra || total > len(b) ||
			!begins(b, 32, slices.Concat(stream.Volume[:], stream.Generation[:], stream.Configuration[:], binary.BigEndian.AppendUint64(nil, stream.Epoch))) {
			continue
		}
		if crc32.Checksum(b[:total-4], castagnoli) == binary.BigEndian.Uint32(b[total-4:]) {
			if _, err := record.Decode(b[:total]); err != nil {
				return true
			}
		}
	}
	return false
}

// compare runs both and fails if the new one allows what the old one refused, or
// refuses more than checksumOnly explains.
func compare(t *testing.T, s Stream, n uint64, tail []byte, what string) (old, now bool) {
	t.Helper()
	old = oldRefuses(s, n, tail)
	now = checkNoWholeFrame(s, n, tail) != nil
	if old && !now {
		t.Fatalf("%s (%d bytes): the old C6 refused, the new one allows", what, len(tail))
	}
	if now && !old && !checksumOnly(s, n, tail) {
		t.Fatalf("%s (%d bytes): the new C6 refuses without a reason", what, len(tail))
	}
	return old, now
}

// forceSum sets b[at:at+4] so that the CRC-32C of b is target. The CRC is affine in
// the bits of b, so 32 bits that are free give any value: Gaussian elimination.
func forceSum(b []byte, at int, target uint32) {
	clear(b[at : at+4])
	base := crc32.Checksum(b, castagnoli)
	var cols [32]uint32
	for i := range 32 {
		b[at+i/8] ^= 1 << (i % 8)
		cols[i] = crc32.Checksum(b, castagnoli) ^ base
		b[at+i/8] ^= 1 << (i % 8)
	}
	// Solve sum(x_i * cols[i]) = base ^ target.
	want := base ^ target
	rows := cols
	pick := [32]uint32{} // which original columns make up rows[i]
	for i := range 32 {
		pick[i] = 1 << i
	}
	var x uint32
	for bit, r := 31, 0; bit >= 0 && r < 32; bit-- {
		p := -1
		for i := r; i < 32; i++ {
			if rows[i]>>bit&1 == 1 {
				p = i
				break
			}
		}
		if p < 0 {
			continue
		}
		rows[r], rows[p] = rows[p], rows[r]
		pick[r], pick[p] = pick[p], pick[r]
		for i := range 32 {
			if i != r && rows[i]>>bit&1 == 1 {
				rows[i] ^= rows[r]
				pick[i] ^= pick[r]
			}
		}
		if want>>bit&1 == 1 {
			want ^= rows[r]
			x ^= pick[r]
		}
		r++
	}
	if want != 0 {
		panic("forceSum: no solution")
	}
	for i := range 32 {
		if x>>i&1 == 1 {
			b[at+i/8] ^= 1 << (i % 8)
		}
	}
}

// innerFrame is a frame of s with this sequence and total length, checksum right.
// It decodes only if payload is a real one; here it is random, so it does not.
func innerFrame(head []byte, sequence uint64, total int, r *rand.Rand) []byte {
	f := make([]byte, total)
	copy(f, head[:frameHeader])
	binary.BigEndian.PutUint64(f[88:], sequence)
	binary.BigEndian.PutUint32(f[20:], uint32(total))
	binary.BigEndian.PutUint32(f[24:], uint32(total-frameExtra))
	for i := frameHeader; i < total-4; i++ {
		f[i] = byte(r.Uint32())
	}
	binary.BigEndian.PutUint32(f[total-4:], crc32.Checksum(f[:total-4], castagnoli))
	return f
}

// TestReviewRC5SumsAreExact: before, between and replaced against crc32.Checksum at
// length 0, at every place around the kept sums, at 8 MiB and at random places.
func TestReviewRC5SumsAreExact(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 9))
	for _, size := range []int{0, 1, sumEvery - 1, sumEvery, sumEvery + 1, 3 * sumEvery, record.MaxFrame - 1, record.MaxFrame} {
		tail := make([]byte, size)
		for i := range tail {
			tail[i] = byte(r.Uint32())
		}
		s := sumTail(tail)
		if want := size/sumEvery + 1; len(s.kept) != want {
			t.Fatalf("%d bytes: %d kept sums, want %d", size, len(s.kept), want)
		}
		ends := []int{0, size}
		for k := 0; k*sumEvery <= size; k += max(1, size/sumEvery/8) {
			for _, d := range []int{-1, 0, 1} {
				if e := k*sumEvery + d; e >= 0 && e <= size {
					ends = append(ends, e)
				}
			}
		}
		for range 64 {
			ends = append(ends, r.IntN(size+1))
		}
		for _, e := range ends {
			if got, want := s.before(e), crc32.Checksum(tail[:e], castagnoli); got != want {
				t.Fatalf("%d bytes: before(%d) %08x, want %08x", size, e, got, want)
			}
			for _, from := range []int{0, e, e / 2, max(0, e-1), max(0, e-sumEvery), r.IntN(e + 1)} {
				if got, want := s.between(from, e), crc32.Checksum(tail[from:e], castagnoli); got != want {
					t.Fatalf("%d bytes: between(%d, %d) %08x, want %08x", size, from, e, got, want)
				}
			}
			if e >= frameHeader {
				head := make([]byte, frameHeader)
				for i := range head {
					head[i] = byte(r.Uint32())
				}
				want := crc32.Update(crc32.Checksum(head, castagnoli), castagnoli, tail[frameHeader:e])
				if got := s.replaced(head, e); got != want {
					t.Fatalf("%d bytes: replaced(%d) %08x, want %08x", size, e, got, want)
				}
			}
		}
	}
	// The polynomial arithmetic at its limits: a shift of every length to 2^62 agrees
	// with shifting in two halves, and a shift by 0 is the identity.
	for k := range 62 {
		n := 1 << k
		for _, sum := range []uint32{0, 1, 0xffffffff, r.Uint32()} {
			if shiftSum(sum, 0) != sum {
				t.Fatal("a shift by 0 changes the sum")
			}
			if a, b := shiftSum(sum, n), shiftSum(shiftSum(sum, n/2), n-n/2); a != b {
				t.Fatalf("shift %d of %08x: %08x, in halves %08x", n, sum, a, b)
			}
		}
	}
}

// TestReviewRC5HandMade: the old and the new C6 on tails made by hand. Whole frames
// of the stream (sequence 4 = n, which refuses, and 1-3, which do not) at every
// offset of a tail, at both ends, overlapping, cut off by the end; frame n ending at
// every magic and at every piece of one at the end; a frame whose checksum is 0;
// length fields at their limits.
func TestReviewRC5HandMade(t *testing.T) {
	_, s, _, frames := tailFixture(t, vfs.Config{})
	head, whole := frames[3][:frameHeader], frames[3]
	r := rand.New(rand.NewPCG(1, 2))
	base := func(size int) []byte {
		b := make([]byte, size)
		copy(b, head)
		for i := frameHeader; i < size; i++ {
			b[i] = byte(r.Uint32())
		}
		binary.BigEndian.PutUint32(b[20:], uint32(size+1000))
		binary.BigEndian.PutUint32(b[24:], uint32(size+1000-frameExtra))
		return b
	}
	refused, allowed := 0, 0
	count := func(old, now bool) {
		if now {
			refused++
		} else {
			allowed++
		}
		_ = old
	}
	size := 2*sumEvery + 3*len(whole)
	for _, f := range frames {
		for at := 1; at+len(f) <= size; at++ {
			b := base(size)
			copy(b[at:], f)
			count(compare(t, s, 4, b, "frame inside"))
		}
		// Cut off by the end, at every length.
		for keep := 1; keep < len(f); keep += 3 {
			b := base(size)
			copy(b[size-keep:], f[:keep])
			count(compare(t, s, 4, b, "frame cut off"))
		}
	}
	// Overlapping: frame n inside the payload of an inner frame n+1.
	outer := innerFrame(head, 5, 3*len(whole), r)
	copy(outer[len(whole):], whole)
	binary.BigEndian.PutUint32(outer[len(outer)-4:], crc32.Checksum(outer[:len(outer)-4], castagnoli))
	for at := 1; at+len(outer) <= size+len(outer); at += 13 {
		b := base(size + len(outer))
		copy(b[at:], outer)
		count(compare(t, s, 4, b, "overlapping"))
	}
	// Frame n itself ends at every magic and at every piece of one at the end.
	for end := frameExtra; end+len(frameMagic) <= size; end += 5 {
		b := base(size)
		sealAt(b, end)
		copy(b[end:], frameMagic)
		count(compare(t, s, 4, b, "ends at a magic"))
		b[end] ^= 1
		count(compare(t, s, 4, b, "ends at no magic"))
	}
	for part := range len(frameMagic) {
		for _, size := range []int{frameExtra + part, sumEvery + part, sumEvery - 1 + part, 3*sumEvery + part} {
			b := base(size)
			copy(b[size-part:], frameMagic[:part])
			sealAt(b, size-part)
			count(compare(t, s, 4, b, "ends at the end"))
		}
	}
	// A sum of 0: frame n ending at 1000 with a checksum of 0, and an inner frame
	// with a checksum of 0.
	for _, end := range []int{frameExtra, sumEvery, sumEvery + 4, 1000} {
		b := base(end + 2*len(frameMagic))
		frame := bytes.Clone(b[:end-4])
		binary.BigEndian.PutUint32(frame[20:], uint32(end))
		binary.BigEndian.PutUint32(frame[24:], uint32(end-frameExtra))
		if end-8 < frameHeader {
			continue // no payload bytes to force
		}
		forceSum(frame, end-8, 0)
		copy(b[end-8:end-4], frame[end-8:])
		binary.BigEndian.PutUint32(b[end-4:], 0)
		copy(b[end:], frameMagic)
		_, now := compare(t, s, 4, b, "checksum 0, frame n")
		if !now {
			t.Fatalf("frame n with checksum 0 ending at %d is not refused", end)
		}
	}
	inner := innerFrame(head, 4, 600, r)
	forceSum(inner[:596], 590, 0)
	binary.BigEndian.PutUint32(inner[596:], 0)
	b := base(size)
	copy(b[sumEvery-3:], inner)
	if _, now := compare(t, s, 4, b, "checksum 0, inner"); !now {
		t.Fatal("an inner frame with checksum 0 is not refused")
	}
	// Length fields at their limits: an inner header of the stream claiming 0, 147,
	// 148, the rest exactly, one more, MaxFrame, 2^32-1.
	for _, total := range []uint32{0, frameExtra - 1, frameExtra, 0, 0, record.MaxFrame, 1<<32 - 1} {
		at := sumEvery + 1
		b := base(size)
		f := innerFrame(head, 4, frameExtra, r)
		copy(b[at:], f)
		switch total {
		case 0:
			total = uint32(size - at) // exactly the rest
		}
		binary.BigEndian.PutUint32(b[at+20:], total)
		if int(total) <= size-at && total >= frameExtra {
			binary.BigEndian.PutUint32(b[at+int(total)-4:], crc32.Checksum(b[at:at+int(total)-4], castagnoli))
		}
		count(compare(t, s, 4, b, "length at a limit"))
		binary.BigEndian.PutUint32(b[at+20:], total+1)
		count(compare(t, s, 4, b, "length one more"))
	}
	t.Logf("hand-made tails: %d refused, %d allowed; the new C6 never allowed what the old refused", refused, allowed)
}

// TestReviewRC5Random: random tails of every kind of content, old against new.
func TestReviewRC5Random(t *testing.T) {
	_, s, _, frames := tailFixture(t, vfs.Config{})
	head := frames[3][:frameHeader]
	r := rand.New(rand.NewPCG(7, 11))
	both, onlyNew, neither := 0, 0, 0
	rounds := 3000
	if testing.Short() {
		rounds = 300
	}
	for round := range rounds {
		size := frameExtra + r.IntN(6*sumEvery)
		b := make([]byte, size)
		copy(b, head)
		binary.BigEndian.PutUint32(b[20:], uint32(size+r.IntN(4096)+1))
		for at := frameHeader; at < size; {
			n := 1 + r.IntN(200)
			switch r.IntN(8) {
			case 0: // random bytes
				for i := at; i < min(size, at+n); i++ {
					b[i] = byte(r.Uint32())
				}
			case 1: // magics
				for i := at; i < min(size, at+n); i++ {
					b[i] = frameMagic[(i-at)%len(frameMagic)]
				}
			case 2: // a header of the stream with a random sequence and length
				h := bytes.Clone(head)
				binary.BigEndian.PutUint64(h[88:], uint64(r.IntN(8)))
				binary.BigEndian.PutUint32(h[20:], uint32(r.IntN(size+10)))
				n = copy(b[at:], h)
			case 3: // a real frame
				n = copy(b[at:], frames[r.IntN(len(frames))])
			case 4: // an undecodable frame with its right checksum
				n = copy(b[at:], innerFrame(head, uint64(r.IntN(8)), frameExtra+r.IntN(300), r))
			case 5: // frame n ends here
				if at >= frameExtra && at+len(frameMagic) <= size && r.IntN(4) == 0 {
					sealAt(b, at)
					n = copy(b[at:], frameMagic)
				}
			case 6: // zeros
				clear(b[at:min(size, at+n)])
			case 7: // a piece of a magic
				n = copy(b[at:], frameMagic[:1+r.IntN(len(frameMagic)-1)])
			}
			at += max(n, 1)
		}
		old, now := compare(t, s, 4, b, "random tail")
		switch {
		case old && now:
			both++
		case now:
			onlyNew++
		default:
			neither++
		}
		_ = round
	}
	t.Logf("%d random tails: both refuse %d, only the new one (checksum right, not decodable) %d, neither %d", rounds, both, onlyNew, neither)
}

// TestReviewRC5LargestTail: 8 MiB with one whole frame at a kept sum, one cut off
// by the end, and frame n ending at a magic just before the end; old against new.
func TestReviewRC5LargestTail(t *testing.T) {
	_, s, _, frames := tailFixture(t, vfs.Config{})
	whole := frames[3]
	r := rand.New(rand.NewPCG(3, 4))
	size := record.MaxFrame - 1
	b := make([]byte, size)
	for i := range b {
		b[i] = byte(r.Uint32())
	}
	copy(b, whole[:frameHeader])
	binary.BigEndian.PutUint32(b[20:], uint32(size+1))
	b0 := bytes.Clone(b)
	if old, now := compare(t, s, 4, b, "8 MiB, nothing"); old || now {
		t.Fatalf("8 MiB of random bytes refused: old %v, new %v", old, now)
	}
	for _, at := range []int{sumEvery * 4096, size - len(whole)} {
		b := bytes.Clone(b0)
		copy(b[at:], whole)
		if _, now := compare(t, s, 4, b, "8 MiB, frame inside"); !now {
			t.Fatalf("8 MiB, frame at %d not refused", at)
		}
	}
	for _, end := range []int{size - len(frameMagic), size - 3, size} {
		b := bytes.Clone(b0)
		sealAt(b, end)
		copy(b[end:], frameMagic)
		if _, now := compare(t, s, 4, b, "8 MiB, frame n ends"); !now {
			t.Fatalf("8 MiB, frame n ending at %d not refused", end)
		}
	}
}
