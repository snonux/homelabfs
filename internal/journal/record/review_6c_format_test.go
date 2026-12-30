package record

import (
	"math/rand/v2"
	"testing"
)

// Review of r15 slice 6c. The types as they were before it, for the frames of an older build.
type review6cOldStart struct {
	Generation uint64
	Evidence   []MixedEvidence `wire:"max=4096"`
	Alive      []MixedAlive    `wire:"min=1,max=4096"`
	Images     []MixedImage    `wire:"min=1,max=64,sort"`
}

type review6cOldChain struct {
	Version    uint16 `wire:"min=1"`
	Place      SelectedRef
	History    Hash
	Highest    []AuthoritySerial `wire:"max=4096"`
	Sessions   []MixedSession    `wire:"max=4096"`
	Affinity   []UUID            `wire:"max=64"`
	Answers    []MixedAnswer     `wire:"max=4096"`
	Identities []MixedIdentity   `wire:"max=4096"`
	Open       []MixedOpen       `wire:"max=4096"`
	Start      *review6cOldStart `wire:"since=2"`
	Inside     *MixedInside      `wire:"since=3"`
}

type review6cOldCheckpoint struct {
	Manifest ClosureCheckpoint
	Mixed    review6cOldChain
}

// review6cOld is c as the build before 6c wrote it.
func review6cOld(t *testing.T, c MixedClosureCheckpoint) []byte {
	t.Helper()
	m := c.Mixed
	old := review6cOldCheckpoint{Manifest: c.Manifest, Mixed: review6cOldChain{Version: m.Version, Place: m.Place, History: m.History, Highest: m.Highest,
		Sessions: m.Sessions, Affinity: m.Affinity, Answers: m.Answers, Identities: m.Identities, Open: m.Open, Inside: m.Inside}}
	if s := m.Start; s != nil {
		old.Mixed.Start = &review6cOldStart{s.Generation, s.Evidence, s.Alive, s.Images}
	}
	body, err := marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := mixedEnvelope(body)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func review6cInside(t *testing.T, r *rand.Rand, ids int) MixedClosureCheckpoint {
	t.Helper()
	c := startWith(t, ids)
	c.Mixed.Version, c.Mixed.Inside = 3, &MixedInside{}
	for i := range c.Mixed.Inside.Baseline { // also one that begins with zeros, as a small number does
		if i >= r.IntN(33) {
			c.Mixed.Inside.Baseline[i] = byte(r.UintN(256))
		}
	}
	for i := range r.IntN(4) {
		ref := c.Manifest.Cut.Certificate
		ref.Sequence += uint64(i) //nolint:gosec // small
		c.Mixed.Inside.Opened = append(c.Mixed.Inside.Opened, MixedOpened{Operation: UUID{byte(i + 1)}, Frame: ref})
	}
	return c
}

// A frame of version 2 or 3 of an older build is refused, whatever it says, also one without any
// operation. Version 1 has the bytes that it had. An older build refuses the new frames.
func TestReview6cFramesOfAnOlderBuild(t *testing.T) {
	one := mixedFixture()
	raw, err := EncodeMixedClosureCheckpoint(one)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != string(review6cOld(t, one)) {
		t.Fatal("version 1 has other bytes than before")
	}
	r := rand.New(rand.NewPCG(6, 3)) //nolint:gosec // seeded
	for i := range 2000 {
		c := startWith(t, i%3)
		if i%2 == 0 {
			c = review6cInside(t, r, i%3)
		}
		if _, err := DecodeMixedClosureCheckpoint(review6cOld(t, c)); err == nil {
			t.Fatalf("round %d: a frame of version %d of an older build is read", i, c.Mixed.Version)
		}
		raw, err := EncodeMixedClosureCheckpoint(c)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := DecodeMixedClosureCheckpoint(raw); err != nil {
			t.Fatal(err)
		}
		body, err := mixedBody(raw)
		if err != nil {
			t.Fatal(err)
		}
		var old review6cOldCheckpoint
		if err := unmarshal(body, &old, false); err == nil {
			t.Fatalf("round %d: an older build reads a new frame of version %d", i, c.Mixed.Version)
		}
	}
}

// Each byte of a new frame that is changed is refused or makes another digest, and a frame that
// decodes has exactly its own bytes: no start has two forms, and no two have one digest.
func TestReview6cOneFormForEachStart(t *testing.T) {
	c := review6cInside(t, rand.New(rand.NewPCG(1, 1)), 3) //nolint:gosec // seeded
	raw, err := EncodeMixedClosureCheckpoint(c)
	if err != nil {
		t.Fatal(err)
	}
	body, err := mixedBody(raw)
	if err != nil {
		t.Fatal(err)
	}
	want, err := MixedClosureCheckpointDigest(c)
	if err != nil {
		t.Fatal(err)
	}
	read := 0
	for i := range body {
		for _, x := range []byte{1, 0x80} {
			bad := append([]byte{}, body...)
			bad[i] ^= x
			framed, err := mixedEnvelope(bad)
			if err != nil {
				t.Fatal(err)
			}
			got, err := DecodeMixedClosureCheckpoint(framed)
			if err != nil {
				continue
			}
			read++
			d, errD := MixedClosureCheckpointDigest(got)
			again, errE := EncodeMixedClosureCheckpoint(got)
			if errD != nil || errE != nil || d == want || string(again) != string(framed) {
				t.Fatalf("byte %d: %v %v, the same digest: %v", i, errD, errE, d == want)
			}
		}
	}
	if read == 0 {
		t.Fatal("nothing was read")
	}
}
