package powercut

import (
	"encoding/binary"
	"math/rand/v2"
)

// The script that fills a dataset. ZFS keeps a part of a write that ran out of space
// only if the write begins at a record border and is a whole number of records, more
// than one (measured on FreeBSD 15.1 with 128K records; any other write is kept whole or
// not at all). So each long frame is exactly 64 KiB, four records of 16K, and a short
// write before it, the pad, brings it to a record border. The largest frame of a client's
// write is 66 KB, for the service takes 64 KiB at once: with 128K records no write can
// fail inside a frame.
const (
	// padBorder is the record size of the datasets where a frame may be cut.
	padBorder = 16 << 10
	// writeFrame is what the journal adds to the data of a write.
	writeFrame = 528
	// longWrite makes a frame of 64 KiB.
	longWrite = 64<<10 - writeFrame
	// openFrame precedes the frame of a write (HANDLE_PIN); the other two follow it
	// (COMMIT and HANDLE_RELEASE). TestLongFramesLieOnRecordBorders holds the sizes.
	openFrame  = 229
	afterWrite = 495 + 230
	// padNumber is the only part of the pad's file that changes.
	padNumber = 8
)

// padLength is how much data a pad needs so that the long frame after it begins at a
// record border, if the journal file has size bytes now. A new segment in between moves
// the frame; the next pad corrects that.
func padLength(size int64) int64 {
	end := size + openFrame + writeFrame + afterWrite + openFrame
	n := (padBorder - end%padBorder) % padBorder
	if n < padNumber {
		n += padBorder
	}
	return n
}

// NewFill starts the script that fills a dataset: two files, then a pad and a long write
// in turn. The long writes go to random places of one file of 4 MiB.
func NewFill(seed uint64) *Script {
	s := NewScript(seed)
	s.fills = true
	return s
}

func (s *Script) nextFill() Op {
	const name, pad, blocks = "full", "pad", 64
	s.next++
	switch {
	case s.next == 1:
		return Op{Kind: "create", Name: name}
	case s.next == 2:
		return Op{Kind: "create", Name: pad}
	case s.next%2 == 1:
		// The first one writes the whole file. After that the length does not
		// matter: only the number differs from what is there.
		return Op{Kind: "write", Name: pad, Data: padData(s.next), Pad: s.next > 3}
	}
	// The next block at the end, or one that exists: no write leaves a gap.
	at := s.rng.IntN(min(len(s.model[name])/longWrite+1, blocks))
	o := Op{Kind: "write", Name: name, Off: int64(at) * longWrite, Data: make([]byte, longWrite)}
	fill(s.rng, o.Data)
	return o
}

func padData(n int) []byte {
	b := make([]byte, padBorder+padNumber)
	fill(rand.New(rand.NewPCG(1, 0xad)), b)
	binary.BigEndian.PutUint64(b, uint64(n))
	return b
}
