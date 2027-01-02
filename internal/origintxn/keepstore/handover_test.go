package keepstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/vfs"
)

// keeper is a node with its two stores.
type keeper struct {
	starts    *Starts
	takeovers *Takeovers
}

func newKeeper(t *testing.T, b Backend) keeper {
	t.Helper()
	return keeper{openStarts(t, b, StartLimits{}), openTakeovers(t, b, Limits{})}
}

func (k keeper) close(t *testing.T) {
	t.Helper()
	if err := errors.Join(k.starts.Close(), k.takeovers.Close()); err != nil {
		t.Fatal(err)
	}
}

func (k keeper) keeps(t *testing.T, x origintxn.Takeover) {
	t.Helper()
	if err := k.takeovers.Keep(t.Context(), x); err != nil {
		t.Fatal(err)
	}
}

func (k keeper) give(t *testing.T, n uint64) []byte {
	t.Helper()
	var out bytes.Buffer
	if err := Give(t.Context(), &out, hashOf(t, authority(n)), k.takeovers, k.starts); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func (k keeper) take(t *testing.T, n uint64, raw []byte) error {
	t.Helper()
	return Take(t.Context(), bytes.NewReader(raw), hashOf(t, authority(n)), k.takeovers, k.starts)
}

// from is the evidence of the takeover by authority n that began at p.
func from(t *testing.T, n uint64, p *proven) origintxn.Takeover {
	t.Helper()
	x := taken(t, n)
	x.Baseline, x.Start = record.Hash{}, p.Digest
	return x
}

// A node without anything takes what the authority began from, and goes on as the others do: it keeps the next start, all agree,
// and the old ones go. One that comes later gets the last agreed start in its place. Both have the bytes to give on.
func TestAStartForANodeWithoutOne(t *testing.T) {
	all := longChain(t)
	a := newKeeper(t, disk(t, 1, vfs.Lose))
	keepAll(t, a.starts, all[:3]...)
	agree(t, a.starts, all[1])
	agree(t, a.starts, all[2])
	a.keeps(t, from(t, 2, all[2]))
	raw := a.give(t, 2)

	d := disk(t, 2, vfs.Lose)
	b := newKeeper(t, d)
	for range 2 { // the second time all is there
		if err := b.take(t, 2, raw); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := b.starts.Agreed(); ok {
		t.Fatal("the start of a takeover is noted as agreed: that is for whoever proves the next one")
	}
	b.close(t)
	d.Crash()
	b = newKeeper(t, d)
	if got := has(t, b.starts, all); !slices.Equal(got, []int{2}) {
		t.Fatal(got)
	}
	for _, coming := range []bool{false, true} { // the note has its last form, also if the opening had to give it that
		x := disk(t, 9, vfs.Lose)
		k := newKeeper(t, x)
		if err := k.take(t, 2, raw); err != nil {
			t.Fatal(err)
		}
		k.close(t)
		if coming {
			if err := k.starts.noteBeginning(t.Context(), comingMagic, 2); err != nil {
				t.Fatal(err)
			}
			if err := openStarts(t, x, StartLimits{}).Close(); err != nil {
				t.Fatal(err)
			}
		}
		for _, name := range filesOf(t, x, startDir+"/digests") {
			if name != beginning {
				if err := x.Unlink(t.Context(), path.Join(startDir, "digests", name)); err != nil {
					t.Fatal(err)
				}
			}
		}
		if _, err := OpenStarts(t.Context(), x, startDir, StartLimits{}); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("the start that it took is gone: %v", err)
		}
	}
	if !bytes.Equal(b.give(t, 2), raw) {
		t.Fatal("it gives other bytes")
	}
	for _, k := range []keeper{a, b} {
		agree(t, k.starts, all[2])
		keepAll(t, k.starts, all[4])
		agree(t, k.starts, all[4])
		dropOld(t, k.starts)
		keepAll(t, k.starts, all[5])
		if got := has(t, k.starts, all); !slices.Equal(got, []int{2, 4, 5}) && !slices.Equal(got, []int{2, 4, 5, 3}) {
			t.Fatal(got)
		}
	}
	raw = b.give(t, 2)
	if !bytes.Equal(raw, a.give(t, 2)) {
		t.Fatal("two nodes give other bytes")
	}

	d = disk(t, 3, vfs.Lose)
	c := newKeeper(t, d)
	if err := c.take(t, 2, raw); err != nil {
		t.Fatal(err)
	}
	c.close(t)
	c = newKeeper(t, d)
	wantNames(t, c.starts, all[4], all[4])
	keepAll(t, c.starts, all[5])
	agree(t, c.starts, all[5])
	dropOld(t, c.starts)
	c.close(t)
	c = newKeeper(t, d)
	if got := has(t, c.starts, all); !slices.Equal(got, []int{4, 5}) {
		t.Fatal(got)
	}
	if err := c.starts.Close(); err != nil {
		t.Fatal(err)
	}
	names := filesOf(t, d, startDir+"/digests")
	slices.Sort(names)
	if err := d.Unlink(t.Context(), path.Join(startDir, "digests", names[0])); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenStarts(t.Context(), d, startDir, StartLimits{}); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("the start that it took is gone: %v", err)
	}
}

