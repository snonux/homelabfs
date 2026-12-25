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

// The walk over every record type of before says and leaves exactly what it did: the
// transcript of about 100,000 damaged payloads has the hash that bfc46988 gives, the last
// commit before the change of wire.go. In it, for each payload: the error text, what was
// decoded up to the error, and the bytes and the error of writing that half-decoded value.
// The file compiles at bfc46988 too; that is how the hash was made.
func TestReviewT62WireSaysWhatItSaid(t *testing.T) {
	const want = "00b400c00e864b2acbdfbb1117eeaf6efb6a8f1675c13bef52244711c3b013f9"
	type sample struct {
		of   reflect.Type
		data []byte
	}
	var samples []sample
	seen := map[reflect.Type]bool{}
	add := func(v any) {
		b, err := marshal(v)
		if err != nil {
			b = make([]byte, 400) // no fixture: begin with zeros
		}
		seen[reflect.TypeOf(v)] = true
		samples = append(samples, sample{reflect.TypeOf(v), b})
	}
	f := newControlFixture(t)
	for _, c := range append(f.all(), f.transactions()...) {
		add(c.Payload)
		add(c.Header)
	}
	for _, r := range recordFixtures(t) {
		add(r.Payload)
	}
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
	for _, p := range NormalPayloads() {
		if !seen[reflect.TypeOf(p)] {
			add(p)
		}
	}
	for kind := uint16(1); kind <= 48; kind++ {
		if p := controlPayload(kind); p != nil && !seen[reflect.TypeOf(p)] {
			add(p)
		}
	}
	add(NormalAuthority{})
	add(InternalRequest{})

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
	t.Logf("%d types, %d payloads, %d half decoded, %d error texts, %s", len(seen), cases, partial, len(texts), got)
	if len(seen) < 60 || partial < 10000 || len(texts) < 60 {
		t.Fatal("the attack is too thin")
	}
	if got != want {
		t.Fatalf("another transcript: %s", got)
	}
}
