package apply

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"math/rand/v2"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/workstats"
)

type entrySlice struct{ entries []segment.Entry }

func (s *entrySlice) Next(context.Context) (segment.Entry, error) {
	if len(s.entries) == 0 {
		return segment.Entry{}, io.EOF
	}
	e := s.entries[0]
	s.entries = s.entries[1:]
	return e, nil
}

func syntheticHistory(rng *rand.Rand, n int) ([]segment.Entry, []bool, Config) {
	volume := fsapi.UUID{1, 6: 0x40, 8: 0x80}
	c := Config{Storage: storage.Config{Volume: volume}}
	entries := make([]segment.Entry, n)
	selected := make([]bool, n)
	for i := range entries {
		raw := make([]byte, 1+rng.IntN(300))
		for j := range raw {
			raw[j] = byte(rng.Uint32())
		}
		var payload any = record.Commit{}
		if i == 0 {
			payload = record.VolumeInit{}
		}
		ref := record.FrameRef{StreamKind: 1, Position: record.Position{Volume: volume, Generation: fsapi.UUID{2}, Configuration: fsapi.UUID{3}, Epoch: 1, Sequence: uint64(i) + 1}, SHA256: sha256.Sum256(raw)}
		entries[i] = segment.Entry{Bytes: raw, Record: record.Record{Payload: payload}, Reference: ref}
		selected[i] = i == 0 || rng.IntN(3) == 0
	}
	return entries, selected, c
}

func selectionThrough(entries []segment.Entry, selected []bool, k int) Selection {
	s := Selection{Through: entries[k-1].Reference, Proof: []byte("p")}
	for i := range k {
		if selected[i] {
			s.Effects = append(s.Effects, entries[i].Reference)
		}
	}
	return s
}

// TestAppendHistoryEqualsReadHistory (task f55, property): carrying the
// history digest state forward over any split of an append-only history
// gives exactly the full recomputation: digest, every selected prefix
// digest, selected indices and byte count.
func TestAppendHistoryEqualsReadHistory(t *testing.T) {
	ctx := context.Background()
	for seed := range uint64(200) {
		rng := rand.New(rand.NewPCG(seed, 55))
		n := 1 + rng.IntN(60)
		entries, selected, c := syntheticHistory(rng, n)
		full, err := readHistory(ctx, &entrySlice{slices.Clone(entries)}, selectionThrough(entries, selected, n), c)
		if err != nil {
			t.Fatalf("seed %d: full: %v", seed, err)
		}
		k := 1 + rng.IntN(n)
		h, err := readHistory(ctx, &entrySlice{slices.Clone(entries[:k])}, selectionThrough(entries, selected, k), c)
		if err != nil {
			t.Fatalf("seed %d: prefix: %v", seed, err)
		}
		for k < n {
			step := 1 + rng.IntN(n-k)
			sel := selectionThrough(entries, selected, k+step)
			h, err = appendHistory(h, len(h.selected), entries[k:k+step], sel, c)
			if err != nil {
				t.Fatalf("seed %d: append %d..%d: %v", seed, k, k+step, err)
			}
			k += step
		}
		if h.sum != full.sum || h.bytes != full.bytes || !slices.Equal(h.selected, full.selected) || !slices.Equal(h.prefixes, full.prefixes) || len(h.entries) != len(full.entries) {
			t.Fatalf("seed %d: incremental history differs from full recomputation", seed)
		}
		if h.chain != full.sum {
			t.Fatalf("seed %d: carried digest state differs", seed)
		}
	}
}

