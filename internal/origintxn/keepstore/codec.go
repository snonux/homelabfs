package keepstore

import (
	"encoding/binary"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
)

// The bytes of one record, version 1, with every number in big endian: the magic; the
// authority; the holder's node and incarnation; the missing node; the fence; one byte 0, or 1
// and the eight bytes of EndsAt; the number of frames in four bytes; and each frame behind
// its length in four bytes. There is one encoding of a record, and its hash is the file's name.
const magic = "HFSKEPT\x01"

const fixed = len(magic) + 32 + 16 + 16 + 16 + 32 + 1

var errForm = errors.New("not a record of version 1")

// valid refuses what no recovery hands over, on the way in and out.
func valid(e origintxn.Equivalent) error {
	if e.Authority == (record.Hash{}) || e.Missing == (record.UUID{}) {
		return errors.New("no authority or no node")
	}
	if e.EndsAt != nil && (len(e.Frames) > 0 || e.Fence != (record.Hash{})) {
		return errors.New("a place with frames or a fence")
	}
	return nil
}

func encode(e origintxn.Equivalent) ([]byte, error) {
	if err := valid(e); err != nil {
		return nil, err
	}
	out := make([]byte, 0, fixed+4)
	out = append(out, magic...)
	out = append(out, e.Authority[:]...)
	out = append(out, e.Holder.Node[:]...)
	out = append(out, e.Holder.Incarnation[:]...)
	out = append(out, e.Missing[:]...)
	out = append(out, e.Fence[:]...)
	if e.EndsAt == nil {
		out = append(out, 0)
	} else {
		out = binary.BigEndian.AppendUint64(append(out, 1), *e.EndsAt)
	}
	out = binary.BigEndian.AppendUint32(out, uint32(len(e.Frames))) //nolint:gosec // each frame has bytes, checked below
	for i, f := range e.Frames {
		if len(f) == 0 || len(f) > record.MaxFrame {
			return nil, fmt.Errorf("frame %d has %d bytes", i, len(f))
		}
		out = append(binary.BigEndian.AppendUint32(out, uint32(len(f))), f...) //nolint:gosec // at most MaxFrame
	}
	return out, nil
}

func decode(raw []byte) (e origintxn.Equivalent, err error) {
	take := func(n int) []byte {
		if len(raw) < n {
			err, raw = errForm, nil
			return make([]byte, n)
		}
		out := raw[:n:n]
		raw = raw[n:]
		return out
	}
	if len(raw) < fixed || string(take(len(magic))) != magic {
		return e, errForm
	}
	copy(e.Authority[:], take(32))
	copy(e.Holder.Node[:], take(16))
	copy(e.Holder.Incarnation[:], take(16))
	copy(e.Missing[:], take(16))
	copy(e.Fence[:], take(32))
	switch take(1)[0] {
	case 0:
	case 1:
		at := binary.BigEndian.Uint64(take(8))
		e.EndsAt = &at
	default:
		return e, errForm
	}
	for range binary.BigEndian.Uint32(take(4)) {
		n := binary.BigEndian.Uint32(take(4))
		if err != nil || n == 0 || n > record.MaxFrame || int(n) > len(raw) {
			return e, errForm
		}
		e.Frames = append(e.Frames, take(int(n)))
	}
	if err != nil || len(raw) != 0 {
		return e, errForm
	}
	return e, valid(e)
}
