package keepstore

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math/rand/v2"
	"reflect"
	"runtime"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of r15 slice 6b2: the record of a takeover and its store.

// review6b2Leaves calls see with each value of v that has no parts. Behind a change of one, put
// brings it into the whole.
func review6b2Leaves(v reflect.Value, name string, put func(), see func(name string, v reflect.Value, put func())) {
	switch v.Kind() {
	case reflect.Struct:
		for i := range v.NumField() {
			review6b2Leaves(v.Field(i), name+"."+v.Type().Field(i).Name, put, see)
		}
	case reflect.Slice, reflect.Array:
		if v.Type().Elem().Kind() == reflect.Uint8 {
			see(name, v, put)
			return
		}
		for i := range v.Len() {
			review6b2Leaves(v.Index(i), name, put, see)
		}
	case reflect.Pointer:
		if !v.IsNil() {
			review6b2Leaves(v.Elem(), name, put, see)
		}
	case reflect.Map: // its values cannot be set in place
		for _, k := range v.MapKeys() {
			x := reflect.New(v.Type().Elem()).Elem()
			x.Set(v.MapIndex(k))
			review6b2Leaves(x, name, func() { v.SetMapIndex(k, x) }, see)
		}
	default:
		see(name, v, put)
	}
}

// Nothing that a recovery reads is left out of the bytes: each leaf that changes changes them, or
// is refused. A field that somebody adds to the evidence fails here until the codec has it.
func TestReview6b2EveryFieldIsInTheBytes(t *testing.T) {
	want, err := encodeTakeover(taken(t, 3))
	if err != nil {
		t.Fatal(err)
	}
	x := taken(t, 3)
	seen, refused := map[string]bool{}, map[string]bool{}
	differs := func(name string) {
		raw, err := encodeTakeover(x)
		if err != nil {
			refused[name] = true
			return
		}
		if seen[name] = true; bytes.Equal(raw, want) {
			t.Errorf("%s is not in the bytes", name)
		}
	}
	review6b2Leaves(reflect.ValueOf(&x).Elem(), "", func() {}, func(name string, v reflect.Value, put func()) {
		old := reflect.New(v.Type()).Elem()
		old.Set(v)
		switch v.Kind() {
		case reflect.String:
			v.SetString(v.String() + "x")
		case reflect.Uint16, reflect.Uint64:
			v.SetUint(v.Uint() ^ 1)
		case reflect.Slice:
			v.SetBytes(append(slices.Clone(v.Bytes()), 1))
		case reflect.Array:
			v.Index(0).SetUint(v.Index(0).Uint() ^ 1)
		default:
			t.Fatalf("%s: a %v", name, v.Kind())
		}
		put()
		differs(name)
		v.Set(old)
		put()
	})
	for name := range refused {
		if !seen[name] {
			t.Logf("only refused: %s", name)
		}
	}
	if raw, err := encodeTakeover(x); err != nil || !bytes.Equal(raw, want) {
		t.Fatal("the test did not put back what it changed")
	}

	// And TakeoverOf takes or refuses every field of a recovery, but the two switches of the reader.
	in := map[string]bool{}
	for i, of := 0, reflect.TypeFor[origintxn.RecoverInput](); i < of.NumField(); i++ {
		if of.Field(i).IsExported() {
			in[of.Field(i).Name] = true
		}
	}
	for i, of := 0, reflect.TypeFor[origintxn.Takeover](); i < of.NumField(); i++ {
		delete(in, of.Field(i).Name)
	}
	for _, name := range []string{"Checkpoint", "Archives", "ArchiveThrough", "ReplayArchive", "OwnWrites", "OthersWrites", "CheckpointInside"} {
		delete(in, name)
	}
	if len(in) > 0 {
		t.Errorf("evidence that a takeover does not have: %v", in)
	}
}

// Whatever decodes has exactly its own bytes, also behind changes of whole parts and of lengths, and
// a length that lies costs no more memory than the bytes that are there.
func TestReview6b2WhatDecodesIsCanonical(t *testing.T) {
	var from [][]byte
	for n := uint64(2); n < 5; n++ {
		raw, err := encodeTakeover(taken(t, n))
		if err != nil {
			t.Fatal(err)
		}
		from = append(from, raw)
	}
	r := rand.New(rand.NewPCG(6, 2)) //nolint:gosec // seeded
	rounds, passed := 60000, 0
	if testing.Short() {
		rounds = 15000
	}
	most := uint64(0)
	var before, after runtime.MemStats
	for i := range rounds {
		x := slices.Clone(from[r.IntN(len(from))])
		for range 1 + r.IntN(3) {
			at := len(takeoverMagic) + r.IntN(len(x)-len(takeoverMagic)-16)
			switch r.IntN(6) {
			case 0:
				x[at] = byte(r.UintN(256))
			case 1:
				binary.BigEndian.PutUint64(x[at:], uint64(r.IntN(5)))
			case 2: // a length near the end of what is there, or beyond all
				binary.BigEndian.PutUint64(x[at:], []uint64{uint64(len(x) - at - 8), 1 << 40, 1 << 63, ^uint64(0)}[r.IntN(4)]) //nolint:gosec // small
			case 3:
				n := min(1+r.IntN(200), len(x)-at-16)
				x = slices.Delete(x, at, at+n)
			case 4:
				n := min(1+r.IntN(200), len(x)-at)
				x = slices.Insert(x, at, slices.Clone(x[at:at+n])...)
			case 5: // two parts change places
				n := min(1+r.IntN(180), (len(x)-at)/2)
				a, b := slices.Clone(x[at:at+n]), slices.Clone(x[at+n:at+2*n])
				copy(x[at:], b)
				copy(x[at+n:], a)
			}
			if len(x) < 64 {
				break
			}
		}
		if i%50 == 0 {
			runtime.ReadMemStats(&before)
		}
		got, err := decodeTakeover(x)
		if i%50 == 0 {
			runtime.ReadMemStats(&after)
			most = max(most, (after.TotalAlloc-before.TotalAlloc)/uint64(len(x)))
		}
		if err != nil {
			continue
		}
		passed++
		if again, err := encodeTakeover(got); err != nil || !bytes.Equal(again, x) {
			t.Fatalf("round %d: what decodes has other bytes: %v", i, err)
		}
	}
	t.Logf("%d of %d decode; at most %d bytes for each byte", passed, rounds, most)
	if passed == 0 || most > 200 {
		t.Fatalf("%d decode, %d bytes for each byte", passed, most)
	}
}

// The store is for one closure. A node with two needs two directories: the first takeover of the
// second closure does not follow the line of the first one, and is refused for good.
func TestReview6b2AStoreIsForOneClosure(t *testing.T) {
	d := disk(t, 1, vfs.Lose)
	s := openTakeovers(t, d, Limits{})
	if err := s.Keep(t.Context(), taken(t, 3)); err != nil {
		t.Fatal(err)
	}
	other := func(a record.NormalAuthority) record.NormalAuthority {
		a.Closure = id(0x21)
		a.Volumes = slices.Clone(a.Volumes)
		a.Volumes[0].Volume = id(0x22)
		return a
	}
	x := origintxn.Takeover{Successor: other(authority(2)), Predecessors: []record.NormalAuthority{other(authority(1))}, Baseline: record.Hash{3}}
	if err := s.Keep(t.Context(), x); !errors.Is(err, ErrDiffer) {
		t.Fatalf("a takeover of another closure: %v", err)
	}
	if err := s.Keep(t.Context(), taken(t, 4)); err != nil {
		t.Fatalf("the refusal has a trace: %v", err)
	}
}
