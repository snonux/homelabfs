package record

// Attacks of the independent review of "one decode for each frame" (docs/reviews/REVIEW-ad5-one-decode.md, task ad5). The comparison with
// the codec before it needed a copy of that and is not here.

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func framesOfReview(t *testing.T) map[string][]byte {
	t.Helper()
	g := normalFixture(t)
	grant, err := EncodeNormal(normalRecord(g, false, 7, g))
	if err != nil {
		t.Fatal(err)
	}
	fragment, err := EncodeNormal(normalRecord(g, true, 8, OriginFragment{GrantBytes: grant}))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{"grant": grant, "fragment": fragment}
	files, err := os.ReadDir("testdata")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if name, ok := strings.CutSuffix(f.Name(), ".hex"); ok {
			if raw := golden(t, name); bytes.HasPrefix(raw, []byte("HFSNREC\x00")) {
				out[name] = raw
			}
		}
	}
	return out
}

func resealed(raw []byte) []byte {
	binary.BigEndian.PutUint32(raw[len(raw)-4:], crc32.Checksum(raw[:len(raw)-4], crc32.MakeTable(crc32.Castagnoli)))
	return raw
}

// Many readers and writers meet types that nobody walked before. Run it with -race.
func TestReviewOneDecodeColdPlansAtOnce(t *testing.T) {
	frames := framesOfReview(t)
	for range 20 {
		structPlans.Clear()
		minimums.Clear()
		tagRules.Clear()
		var all sync.WaitGroup
		for name, raw := range frames {
			for range 3 {
				all.Go(func() {
					f, err := DecodeNamed(raw)
					if err != nil {
						t.Error(name, err)
						return
					}
					if again, err := EncodeNormal(f.NormalRecord); err != nil || !bytes.Equal(again, raw) {
						t.Error(name, "is encoded otherwise", err)
					}
				})
			}
		}
		all.Wait()
	}
}

// Each byte of a frame is altered, with a right checksum. Then DecodeNamed takes what DecodeNormal takes, with the same names, PlaceOf
// refuses none of these, and no record has a byte of the buffer in it: that is written over.
func TestReviewOneDecodeAlteredFrames(t *testing.T) {
	taken, refused, placeOnly := 0, 0, 0
	for name, raw := range framesOfReview(t) {
		for at := 8; at < len(raw)-4; at++ {
			for _, bit := range []byte{1, 0x80} {
				b := bytes.Clone(raw)
				b[at] ^= bit
				resealed(b)
				want, err := DecodeNormal(b)
				ref, also := NormalReference(b)
				got, named := DecodeNamed(b)
				place, header := PlaceOf(b)
				if (err == nil) != (named == nil) || (err == nil) != (also == nil) || err != nil && err.Error() != named.Error() {
					t.Fatalf("%s, byte %d: %v, %v and %v", name, at, err, also, named)
				}
				if err != nil {
					if refused++; header == nil {
						placeOnly++
					}
					continue
				}
				taken++
				if header != nil || place.Ref(b) != ref || got.Ref != ref {
					t.Fatalf("%s, byte %d: %+v, %+v, %+v, %v", name, at, ref, got.Ref, place, header)
				}
				clear(b)
				if !reflect.DeepEqual(got.NormalRecord, want) {
					t.Fatalf("%s, byte %d: the record is another one, or it changes with the buffer", name, at)
				}
			}
		}
	}
	if t.Logf("%d taken, %d refused, %d of these have a place", taken, refused, placeOnly); taken < 100 || placeOnly < 100 {
		t.Fatal("too few")
	}
}
