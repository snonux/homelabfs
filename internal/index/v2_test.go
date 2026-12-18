package index

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	bolt "go.etcd.io/bbolt"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Storage step S4b, commit B1 (docs/design/Storage-core-S4-plan.md 2.2):
// layout V2 (HFSIDX 2.0), its value codecs and the local set digests. No
// caller writes V2 yet; these tests pin the format on both implementations.

func implsV2(t *testing.T, fn func(t *testing.T, ix Index)) {
	t.Run("model", func(t *testing.T) { fn(t, NewModelLayout(true, V2)) })
	t.Run("bolt", func(t *testing.T) {
		ix, err := OpenBolt(filepath.Join(t.TempDir(), "index.db"), BoltOptions{NoSync: true, Layout: V2})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ix.Close() })
		fn(t, ix)
	})
}

func u(n byte) fsapi.UUID { return fsapi.UUID{15: n, 0: 0x40} }

func oid(n byte) fsapi.ObjectID { return fsapi.ObjectID{Home: u(1), Allocation: u(n)} }

func sampleObject() ObjectRecord {
	return ObjectRecord{
		Descriptor: Descriptor{Object: oid(9), Kind: fsapi.Regular, Creation: u(3)},
		Attr: fsapi.Attr{Object: oid(9), Kind: fsapi.Regular, UID: 1000, GID: 100, Mode: 0o4755, Size: -1 << 62, Nlink: 2, Revision: 7,
			Atime: fsapi.Timestamp{Seconds: -5, Nanoseconds: 999999999}, Mtime: fsapi.Timestamp{Seconds: 1 << 40}, Ctime: fsapi.Timestamp{Nanoseconds: 1}},
		Text:           []byte("link\x00text"),
		LedgerRevision: 3,
		References:     []Reference{{Parent: oid(1), Name: "a", Revision: 1}, {Parent: fsapi.ObjectID{Home: u(2), Allocation: u(5)}, Name: "\xffb", Revision: 9}},
		Parent:         &Parent{Revision: 4, Object: oid(1), EntryRevision: 6},
	}
}

func samplePin(active bool) PinRecord {
	p := PinRecord{Object: oid(9), Generation: u(5), Incarnation: u(6), Active: active}
	if !active {
		r, i := u(7), u(8)
		p.Release = &FrameRef{StreamKind: 2, Reporter: &r, ReporterIncarnation: &i, Position: fsapi.Position{Volume: u(1), Generation: u(2), Configuration: u(3), Epoch: 4, Sequence: 99}, SHA256: [32]byte{1, 31: 2}}
	}
	return p
}

// codecCase is one value codec: its sample values and a decode that
// re-encodes what it accepts.
type codecCase struct {
	samples [][]byte
	recode  func([]byte) ([]byte, error)
}

func codecs() map[string]codecCase {
	obj := func(v []byte) ([]byte, error) { o, err := DecodeObject(v); return EncodeObject(o), err }
	ent := func(v []byte) ([]byte, error) { r, err := DecodeEntry(v); return EncodeEntry(r), err }
	rev := func(v []byte) ([]byte, error) { r, err := DecodeRevision(v); return EncodeRevision(r), err }
	pin := func(v []byte) ([]byte, error) { r, err := DecodePin(v); return EncodePin(r), err }
	ret := func(v []byte) ([]byte, error) { r, err := DecodeDescriptor(v); return EncodeDescriptor(r), err }
	op := func(v []byte) ([]byte, error) { r, err := DecodeReceipt(v); return EncodeReceipt(r), err }
	bare := sampleObject()
	bare.Text, bare.References, bare.Parent = nil, nil, nil
	ownerRelease := samplePin(false)
	ownerRelease.Release.Reporter, ownerRelease.Release.ReporterIncarnation = nil, nil
	return map[string]codecCase{
		"object":     {[][]byte{EncodeObject(sampleObject()), EncodeObject(bare)}, obj},
		"entry":      {[][]byte{EncodeEntry(EntryRecord{Revision: 5, Target: oid(9)})}, ent},
		"revision":   {[][]byte{EncodeRevision(1 << 63)}, rev},
		"pin":        {[][]byte{EncodePin(samplePin(true)), EncodePin(samplePin(false)), EncodePin(ownerRelease)}, pin},
		"descriptor": {[][]byte{EncodeDescriptor(Descriptor{Object: oid(9), Kind: fsapi.Symlink, Creation: u(3)})}, ret},
		"receipt":    {[][]byte{EncodeReceipt(ReceiptRecord{ID: u(4), SHA256: [32]byte{9}})}, op},
	}
}