// The first authority has no takeover, and a takeover can have no start.
func TestAStartOrEvidenceAlone(t *testing.T) {
	all := longChain(t)
	a, b := newKeeper(t, disk(t, 1, vfs.Lose)), newKeeper(t, disk(t, 2, vfs.Lose))
	keepAll(t, a.starts, all[:3]...)
	agree(t, a.starts, all[1])
	if err := b.take(t, 1, a.give(t, 1)); err != nil {
		t.Fatal(err)
	}
	wantNames(t, b.starts, all[1], all[1])
	first, d := newKeeper(t, disk(t, 4, vfs.Lose)), newKeeper(t, disk(t, 5, vfs.Lose))
	keepAll(t, first.starts, all[0])
	agree(t, first.starts, all[0])
	if err := d.take(t, 1, first.give(t, 1)); err != nil || d.starts.first != 1 {
		t.Fatalf("the first start of all is record %d: %v", d.starts.first, err)
	}
	keepAll(t, b.starts, all[2])

	c := newKeeper(t, disk(t, 3, vfs.Lose))
	a.keeps(t, taken(t, 2))
	if err := c.take(t, 2, a.give(t, 2)); err != nil {
		t.Fatal(err)
	}
	if got := has(t, c.starts, all); got != nil {
		t.Fatal(got)
	}
	if got, ok := c.takeovers.Digest(hashOf(t, authority(2))); !ok {
		t.Fatal("no evidence")
	} else if want, _ := a.takeovers.Digest(hashOf(t, authority(2))); got != want {
		t.Fatal("other evidence")
	}
}

func TestWhatCannotBeGiven(t *testing.T) {
	all := longChain(t)
	a := newKeeper(t, disk(t, 1, vfs.Lose))
	refused := func(what string, n uint64) {
		t.Helper()
		if err := Give(t.Context(), &bytes.Buffer{}, hashOf(t, authority(n)), a.takeovers, a.starts); !errors.Is(err, ErrNotKept) {
			t.Fatalf("%s: %v", what, err)
		}
	}
	refused("nothing", 1)
	keepAll(t, a.starts, all[:2]...)
	refused("a start on which nobody agreed", 1)
	a.keeps(t, from(t, 2, all[2]))
	refused("the start of the takeover is not here", 2)
	b := newKeeper(t, disk(t, 2, vfs.Lose))
	a = b
	keepAll(t, b.starts, all[0], all[1], all[2], all[4])
	agree(t, b.starts, all[4])
	refused("no evidence of the takeover", 2)
}

func resum(raw []byte) []byte {
	raw = raw[:len(raw)-sha256.Size]
	sum := sha256.Sum256(raw)
	return append(slices.Clone(raw), sum[:]...)
}

