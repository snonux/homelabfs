package record

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"os"
	"testing"
)

// Pinned transaction vectors. Regenerate only through an explicit format
// change: HFS_TXN_GOLDEN_WRITE=1 go test -run TestTxnGoldenVectors.
var txnGoldens = []struct {
	name, sum string
	size      int
	pick      func(txnRefs) NormalRef
}{
	{"normal3_txn_claim", "1b95e391e7f885aa7c24006f1be37f4937d8a778dea9e52d92fd024c1eaf168e", 1702, func(x txnRefs) NormalRef { return x.claim }},
	{"normal3_txn_decision", "42e0404ce6a87f91798aa1e93d9acffafe712d9ad373a94aed721fb71d670013", 2506, func(x txnRefs) NormalRef { return x.decision }},
	{"normal3_txn_complete", "7c25a3f83c09912212d4341c2db06b8772a937f292ea3a2fc5c0e96090947c87", 2297, func(x txnRefs) NormalRef { return x.complete }},
}

func TestTxnGoldenVectors(t *testing.T) {
	w := newTxnWorld(t)
	x := buildTxn(t, w, nil)
	for _, g := range txnGoldens {
		t.Run(g.name, func(t *testing.T) {
			b := w.frames[g.pick(x)]
			if os.Getenv("HFS_TXN_GOLDEN_WRITE") == "1" {
				if err := os.WriteFile("testdata/"+g.name+".hex", []byte(hex.EncodeToString(b)+"\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				sum := sha256.Sum256(b)
				t.Logf("%s %d %x", g.name, len(b), sum)
			}
			want := golden(t, g.name)
			sum := sha256.Sum256(want)
			if len(want) != g.size || hex.EncodeToString(sum[:]) != g.sum {
				t.Fatalf("%s changed: %d %x", g.name, len(want), sum)
			}
			if !bytes.Equal(want, b) {
				t.Fatal("fixture encoding differs from the pinned vector")
			}
			r, err := DecodeNormal(want)
			if err != nil {
				t.Fatal(err)
			}
			if again, err := EncodeNormal(r); err != nil || !bytes.Equal(again, want) {
				t.Fatalf("roundtrip changed: %v", err)
			}
		})
	}
}

// TestTxnIndependentLiterals hand-assembles the envelope prefix and the
// helper encodings, independent of the reflective codec.
func TestTxnIndependentLiterals(t *testing.T) {
	w := newTxnWorld(t)
	x := buildTxn(t, w, nil)
	b := w.frames[x.claim]
	want := []byte("HFSNREC\x00")
	want = binary.BigEndian.AppendUint16(want, 3)
	want = binary.BigEndian.AppendUint16(want, 3)
	want = binary.BigEndian.AppendUint16(want, 42)
	want = append(want, 0, 0)
	if !bytes.Equal(b[:16], want) || binary.BigEndian.Uint32(b[16:]) != uint32(len(b)) {
		t.Fatalf("claim envelope prefix %x", b[:20])
	}
	// TxnOutcome ABORTED, code 17, no source/replacement, no cuts, generation 9.
	outcome, err := marshal(TxnOutcome{Outcome: TxnAborted, Code: 17, Generation: 9})
	if err != nil {
		t.Fatal(err)
	}
	if lit := []byte{3, 0, 17, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 9}; !bytes.Equal(outcome, lit) {
		t.Fatalf("outcome %x", outcome)
	}
	// TxnDomain: domain UUID, kind VIEW, evidence hash.
	evidence := sha256.Sum256([]byte("e"))
	domain, err := marshal(TxnDomain{fixtureUUID(0xd1), TxnDomainView, evidence})
	if err != nil {
		t.Fatal(err)
	}
	lit := append(append(bytes.Repeat([]byte{0xd1}, 16), 3), evidence[:]...)
	if !bytes.Equal(domain, lit) {
		t.Fatalf("domain %x", domain)
	}
}

func FuzzDecodeNormalTxn(f *testing.F) {
	w := newTxnWorld(f)
	buildTxn(f, w, nil)
	buildHomeAndLifetime(f, w)
	buildFloorAndClose(f, w)
	for _, b := range w.frames {
		if txnKind(binary.BigEndian.Uint16(b[12:])) {
			f.Add(b)
		}
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		for _, candidate := range [][]byte{data, fixedCRC(data)} {
			r, err := DecodeNormal(candidate)
			if err != nil {
				continue
			}
			again, err := EncodeNormal(r)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(again, candidate) {
				t.Fatal("noncanonical normal roundtrip")
			}
		}
	})
}