func TestValueCodecsRoundTrip(t *testing.T) {
	o := sampleObject()
	got, err := DecodeObject(EncodeObject(o))
	if err != nil || !reflect.DeepEqual(got, o) {
		t.Fatalf("object round trip: %v\n got %+v\nwant %+v", err, got, o)
	}
	for _, p := range []PinRecord{samplePin(true), samplePin(false)} {
		if got, err := DecodePin(EncodePin(p)); err != nil || !reflect.DeepEqual(got, p) {
			t.Fatalf("pin round trip: %v %+v", err, got)
		}
	}
	for name, c := range codecs() {
		for i, v := range c.samples {
			out, err := c.recode(v)
			if err != nil || !bytes.Equal(out, v) {
				t.Fatalf("%s sample %d: %v", name, i, err)
			}
		}
	}
}

// Every proper prefix and every one-byte extension of a valid value is
// refused, as are flags other than 0 and 1 and counts past the end.
func TestValueCodecsRefuse(t *testing.T) {
	for name, c := range codecs() {
		for i, v := range c.samples {
			for n := range len(v) {
				if _, err := c.recode(v[:n]); !errors.Is(err, ErrCorrupt) {
					t.Fatalf("%s sample %d: %d-byte prefix: %v", name, i, n, err)
				}
			}
			if _, err := c.recode(append(bytes.Clone(v), 0)); !errors.Is(err, ErrCorrupt) {
				t.Fatalf("%s sample %d: trailing byte: %v", name, i, err)
			}
		}
	}
	active := EncodePin(samplePin(true))
	bad := map[string][]byte{
		"pin active flag 2":     withByte(active, 32+32, 2),
		"pin release flag 2":    withByte(active, 32+32+1, 2),
		"object parent flag 2":  withByte(EncodeObject(sampleObject()), len(EncodeObject(sampleObject()))-49, 2),
		"object references 1e9": objectWithRefCount(1e9),
	}
	released := EncodePin(samplePin(false))
	bad["frame flags 4"] = withByte(released, 32+32+2+1, 4)
	both := samplePin(false)
	both.Active = true
	bad["active pin with release"] = EncodePin(both)
	for name, v := range bad {
		_, e1 := DecodePin(v)
		_, e2 := DecodeObject(v)
		if !errors.Is(e1, ErrCorrupt) || !errors.Is(e2, ErrCorrupt) {
			t.Fatalf("%s: pin %v object %v", name, e1, e2)
		}
	}
}

func withByte(v []byte, i int, b byte) []byte {
	v = bytes.Clone(v)
	v[i] = b
	return v
}

// objectWithRefCount is a bare object whose reference count claims n.
func objectWithRefCount(n uint32) []byte {
	o := sampleObject()
	o.Text, o.References, o.Parent = nil, nil, nil
	v := EncodeObject(o)
	at := len(v) - 1 - 4 // count, then the parent flag
	v[at], v[at+1], v[at+2], v[at+3] = byte(n>>24), byte(n>>16), byte(n>>8), byte(n)
	return v
}