// Damage at any byte is refused, before anything is written. With a sum that fits, other bytes are refused too, or they are another
// start or evidence that is whole: then the node gives on exactly what it took.
func TestDamageInAStartForAnotherNode(t *testing.T) {
	all := longChain(t)
	a := newKeeper(t, disk(t, 1, vfs.Lose))
	keepAll(t, a.starts, all[:3]...)
	a.keeps(t, from(t, 2, all[2]))
	raw := a.give(t, 2)
	b := newKeeper(t, disk(t, 2, vfs.Lose))
	empty := func(what string) {
		t.Helper()
		if got := len(b.starts.names) + len(b.takeovers.names); got != 0 {
			t.Fatalf("%s: %d records", what, got)
		}
	}
	if err := b.take(t, 1, raw); !errors.Is(err, ErrHandover) {
		t.Fatalf("for another authority: %v", err)
	}
	for i := range raw {
		bad := slices.Clone(raw)
		bad[i] ^= 1 << (i % 8)
		if err := b.take(t, 2, bad); err == nil {
			t.Fatalf("byte %d", i)
		}
		if err := b.take(t, 2, raw[:i]); !errors.Is(err, ErrHandover) {
			t.Fatalf("the first %d bytes: %v", i, err)
		}
	}
	empty("damage")
	if err := b.take(t, 2, append(slices.Clone(raw), 0)); !errors.Is(err, ErrHandover) {
		t.Fatal(err)
	}
	taken := 0
	for i := 0; i < len(raw)-sha256.Size; i += 3 {
		bad := slices.Clone(raw)
		bad[i] ^= 1 << (i % 8)
		bad = resum(bad)
		d := disk(t, uint64(i), vfs.Lose) //nolint:gosec // small
		c := newKeeper(t, d)
		if err := c.take(t, 2, bad); err != nil {
			if len(c.starts.names)+len(c.takeovers.names) != 0 {
				t.Fatalf("byte %d: refused, and something is there: %v", i, err)
			}
			c.close(t)
			continue
		}
		taken++
		if !bytes.Equal(c.give(t, 2), bad) {
			t.Fatalf("byte %d: it gives other bytes than it took", i)
		}
		c.close(t)
	}
	t.Logf("%d of %d with a sum were other evidence", taken, (len(raw)-sha256.Size)/3)
}

// Who only asks what the bytes name gets the evidence and the start, and refuses damage at any byte as Take does.
func TestWhatAStartForAnotherNodeNames(t *testing.T) {
	all, two := longChain(t), hashOf(t, authority(2))
	a := newKeeper(t, disk(t, 1, vfs.Lose))
	keepAll(t, a.starts, all[:3]...)
	a.keeps(t, from(t, 2, all[2]))
	raw := a.give(t, 2)
	evidence, start, err := Handed(t.Context(), raw, two)
	if err != nil || evidence == nil || evidence.Start != all[2].Digest || start == nil || start.Manifest.Closure != all[2].Checkpoint.Manifest.Closure {
		t.Fatal(evidence, start, err)
	}
	if _, _, err := Handed(t.Context(), raw, hashOf(t, authority(1))); !errors.Is(err, ErrHandover) {
		t.Fatalf("for another authority: %v", err)
	}
	if _, _, err := Handed(t.Context(), append(slices.Clone(raw), 0), two); !errors.Is(err, ErrHandover) {
		t.Fatalf("more behind the end: %v", err)
	}
	for i := range raw {
		bad := slices.Clone(raw)
		bad[i] ^= 1 << (i % 8)
		if _, _, err := Handed(t.Context(), bad, two); err == nil {
			t.Fatalf("byte %d", i)
		}
		if _, _, err := Handed(t.Context(), raw[:i], two); !errors.Is(err, ErrHandover) {
			t.Fatalf("the first %d bytes: %v", i, err)
		}
	}
	first := newKeeper(t, disk(t, 2, vfs.Lose))
	keepAll(t, first.starts, all[0])
	agree(t, first.starts, all[0])
	of := all[0].Checkpoint.Manifest.Authority
	var out bytes.Buffer
	if err := Give(t.Context(), &out, of, first.takeovers, first.starts); err != nil {
		t.Fatal(err)
	}
	if evidence, start, err := Handed(t.Context(), out.Bytes(), of); err != nil || evidence != nil || start == nil {
		t.Fatal(evidence, start, err)
	}
	if _, _, err := Handed(t.Context(), out.Bytes(), two); !errors.Is(err, ErrHandover) {
		t.Fatalf("a start of another authority: %v", err)
	}
}

