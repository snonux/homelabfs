package index

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"reflect"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Storage step S4b, commit B2: the checkpoint record (meta/state) version 1
// of design 4.1. At S4 it is written and reread (C5) but trusted for nothing.

func sampleCheckpoint() Checkpoint {
	pos := fsapi.Position{Volume: u(1), Generation: u(2), Configuration: u(3), Epoch: 4, Sequence: 77}
	return Checkpoint{
		Epoch:   12,
		Through: Mark{Frame: FrameRef{StreamKind: 1, Position: pos, SHA256: [32]byte{1}}, History: [32]byte{2}, Prefix: [32]byte{3}, Slots: 77},
		Applied: FrameRef{StreamKind: 1, Position: pos, SHA256: [32]byte{4}},
		Totals: Totals{Objects: 1, Retired: 2, Names: 3, Removed: 4, Pins: 5, ActivePins: 6, Receipts: 7, Orphans: 8,
			LogicalBytes: Wide{Hi: 1, Lo: 2}, OrphanBytes: Wide{Lo: 9}},
		Clean:    true,
		Digests:  Digests{Catalog: {1}, Payload: {2}, Ledgers: {3}, Derived: {4}},
		LastPass: fsapi.Timestamp{Seconds: 1700000000, Nanoseconds: 5},
	}
}

func TestCheckpointRoundTrip(t *testing.T) {
	floor := sampleCheckpoint()
	r := u(9)
	floor.Floor = Mark{Frame: FrameRef{StreamKind: 2, Reporter: &r, Position: floor.Applied.Position}, Slots: 3}
	floor.NextFloor = floor.Through
	for name, c := range map[string]Checkpoint{"genesis": {}, "sample": sampleCheckpoint(), "floors": floor} {
		v := mustEncode(t, c)
		got, err := DecodeCheckpoint(v)
		if err != nil || !reflect.DeepEqual(got, c) {
			t.Fatalf("%s: %v\n got %+v\nwant %+v", name, err, got, c)
		}
		if !bytes.Equal(mustEncode(t, got), v) {
			t.Fatalf("%s: not canonical", name)
		}
	}
}

// reseal rewrites the trailing CRC32C after a deliberate change, so a test
// reaches the check behind the CRC.
func reseal(v []byte) []byte {
	body := v[:len(v)-4]
	return binary.BigEndian.AppendUint32(bytes.Clone(body), crc32.Checksum(body, castagnoli))
}

func TestCheckpointRefusals(t *testing.T) {
	good := mustEncode(t, sampleCheckpoint())
	cleanAt := len(good) - 4 - 12 - 4*32 - 1
	none := mustEncode(t, Checkpoint{})
	for name, c := range map[string]struct {
		v    []byte
		want error
	}{
		"empty":               {nil, ErrCorrupt},
		"short":               {good[:5], ErrCorrupt},
		"bad CRC":             {withByte(good, 10, good[10]^1), ErrCorrupt},
		"CRC flipped":         {withByte(good, len(good)-1, good[len(good)-1]^1), ErrCorrupt},
		"truncated, resealed": {reseal(append(bytes.Clone(good[:len(good)-5]), 0, 0, 0, 0)), ErrCorrupt},
		"trailing, resealed":  {reseal(append(append(bytes.Clone(good[:len(good)-4]), 0), 0, 0, 0, 0)), ErrCorrupt},
		"version 0":           {reseal(withByte(good, 1, 0)), ErrVersion},
		"version 2":           {reseal(withByte(good, 1, 2)), ErrVersion},
		"version 0x101":       {reseal(withByte(good, 0, 1)), ErrVersion},
		"clean flag 2":        {reseal(withByte(good, cleanAt, 2)), ErrCorrupt},
		"mark flag 2":         {reseal(withByte(none, 2+8, 2)), ErrCorrupt},
		// The CRC is checked before the version: a damaged record of
		// another version is corrupt.
		"version 2, bad CRC": {badCRC(reseal(withByte(good, 1, 2))), ErrCorrupt},
	} {
		if _, err := DecodeCheckpoint(c.v); !errors.Is(err, c.want) {
			t.Errorf("%s: got %v, want %v", name, err, c.want)
		}
	}
}

func badCRC(v []byte) []byte { return withByte(v, len(v)-1, v[len(v)-1]^1) }

// The encoder refuses what the decoder could not read back: a mark or an
// applied reference that is not zero but has no frame (stream kind 0).
func TestCheckpointEncoderRefusesUndecodable(t *testing.T) {
	r := u(5)
	for name, c := range map[string]Checkpoint{
		"through slots only":  {Through: Mark{Slots: 3}},
		"floor history only":  {Floor: Mark{History: [32]byte{1}}},
		"next floor kind 0":   {NextFloor: Mark{Frame: FrameRef{SHA256: [32]byte{2}}}},
		"applied reporter, 0": {Applied: FrameRef{Reporter: &r}},
	} {
		if v, err := EncodeCheckpoint(c); !errors.Is(err, ErrInvalid) || v != nil {
			t.Errorf("%s: got %x, %v", name, v, err)
		}
	}
}

func mustEncode(t testing.TB, c Checkpoint) []byte {
	t.Helper()
	v, err := EncodeCheckpoint(c)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// The record is stored under meta/state with the index's own seal on top;
// a damaged stored record is refused by the index before the codec.
func TestCheckpointStoredInMeta(t *testing.T) {
	implsV2(t, func(t *testing.T, ix Index) {
		c := sampleCheckpoint()
		if err := ix.Update(func(w Writer) error { return w.Put(Meta, StateKey, mustEncode(t, c)) }); err != nil {
			t.Fatal(err)
		}
		var got Checkpoint
		if err := ix.View(func(r Reader) error {
			v, ok, e := r.Get(Meta, StateKey)
			if e != nil || !ok {
				return errors.Join(e, errors.New("no state"))
			}
			got, e = DecodeCheckpoint(v)
			return e
		}); err != nil || !reflect.DeepEqual(got, c) {
			t.Fatalf("%v %+v", err, got)
		}
	})
}

func FuzzDecodeCheckpoint(f *testing.F) {
	for _, c := range []Checkpoint{{}, sampleCheckpoint()} {
		v := mustEncode(f, c)
		f.Add(v)
		f.Add(v[:len(v)/2])
		f.Add(reseal(withByte(v, 1, 2)))
	}
	f.Fuzz(func(t *testing.T, v []byte) {
		c, err := DecodeCheckpoint(v)
		if err != nil {
			if !errors.Is(err, ErrCorrupt) && !errors.Is(err, ErrVersion) {
				t.Fatalf("refusal is neither ErrCorrupt nor ErrVersion: %v", err)
			}
			return
		}
		if !bytes.Equal(mustEncode(t, c), v) {
			t.Fatalf("accepted a non-canonical record %x", v)
		}
	})
}