func TestKeysRoundTripAndRefuse(t *testing.T) {
	if a, err := ParseAllocationKey(AllocationKey(u(3))); err != nil || a != u(3) {
		t.Fatal(a, err)
	}
	if p, n, err := ParseNameKey(NameKey(u(3), "\x00x")); err != nil || p != u(3) || n != "\x00x" {
		t.Fatal(p, n, err)
	}
	if a, b, err := ParsePairKey(PairKey(u(3), u(4))); err != nil || a != u(3) || b != u(4) {
		t.Fatal(a, b, err)
	}
	if s, err := ParseSlot(SlotKey(1 << 60)); err != nil || s != 1<<60 {
		t.Fatal(s, err)
	}
	for name, err := range map[string]error{
		"allocation 15": second(ParseAllocationKey(make([]byte, 15))),
		"name empty":    third(ParseNameKey(make([]byte, 16))),
		"pair 31":       third(ParsePairKey(make([]byte, 31))),
		"slot 9":        second(ParseSlot(make([]byte, 9))),
		"uuid 17":       second(ParseUUIDKey(make([]byte, 17))),
	} {
		if !errors.Is(err, ErrCorrupt) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	// The names of one parent are contiguous and in raw byte order.
	if bytes.Compare(NameKey(u(3), "a"), NameKey(u(3), "\xff")) >= 0 || bytes.Compare(NameKey(u(3), "\xff"), NameKey(u(4), "")) >= 0 {
		t.Fatal("name key order")
	}
}

func second[A any](_ A, err error) error        { return err }
func third[A, B any](_ A, _ B, err error) error { return err }

// fuzzRecode is the fuzz property of every codec: a value is either refused
// with ErrCorrupt or is the canonical encoding of what it decodes to.
func fuzzRecode(f *testing.F, c codecCase) {
	for _, s := range c.samples {
		f.Add(s)
		f.Add(s[:len(s)/2])
	}
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, v []byte) {
		out, err := c.recode(v)
		if err != nil {
			if !errors.Is(err, ErrCorrupt) {
				t.Fatalf("refusal is not ErrCorrupt: %v", err)
			}
			return
		}
		if !bytes.Equal(out, v) {
			t.Fatalf("accepted a non-canonical value %x, re-encoded %x", v, out)
		}
	})
}

func FuzzDecodeObject(f *testing.F)     { fuzzRecode(f, codecs()["object"]) }
func FuzzDecodePin(f *testing.F)        { fuzzRecode(f, codecs()["pin"]) }
func FuzzDecodeEntry(f *testing.F)      { fuzzRecode(f, codecs()["entry"]) }
func FuzzDecodeDescriptor(f *testing.F) { fuzzRecode(f, codecs()["descriptor"]) }
func FuzzDecodeReceipt(f *testing.F)    { fuzzRecode(f, codecs()["receipt"]) }

// Every V2 bucket but meta is in exactly one set digest group, and V1's sum
// keeps its group.
func TestEveryBucketHasAGroup(t *testing.T) {
	for _, b := range V2.Buckets {
		if _, ok := GroupOf(b); ok == (b == Meta) {
			t.Errorf("bucket %s: in a group = %v", b, ok)
		}
	}
	if _, ok := GroupOf("future"); ok {
		t.Error("unknown bucket has a group")
	}
}

// A set digest depends on the set, not on the order of changes, and a
// record put and deleted again leaves no trace.
func TestSetDigestIsOrderFree(t *testing.T) {
	var a, b Digests
	a.Change(Objects, []byte("k1"), nil, []byte("v1"))
	a.Change(Entries, []byte("k2"), nil, []byte("v2"))
	a.Change(Objects, []byte("k1"), []byte("v1"), []byte("v3"))
	b.Change(Entries, []byte("k2"), nil, []byte("v2"))
	b.Change(Objects, []byte("k1"), nil, []byte("v3"))
	b.Change(Orphans, []byte("k9"), nil, []byte{})
	b.Change(Orphans, []byte("k9"), []byte{}, nil)
	if a != b {
		t.Fatal("same set, different digests")
	}
	if a[Catalog] == (Digest{}) || a[Derived] != (Digest{}) {
		t.Fatal("groups not separated")
	}
	// Bucket and key boundaries are part of the hash.
	if RecordHash(Pins, []byte("obj"), nil) == RecordHash(PinsByObject, nil, nil) || RecordHash(Objects, []byte("ab"), []byte("c")) == RecordHash(Objects, []byte("a"), []byte("bc")) {
		t.Fatal("record hash is ambiguous")
	}
}

// Layouts refuse each other's files, unread and unchanged.
func TestLayoutsRefuseEachOther(t *testing.T) {
	for _, c := range []struct{ write, read *Layout }{{V1, V2}, {V2, V1}} {
		t.Run(fmt.Sprintf("%d-by-%d", c.write.Major, c.read.Major), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "index.db")
			ix, err := OpenBolt(path, BoltOptions{Layout: c.write})
			if err != nil {
				t.Fatal(err)
			}
			_ = ix.Close()
			before, _ := os.ReadFile(path)
			if _, err = OpenBolt(path, BoltOptions{Layout: c.read}); !errors.Is(err, ErrVersion) {
				t.Fatalf("got %v", err)
			}
			if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
				t.Fatal("refused open changed the file")
			}
		})
	}
}

