package receiver

import (
	"bytes"
	"math/rand/v2"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Second look (02da98de9): tables that checkpoints share.

// Checkpoints come and go as on the shelf, each takes over the scans of those that are
// kept, and they are asked in turns while files are damaged, replaced and mended. Some
// name the same content under another name, or another content under the same name. An
// answer with data is always what that checkpoint names, and in the end all is served.
func TestReview2SharedScansServeOnlyTheirOwnBytes(t *testing.T) {
	random := rand.New(rand.NewPCG(48, 2))
	var contents [][]byte
	for i, n := range []int{0, 1, 4 << 20, 4<<20 + 1, 9 << 20, 9 << 20, 12 << 20} {
		data := make([]byte, n)
		_, _ = rand.NewChaCha8([32]byte{byte(i), 9}).Read(data)
		if i == 6 {
			copy(data, "HFSNBASE") // as the baseline it is kept too, and does not decode
		}
		contents = append(contents, data)
	}
	path := func(a record.ArtifactRef) string { return string(a.SHA256[:]) }
	refs, tables := make([]record.ArtifactRef, len(contents)), make([][]byte, len(contents))
	for i, data := range contents {
		refs[i], tables[i] = refOf("", data), chunkTable(data, stagePiece)
	}
	ok, busy, not, shared := 0, 0, 0, 0
	for range 4 {
		disk := &memFiles{files: map[string][]byte{}}
		for i, data := range contents {
			disk.files[path(refs[i])] = data
		}
		type checkpoint struct {
			h    *StageFiles
			have map[string]int // the content of each name
		}
		var held []checkpoint
		add := func() {
			c := checkpoint{have: map[string]int{}}
			c.h = &StageFiles{b: disk, path: path, refs: map[string]record.ArtifactRef{}, scans: map[string]*tableScan{}}
			for _, name := range []string{"b", "x", "y", "z"} {
				i := random.IntN(len(contents))
				if name == "b" && random.IntN(2) == 0 {
					i = 6
				}
				ref := refs[i]
				ref.Name = name
				c.have[name], c.h.refs[name] = i, ref
			}
			c.h.m.Baseline = c.h.refs["b"]
			for i := len(held) - 1; i >= 0; i-- {
				c.h.Share(held[i].h)
			}
			if held = append([]checkpoint{c}, held...); len(held) > 2 {
				held = held[:2]
			}
		}
		ask := func(c checkpoint, name string, part StagePart, i uint64, more bool) StageCode {
			before := len(c.h.scans)
			got, err := c.h.Piece(t.Context(), StageRequest{Part: part, Artifact: name, Index: i, Count: 1}, func() bool { return more })
			if len(c.h.scans) > before && c.h.known[c.h.refs[name]] != nil {
				shared++
			}
			whole := contents[c.have[name]]
			if part == PartTable {
				whole = tables[c.have[name]]
			}
			at := min(i*stagePiece, uint64(len(whole)))
			want := whole[at:min(at+stagePiece, uint64(len(whole)))]
			if got.Code == StageOK && (!bytes.Equal(got.Data, want) || got.Length != uint64(len(whole))) || got.Code != StageOK && len(got.Data) != 0 {
				t.Fatalf("part %d of %q, chunk %d: wrong bytes, code %d", part, name, i, got.Code)
			}
			if got.Code == StageNotHeld && err == nil && len(want) != 0 {
				t.Fatal("not held and nobody says why")
			}
			return got.Code
		}
		later := func() {
			for _, c := range held {
				for _, s := range c.h.scans {
					s.failed = time.Time{}
				}
			}
		}
		for i := range 250 {
			if i%25 == 0 {
				add()
			}
			which := random.IntN(len(contents))
			data, file := contents[which], path(refs[which])
			switch random.IntN(10) {
			case 0:
				if bad := bytes.Clone(data); len(bad) > 0 {
					bad[random.IntN(len(bad))] ^= 1
					disk.files[file] = bad
				}
			case 1:
				disk.fail = 1
			default:
				disk.files[file] = data
			}
			switch ask(held[random.IntN(len(held))], string("bxyz"[random.IntN(4)]), StagePart(2+random.IntN(2)), uint64(random.IntN(4)), random.IntN(4) == 0) {
			case StageOK:
				ok++
			case StageBusy:
				busy++
			default:
				not++
			}
			later()
		}
		disk.fail = 0
		for i, data := range contents {
			disk.files[path(refs[i])] = data
		}
		for _, c := range held {
			for name := range c.have {
				for try := 0; ask(c, name, PartChunk, 0, true) != StageOK; try++ {
					if try == 1 {
						t.Fatalf("mended %q is not served", name)
					}
					later()
				}
			}
		}
	}
	t.Log(ok, busy, not, shared)
	if ok < 150 || busy < 70 || not < 50 || shared < 10 {
		t.Fatal("a weak run")
	}
}
