package record

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

type t62WireSample struct {
	of   reflect.Type
	data []byte
}

// The walk over every record type of before says and leaves exactly what it did: the
// transcript of about 100,000 damaged payloads has the hash that bfc46988 gives, the last
// commit before the change of wire.go. In it, for each payload: the error text, what was
// decoded up to the error, and the bytes and the error of writing that half-decoded value.
// The file compiles at bfc46988 too; that is how the hash was made.
func TestReviewT62WireSaysWhatItSaid(t *testing.T) {
	const want = "00b400c00e864b2acbdfbb1117eeaf6efb6a8f1675c13bef52244711c3b013f9"
	var samples []t62WireSample
	seen := map[reflect.Type]bool{}
	add := func(v any) {
		b, err := marshal(v)
		if err != nil {
			b = make([]byte, 400) // no fixture: begin with zeros
		}
		seen[reflect.TypeOf(v)] = true
		samples = append(samples, t62WireSample{reflect.TypeOf(v), b})
	}
	f := newControlFixture(t)
	for _, c := range append(f.all(), f.transactions()...) {
		add(c.Payload)
		add(c.Header)
	}
	for _, r := range recordFixtures(t) {
		add(r.Payload)
	}
	addT62Golden(t, add)
	for _, p := range NormalPayloads() {
		switch p.(type) { // came after the transcript, and have their own tests
		case PartnerKept, SequencerJournals:
			continue
		}
		if !seen[reflect.TypeOf(p)] {
			add(p)
		}
	}
	for kind := uint16(1); kind <= 48; kind++ {
		// Preserve the original sequence of edits. Later controls
		// each have coverage in their own transcripts below.
		switch kind {
		case ControlStageRequestKind, ControlStageChunkKind, ControlBarrierRequestKind, ControlBarrierCutKind, ControlBarrierDoneKind:
			continue
		}
		if p := controlPayload(kind); p != nil && !seen[reflect.TypeOf(p)] {
			add(p)
		}
	}
	add(NormalAuthority{})
	add(InternalRequest{})

	if len(seen) < 103 {
		t.Fatal("too few types", len(seen))
	}
	checkT62Transcript(t, samples, want, 10000, 60)
}

func addT62Golden(t *testing.T, add func(any)) {
	t.Helper()
	names, err := filepath.Glob("testdata/normal3_*.hex")
	if err != nil || len(names) < 10 {
		t.Fatal(names, err)
	}
	slices.Sort(names)
	for _, name := range names {
		text, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		b, err := hex.DecodeString(string(slices.DeleteFunc(text, func(c byte) bool { return c == '\n' || c == ' ' })))
		if err != nil {
			t.Fatal(name, err)
		}
		if r, err := DecodeNormal(b); err == nil {
			add(r.Payload)
		}
	}
}

func TestBarrierControlWireTranscript(t *testing.T) {
	const want = "3dbe80b3de04ad38b12b54966e875e269883be84d1ab23f29ebb5a1d336c453d"
	f := newControlFixture(t)
	ref := f.result
	ref.Kind = NormalBarrierKind
	var samples []t62WireSample
	for i, v := range []any{
		BarrierRequest{}, BarrierCut{}, BarrierDone{},
		BarrierRequest{Operation: f.g.Operation, Origin: f.g.Origin, Scope: 4},
		f.syncCut(), BarrierDone{Operation: f.g.Operation, Barrier: &ref},
		BarrierDone{Operation: f.g.Operation}, BarrierDone{Operation: f.g.Operation, Code: 17},
	} {
		if i < 3 && reflect.TypeOf(controlPayload(uint16(15+i))) != reflect.TypeOf(v) {
			t.Fatalf("control %d must be %T", 15+i, v)
		}
		b, err := marshal(v)
		if err != nil {
			if i >= 3 {
				t.Fatal(err)
			}
			b = make([]byte, 400)
		}
		samples = append(samples, t62WireSample{reflect.TypeOf(v), b})
	}
	checkT62Transcript(t, samples, want, 1575, 10)
}

func TestStageControlWireTranscript(t *testing.T) {
	const want = "263158680ea76c6d5cc2a4ef895f7bdf5d00b4518685f527086d11618769228d"
	if _, ok := controlPayload(32).(StageRequest); !ok {
		t.Fatal("control 32 must be StageRequest")
	}
	if _, ok := controlPayload(33).(StageChunk); !ok {
		t.Fatal("control 33 must be StageChunk")
	}
	var samples []t62WireSample
	for _, v := range []any{
		StageRequest{}, StageChunk{},
		StageRequest{Checkpoint: Hash{1}, Part: 2, Artifact: "base", Count: 1},
		StageChunk{Checkpoint: Hash{1}, Part: 2, Artifact: "base", Length: 3, Data: []byte("abc")},
	} {
		b, err := marshal(v)
		if err != nil {
			b = make([]byte, 400) // same fallback as the original walk
		}
		samples = append(samples, t62WireSample{reflect.TypeOf(v), b})
	}
	checkT62Transcript(t, samples, want, 600, 7)
}

func checkT62Transcript(t *testing.T, samples []t62WireSample, want string, minPartial, minTexts int) {
	t.Helper()
	h, random := sha256.New(), rand.New(rand.NewPCG(6, 2))
	texts, cases, partial := map[string]bool{}, 0, 0
	for _, s := range samples {
		for i := range 700 {
			b := slices.Clone(s.data)
			if len(b) == 0 {
				b = []byte{0}
			}
			switch at := random.IntN(len(b)); i % 5 {
			case 0:
				if i > 0 {
					b[at] ^= 1 << random.IntN(8)
				}
			case 1:
				b = b[:at]
			case 2:
				b[at] = byte(random.IntN(4))
			case 3:
				if at+4 <= len(b) {
					binary.BigEndian.PutUint32(b[at:], uint32(random.IntN(6)))
				}
			case 4:
				b = append(b, 1)
			}
			v := reflect.New(s.of)
			err := unmarshal(b, v.Interface(), false)
			half, jerr := json.Marshal(v.Interface())
			out, werr := marshal(v.Elem().Interface())
			_, _ = fmt.Fprintf(h, "%v|%v|%s|%v|%x|%v\n", s.of, err, half, jerr, out, werr)
			if err != nil {
				texts[err.Error()] = true
				if !v.Elem().IsZero() {
					partial++
				}
			}
			cases++
		}
	}
	got := hex.EncodeToString(h.Sum(nil))
	t.Logf("%d payloads, %d half decoded, %d error texts, %s", cases, partial, len(texts), got)
	if partial < minPartial || len(texts) < minTexts {
		t.Fatal("the attack is too thin")
	}
	if got != want {
		t.Fatalf("another transcript: %s", got)
	}
}
