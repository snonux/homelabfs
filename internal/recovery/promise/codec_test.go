package promise

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestPromiseFileCodec(t *testing.T) {
	pred := authority(5, vol1)
	p := promiseFor(t, pred, 9, 6, 4, 1)
	l := Lineage{cluster1, gen1, vol1}
	b, err := encodePromiseFile(l, p)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(b, []byte("HFSNPRM\x00")) || binary.BigEndian.Uint16(b[8:]) != 1 || binary.BigEndian.Uint32(b[16:]) != uint32(len(b)) {
		t.Fatalf("header % x", b[:24])
	}
	if got := binary.BigEndian.Uint32(b[20:]); int(got) != len(b)-28 {
		t.Fatalf("body length %d", got)
	}
	gl, gp, body, err := decodePromiseFile(b)
	if err != nil || gl != l || gp.Epoch != 6 || gp.Term != 4 || !bytes.Equal(body, b[72:len(b)-4]) {
		t.Fatalf("decode: %v %v %+v", err, gl, gp)
	}
	for i := range b {
		bad := bytes.Clone(b)
		bad[i] ^= 0x40
		if _, _, _, err := decodePromiseFile(bad); err == nil {
			t.Fatalf("flipped byte %d accepted", i)
		}
	}
	for n := range len(b) {
		if _, _, _, err := decodePromiseFile(b[:n]); err == nil {
			t.Fatalf("truncation to %d accepted", n)
		}
	}
}

func TestCounterFileCodec(t *testing.T) {
	c := Counter{Lineage: Lineage{cluster1, gen1, vol1}, Configuration: id(0x30), Epoch: 7, Term: 3, GrantRevision: 17, PolicyRevision: 2}
	b, err := encodeCounterFile(c)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) != 140 || !bytes.HasPrefix(b, []byte("HFSNPRC\x00")) || binary.BigEndian.Uint32(b[20:]) != 112 {
		t.Fatalf("layout: %d % x", len(b), b[:24])
	}
	got, err := decodeCounterFile(b)
	if err != nil || got != c {
		t.Fatalf("decode %v %+v", err, got)
	}
	for i := range b {
		bad := bytes.Clone(b)
		bad[i] ^= 0x01
		if _, err := decodeCounterFile(bad); err == nil {
			t.Fatalf("flipped byte %d accepted", i)
		}
	}
	for _, mut := range []func(*Counter){
		func(c *Counter) { c.Epoch = 0 }, func(c *Counter) { c.Term = 0 }, func(c *Counter) { c.GrantRevision = 0 },
		func(c *Counter) { c.Volume = id(0) }, func(c *Counter) { c.Configuration = id(0) },
	} {
		bad := c
		mut(&bad)
		if _, err := encodeCounterFile(bad); err == nil {
			t.Fatalf("invalid counter encoded: %+v", bad)
		}
	}
}

func TestEntryNames(t *testing.T) {
	if got := promiseName(6, 4); got != "p00000000000000000006-00000000000000000004.hfsp" {
		t.Fatal(got)
	}
	if got := counterName(18446744073709551615, 1); got != "c18446744073709551615-00000000000000000001.hfsc" {
		t.Fatal(got)
	}
	for _, bad := range []string{"p6-4.hfsp", "p00000000000000000006-00000000000000000004.hfsc", "x00000000000000000006-00000000000000000004.hfsp",
		"p0000000000000000000a-00000000000000000004.hfsp", "p00000000000000000006_00000000000000000004.hfsp", "p99999999999999999999-00000000000000000004.hfsp"} {
		if _, _, _, ok := parseName(bad); ok {
			t.Fatalf("parsed %q", bad)
		}
	}
	if kind, e, term, ok := parseName("c00000000000000000007-00000000000000000003.hfsc"); !ok || kind != counterEntry || e != 7 || term != 3 {
		t.Fatal("counter name")
	}
}
