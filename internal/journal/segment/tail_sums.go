package segment

import "hash/crc32"

// C6 needs the CRC-32C of very many stretches of one tail: one for each magic in
// it. Read anew each time, that is the square of the tail's length (task rc5: three
// and a half minutes for 8 MiB). A CRC is linear, so the sum of any stretch follows
// exactly from the sums of two beginnings of the tail. Nothing is estimated or
// left out here: the results are those of crc32.Checksum, bit for bit.

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

// sumEvery is the distance of the sums that are kept. A sum in between costs
// reading less than that.
const sumEvery = 1 << 10

// tailSums has the checksum of tail[:i*sumEvery] at kept[i].
type tailSums struct {
	tail []byte
	kept []uint32
}

func sumTail(tail []byte) tailSums {
	s := tailSums{tail, make([]uint32, 1, len(tail)/sumEvery+1)}
	for at := sumEvery; at <= len(tail); at += sumEvery {
		s.kept = append(s.kept, crc32.Update(s.kept[len(s.kept)-1], castagnoli, tail[at-sumEvery:at]))
	}
	return s
}

// before is the checksum of tail[:end].
func (s tailSums) before(end int) uint32 {
	i := end / sumEvery
	return crc32.Update(s.kept[i], castagnoli, s.tail[i*sumEvery:end])
}

// between is the checksum of tail[from:end]: the sum up to end without what the
// bytes before from add to it.
func (s tailSums) between(from, end int) uint32 {
	return s.before(end) ^ shiftSum(s.before(from), end-from)
}

// replaced is the checksum of head and then tail[len(head):end], for a head that
// stands for the first bytes of the tail.
func (s tailSums) replaced(head []byte, end int) uint32 {
	return s.before(end) ^ shiftSum(s.before(len(head))^crc32.Checksum(head, castagnoli), end-len(head))
}

// Sums are polynomials over GF(2) modulo the one of CRC-32C, with the highest bit
// for x^0. A byte behind the summed ones multiplies their part of the sum by x^8.

// byteShifts[k] is x^(8*2^k), so what 2^k bytes multiply by. An int length has
// fewer than 64 bits.
var byteShifts = func() (shifts [64]uint32) {
	shifts[0] = 1 << (31 - 8)
	for k := 1; k < len(shifts); k++ {
		shifts[k] = mulSums(shifts[k-1], shifts[k-1])
	}
	return shifts
}()

// shiftSum is the part that bytes with this sum have in the sum of them and n more.
func shiftSum(sum uint32, n int) uint32 {
	for k := 0; n > 0; k, n = k+1, n>>1 {
		if n&1 != 0 {
			sum = mulSums(byteShifts[k], sum)
		}
	}
	return sum
}

// mulSums multiplies two polynomials.
func mulSums(a, b uint32) (product uint32) {
	for ; a != 0; a <<= 1 {
		product ^= b & -(a >> 31)
		b = b>>1 ^ crc32.Castagnoli&-(b&1)
	}
	return product
}