// A V2 file whose marker says 2.1 is refused.
func TestV2OtherMinorRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index.db")
	ix, err := OpenBolt(path, BoltOptions{Layout: V2})
	if err != nil {
		t.Fatal(err)
	}
	_ = ix.Close()
	rawUpdate(t, path, func(tx *bolt.Tx) error {
		v := (&Layout{Major: 2, Minor: 1}).formatValue()
		return tx.Bucket([]byte(Meta)).Put(FormatKey, seal(Meta, FormatKey, v))
	})
	if _, err = OpenBolt(path, BoltOptions{Layout: V2}); !errors.Is(err, ErrVersion) {
		t.Fatalf("got %v", err)
	}
}

func TestV2FormatMarkerAndBuckets(t *testing.T) {
	implsV2(t, func(t *testing.T, ix Index) {
		if err := ix.Update(func(w Writer) error {
			v, ok, e := w.Get(Meta, FormatKey)
			if e != nil || !ok || !bytes.Equal(v, []byte("HFSIDX\x00\x02\x00\x00")) {
				return fmt.Errorf("marker %x %v %v", v, ok, e)
			}
			for _, b := range V2.Buckets {
				if e = w.Put(b, []byte("k"), []byte("v")); e != nil {
					return e
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := ix.Update(func(w Writer) error { return w.Put("del", []byte("k"), nil) }); !errors.Is(err, ErrBucket) {
			t.Fatalf("S5 bucket del accepted: %v", err)
		}
	})
}

// conformanceKeys draws keys that share prefixes, so scans by prefix and
// from-cursor cross record boundaries.
func conformanceKey(rng *rand.Rand) []byte {
	k := []byte{byte(rng.IntN(3)), byte(rng.IntN(4))}
	return append(k, bytes.Repeat([]byte{0xff}, rng.IntN(3))...)
}

// The model and bolt, fed the same random commits of puts and deletes on
// every V2 bucket (some commits failing), hold the same records, answer the
// same prefix scans, and their running digests equal a recount.
func TestV2ModelMatchesBolt(t *testing.T) {
	model := NewModelLayout(false, V2)
	b, err := OpenBolt(filepath.Join(t.TempDir(), "index.db"), BoltOptions{NoSync: true, Layout: V2})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Close() }()
	rng := rand.New(rand.NewPCG(5, 55))
	var running Digests
	shadow := map[string][]byte{}
	for commit := range 300 {
		ops := randomCommit(rng)
		fail := rng.IntN(7) == 0
		for _, ix := range []Index{model, b} {
			err := ix.Update(func(w Writer) error { return applyOps(w, ops, fail) })
			if (err != nil) != fail {
				t.Fatalf("commit %d: %v", commit, err)
			}
		}
		if !fail {
			trackDigests(t, &running, shadow, ops)
		}
		compareIndexes(t, commit, model, b, running)
	}
}

type testOp struct {
	bucket     string
	key, value []byte // nil value: delete
}

func randomCommit(rng *rand.Rand) []testOp {
	var ops []testOp
	for range 1 + rng.IntN(6) {
		op := testOp{bucket: V2.Buckets[1+rng.IntN(len(V2.Buckets)-1)], key: conformanceKey(rng)}
		if rng.IntN(3) > 0 {
			op.value = []byte(fmt.Sprint(rng.IntN(5)))
		}
		ops = append(ops, op)
	}
	return ops
}

var errAbort = errors.New("abort")

func applyOps(w Writer, ops []testOp, fail bool) error {
	for _, op := range ops {
		var err error
		if op.value == nil {
			err = w.Delete(op.bucket, op.key)
		} else {
			err = w.Put(op.bucket, op.key, op.value)
		}
		if err != nil {
			return err
		}
	}
	if fail {
		return errAbort
	}
	return nil
}

// trackDigests moves running digests by ops, as a committer would: the old
// value of each key is what the index held before the commit, replayed in
// order on a small shadow map.
func trackDigests(t *testing.T, d *Digests, shadow map[string][]byte, ops []testOp) {
	t.Helper()
	for _, op := range ops {
		k := op.bucket + "\x00" + string(op.key)
		old, had := shadow[k]
		if op.value == nil && !had {
			continue
		}
		d.Change(op.bucket, op.key, old, op.value)
		if op.value == nil {
			delete(shadow, k)
		} else {
			shadow[k] = op.value
		}
	}
}

func compareIndexes(t *testing.T, commit int, a, b Index, running Digests) {
	t.Helper()
	for _, prefix := range [][]byte{nil, {0}, {1, 2}, {2, 3, 0xff}} {
		for _, from := range [][]byte{nil, {1}, {1, 2, 0xff}} {
			for _, bucket := range V2.Buckets {
				ga, gb := dump(t, a, bucket, prefix, from), dump(t, b, bucket, prefix, from)
				if ga != gb {
					t.Fatalf("commit %d %s prefix %x from %x: model %q bolt %q", commit, bucket, prefix, from, ga, gb)
				}
			}
		}
	}
	for _, ix := range []Index{a, b} {
		var got Digests
		if err := ix.View(func(r Reader) (e error) { got, e = Recount(r, V2); return }); err != nil {
			t.Fatal(err)
		}
		if got != running {
			t.Fatalf("commit %d: recount differs from the running digests", commit)
		}
	}
}

func dump(t *testing.T, ix Index, bucket string, prefix, from []byte) string {
	t.Helper()
	out := ""
	if err := ix.View(func(r Reader) error {
		return r.Scan(bucket, prefix, from, 5, func(k, v []byte) error { out += fmt.Sprintf("%x=%s,", k, v); return nil })
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

// Recount crosses its slice boundary and covers every grouped bucket.
func TestRecountSlices(t *testing.T) {
	implsV2(t, func(t *testing.T, ix Index) {
		var want Digests
		if err := ix.Update(func(w Writer) error {
			for i := range 2*recountSlice + 3 {
				k := SlotKey(uint64(i))
				for _, b := range []string{Receipts, Sum} {
					want.Change(b, k, nil, k)
					if e := w.Put(b, k, k); e != nil {
						return e
					}
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		var got Digests
		if err := ix.View(func(r Reader) (e error) { got, e = Recount(r, V2); return }); err != nil || got != want {
			t.Fatalf("recount %v, equal %v", err, got == want)
		}
	})
}

// knownRecordHash is the design's record hash built by hand, without
// RecordHash: SHA-256 over bucket, 0x00, key length (u32 big-endian), key
// and value.
func knownRecordHash(bucket string, key, value []byte) [32]byte {
	in := append([]byte(bucket), 0)
	in = append(in, byte(len(key)>>24), byte(len(key)>>16), byte(len(key)>>8), byte(len(key)))
	in = append(append(in, key...), value...)
	return sha256.Sum256(in)
}

// Known answers for the set digest, independent of RecordHash: a shared
// bug in RecordHash would hide from the running digests and Recount alike.
func TestSetDigestKnownAnswer(t *testing.T) {
	records := []struct {
		bucket     string
		key, value []byte
	}{
		{Objects, []byte("k1"), []byte("v1")},
		{Pins, []byte{0, 1, 2}, []byte("pin value")},
		{Orphans, []byte("o"), []byte{}},
		{Sum, bytes.Repeat([]byte{7}, 300), bytes.Repeat([]byte{9}, 70)},
	}
	var d Digests
	var want Digests
	for _, r := range records {
		if got := RecordHash(r.bucket, r.key, r.value); got != knownRecordHash(r.bucket, r.key, r.value) {
			t.Fatalf("%s: RecordHash differs from the known answer", r.bucket)
		}
		d.Change(r.bucket, r.key, nil, r.value)
		g, _ := GroupOf(r.bucket)
		h := knownRecordHash(r.bucket, r.key, r.value)
		for i := range h {
			want[g][i] ^= h[i]
		}
	}
	if d != want {
		t.Fatal("digests differ from the XOR of the known answers")
	}
	// The same key with another value gives another digest.
	other := d
	other.Change(Objects, []byte("k1"), []byte("v1"), []byte("v2"))
	if other[Catalog] == d[Catalog] {
		t.Fatal("a changed value left the digest unchanged")
	}
	var a, b Digests
	a.Change(Receipts, []byte("s"), nil, []byte("x"))
	b.Change(Receipts, []byte("s"), nil, []byte("y"))
	if a == b {
		t.Fatal("same key, different values, same digest")
	}
}