// What is whole and does not belong together.
func TestAStartThatIsNotOfItsEvidence(t *testing.T) {
	all := longChain(t)
	a := newKeeper(t, disk(t, 1, vfs.Lose))
	keepAll(t, a.starts, all[:3]...)
	evidence := func(x origintxn.Takeover) []byte {
		raw, err := encodeTakeover(x)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	file := func(evidence []byte, starts ...*proven) []byte {
		out := []byte(handoverMagic)
		run := func(raw []byte) { out = append(binary.BigEndian.AppendUint64(out, uint64(len(raw))), raw...) }
		run(evidence)
		var parts []part
		for _, p := range starts {
			_, all, err := a.starts.partsFor(t.Context(), p.Digest)
			if err != nil {
				t.Fatal(err)
			}
			parts = append(parts, all...)
		}
		out = binary.BigEndian.AppendUint64(out, uint64(len(parts)))
		for _, p := range parts {
			run(p.raw)
		}
		return resum(append(out, make([]byte, sha256.Size)...))
	}
	good := evidence(from(t, 2, all[2]))
	b := newKeeper(t, disk(t, 2, vfs.Lose))
	for what, raw := range map[string][]byte{
		"another start than the evidence names": file(good, all[1]),
		"no start":                              file(good),
		"a start that nothing names":            file(evidence(taken(t, 2)), all[2]),
		"two starts":                            file(good, all[2], all[1]),
		"nothing at all":                        file(nil),
		"a start of before without evidence":    file(nil, all[2]),
	} {
		if err := b.take(t, 2, raw); !errors.Is(err, ErrHandover) {
			t.Errorf("%s: %v", what, err)
		}
	}
	other := from(t, 2, all[2])
	other.Predecessors[0].FenceLineage = []record.Hash{{77}}
	for i := range other.Witnesses {
		other.Witnesses[i].Authority = hashOf(t, other.Predecessors[0])
	}
	for i := range other.Equivalents {
		other.Equivalents[i].Authority = hashOf(t, other.Predecessors[0])
	}
	other.Lost = []record.Hash{hashOf(t, other.Predecessors[0])}
	if err := b.take(t, 2, file(evidence(other), all[2])); !errors.Is(err, ErrHandover) {
		t.Errorf("a start of another line: %v", err)
	}
	keepAll(t, a.starts, all[4])
	if err := b.take(t, 1, file(nil, all[4])); !errors.Is(err, ErrHandover) {
		t.Errorf("a start of a later authority: %v", err)
	}
	if len(b.starts.names)+len(b.takeovers.names) != 0 {
		t.Fatal("something was written")
	}
	if err := b.take(t, 2, file(good, all[2])); err != nil {
		t.Fatal(err)
	}
	other = from(t, 2, all[2])
	other.Gone = nil
	if err := b.take(t, 2, file(evidence(other), all[2])); !errors.Is(err, ErrDiffer) {
		t.Errorf("other evidence for the same authority: %v", err)
	}
	// A store with starts takes the next one, and not one behind a gap.
	for from, want := range map[int]error{1: nil, 0: ErrNotNext} {
		c := newKeeper(t, disk(t, 3, vfs.Lose))
		keepAll(t, c.starts, all[:from+1]...)
		if err := c.take(t, 2, file(good, all[2])); !errors.Is(err, want) {
			t.Errorf("behind start %d: %v", from, err)
		}
		if _, ok := c.takeovers.Digest(hashOf(t, authority(2))); ok != (want == nil) {
			t.Errorf("behind start %d: the evidence is there: %v", from, ok)
		}
	}
	small := keeper{openStarts(t, disk(t, 4, vfs.Lose), StartLimits{Limits: Limits{Bytes: 500}}), openTakeovers(t, disk(t, 5, vfs.Lose), Limits{})}
	if err := small.take(t, 2, file(good, all[2])); !errors.Is(err, ErrFull) || len(small.starts.names)+len(small.takeovers.names) != 0 {
		t.Errorf("no room: %v", err)
	}
	raw := file(good, all[2])
	_, parts, err := a.starts.partsFor(t.Context(), all[2].Digest)
	if err != nil {
		t.Fatal(err)
	}
	size := int64(0)
	for _, p := range parts {
		size += int64(len(p.raw))
	}
	scan := func(r io.Reader, size int64) (origintxn.Takeover, error) {
		x, _, err := scanTakeover(r, size, nil)
		return x, err
	}
	starts := &Starts{files: files{limits: Limits{Bytes: size - 1}}} // each file has room, and not all of them
	if _, err := readHandover(t.Context(), bytes.NewReader(raw), hashOf(t, authority(2)), scan, starts); !errors.Is(err, ErrFull) || !strings.Contains(err.Error(), "room for") {
		t.Errorf("no room for the last file: %v", err)
	}
	starts.limits.Bytes = max(size, int64(len(parts))*fileCost)
	if _, err := readHandover(t.Context(), bytes.NewReader(raw), hashOf(t, authority(2)), scan, starts); err != nil {
		t.Error(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Take(ctx, bytes.NewReader(file(good, all[2])), hashOf(t, authority(2)), small.takeovers, small.starts); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
}

// The power goes at each step. What is left is a store without the start or with it whole, never one with a loss, and the
// evidence is there only with the start. The second try ends the work.
func TestAPowerCutWhileAStartIsTaken(t *testing.T) {
	all := longChain(t)
	a := newKeeper(t, disk(t, 1, vfs.Lose))
	keepAll(t, a.starts, all[0], all[1], all[2], all[4])
	agree(t, a.starts, all[2])
	a.keeps(t, from(t, 2, all[2]))
	began := a.give(t, 2)
	agree(t, a.starts, all[4])
	for what, x := range map[string]struct {
		raw        []byte
		want, next int
	}{"the start of the takeover": {began, 2, 4}, "an agreed start": {a.give(t, 2), 4, 5}} {
		for _, loss := range []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Tear, vfs.Random} {
			t.Run(fmt.Sprint(what, " ", loss), func(t *testing.T) {
				t.Parallel()
				seen := map[string]int{}
				for at := 1; ; at++ {
					d := disk(t, uint64(at), loss) //nolint:gosec // small
					f := &failing{Simulator: d}
					b := newKeeper(t, f)
					f.at, f.ops = at, 0
					err := b.take(t, 2, x.raw)
					if err != nil && !errors.Is(err, ErrUncertain) && !errors.Is(err, errCut) { // what lies beside the store makes nothing uncertain
						t.Fatal(err)
					}
					d.Crash()
					f2 := &failing{Simulator: d, at: at%7 + 1} // and again, while it opens
					if s, err := OpenStarts(t.Context(), f2, startDir, StartLimits{}); err == nil {
						_ = s.Close()
					} else if errors.Is(err, ErrCorrupt) {
						t.Fatalf("cut %d: %v", at, err)
					}
					d.Crash()
					b = newKeeper(t, d)
					got := has(t, b.starts, all)
					_, ok := b.takeovers.Digest(hashOf(t, authority(2)))
					if len(got) > 1 || len(got) == 1 && got[0] != x.want || ok && got == nil || err == nil && !ok {
						t.Fatalf("cut %d: %v, evidence %v, %v", at, got, ok, err)
					}
					seen[fmt.Sprint(len(got), ok)]++
					if err := b.take(t, 2, x.raw); err != nil {
						t.Fatalf("cut %d: again: %v", at, err)
					}
					if !bytes.Equal(b.give(t, 2), x.raw) {
						t.Fatalf("cut %d: other bytes", at)
					}
					b.close(t)
					b = newKeeper(t, d)
					if b.starts.first != 2 {
						t.Fatalf("cut %d: the store begins at %d", at, b.starts.first)
					}
					keepAll(t, b.starts, all[x.next:]...)
					if err == nil {
						break
					}
					if at > 300 {
						t.Fatal("the cuts do not end")
					}
				}
				if seen["0 false"] == 0 || seen["1 false"] == 0 || seen["1 true"] == 0 {
					t.Error(seen)
				}
			})
		}
	}
}