// TestAppendHistoryRefusesWhatReadHistoryRefuses: the per-frame checks are
// readHistory's (gap, foreign volume, missing selected effect), and a
// refused extension leaves the old history's digest unchanged.
func TestAppendHistoryRefusesWhatReadHistoryRefuses(t *testing.T) {
	ctx := context.Background()
	rng := rand.New(rand.NewPCG(7, 55))
	entries, selected, c := syntheticHistory(rng, 12)
	selected[8] = true
	h, err := readHistory(ctx, &entrySlice{slices.Clone(entries[:5])}, selectionThrough(entries, selected, 5), c)
	if err != nil {
		t.Fatal(err)
	}
	before := h.sum
	sel := selectionThrough(entries, selected, 12)
	gap := slices.Clone(entries[5:])
	gap = append(gap[:1], gap[2:]...)
	foreign := slices.Clone(entries[5:])
	foreign[2].Reference.Position.Volume = fsapi.UUID{9}
	missing := selectionThrough(entries, selected, 12)
	missing.Effects = append(slices.Clone(missing.Effects[:len(missing.Effects)-1]), entries[3].Reference)
	for name, tc := range map[string]struct {
		appended []segment.Entry
		sel      Selection
	}{"gap": {gap, sel}, "foreign volume": {foreign, sel}, "short": {entries[5:9], sel}, "conflicting effect": {entries[5:], missing}} {
		if _, err := appendHistory(h, len(h.selected), tc.appended, tc.sel, c); err == nil {
			t.Fatalf("%s: extension accepted", name)
		}
		if h.chain != before || h.sum != before {
			t.Fatalf("%s: refused extension changed the old history", name)
		}
	}
	if _, err := appendHistory(h, len(h.selected), entries[5:], sel, c); err != nil {
		t.Fatal(err)
	}
	var r Result
	r.Store, r.selection, r.history = &storage.Store{}, selectionThrough(entries, selected, 5), h
	early := sel
	early.Effects = append(slices.Clone(r.selection.Effects), entries[2].Reference)
	if err := r.AdvanceAppended(ctx, entries[5:], early); !errors.Is(err, ErrNeedsComplete) || r.blocked {
		t.Fatalf("early effect: %v, blocked %v; want ErrNeedsComplete without poisoning", err, r.blocked)
	}
}

// TestAppendHistoryCountsHashed (f55 review 2, M3): the carried digest
// counts every appended frame's bytes in workstats.Hashed, as readHistory
// counts them, so the i55 history bound sees the per-commit hashing.
func TestAppendHistoryCountsHashed(t *testing.T) {
	ctx := context.Background()
	rng := rand.New(rand.NewPCG(3, 55))
	entries, selected, c := syntheticHistory(rng, 40)
	h, err := readHistory(ctx, &entrySlice{slices.Clone(entries[:30])}, selectionThrough(entries, selected, 30), c)
	if err != nil {
		t.Fatal(err)
	}
	want := int64(0)
	for _, e := range entries[30:] {
		want += int64(len(e.Bytes))
	}
	before := workstats.Read()
	if _, err = appendHistory(h, len(h.selected), entries[30:], selectionThrough(entries, selected, 40), c); err != nil {
		t.Fatal(err)
	}
	if got := workstats.Read().Sub(before).HashedBytes; got != want {
		t.Fatalf("appendHistory counted %d hashed bytes, want %d", got, want)
	}
}

// TestChainDigestFromAnchor (storage step S5, A1; design 4.1 property):
// for random histories and every cut, folding ChainDigest over the frames
// after the cut, from the digest carried at the cut, equals the full
// recomputation; the prefix digest of a selected frame is the chain at
// it; and changing any frame byte or selected flag changes the result.
func TestChainDigestFromAnchor(t *testing.T) {
	ctx := context.Background()
	for seed := range uint64(100) {
		rng := rand.New(rand.NewPCG(seed, 5))
		n := 1 + rng.IntN(40)
		entries, selected, c := syntheticHistory(rng, n)
		full, err := readHistory(ctx, &entrySlice{slices.Clone(entries)}, selectionThrough(entries, selected, n), c)
		if err != nil {
			t.Fatal(err)
		}
		flags := make([]bool, n)
		for _, i := range full.selected {
			flags[i] = true
		}
		chain := make([][32]byte, n+1)
		for i := range n {
			chain[i+1] = ChainDigest(chain[i], entries[i].Bytes, flags[i])
		}
		for cut := range n + 1 {
			d := chain[cut]
			for i := cut; i < n; i++ {
				d = ChainDigest(d, entries[i].Bytes, flags[i])
			}
			if d != full.sum {
				t.Fatalf("seed %d cut %d: chain from the anchor differs", seed, cut)
			}
		}
		for k, i := range full.selected {
			if full.prefixes[k] != chain[i+1] {
				t.Fatalf("seed %d: prefix %d is not the chain at its frame", seed, k)
			}
		}
		// Negative: one flipped bit or flag changes the digest.
		i := rng.IntN(n)
		b := slices.Clone(entries[i].Bytes)
		b[rng.IntN(len(b))] ^= 1
		if ChainDigest(chain[i], b, flags[i]) == chain[i+1] || ChainDigest(chain[i], entries[i].Bytes, !flags[i]) == chain[i+1] {
			t.Fatalf("seed %d: a changed frame keeps its chain digest", seed)
		}
	}
}
