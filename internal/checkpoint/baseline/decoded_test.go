package baseline

import (
	"context"
	"errors"
	"maps"
	"runtime"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Task 9d5, slice 6c4b: an artifact is decoded once, and read once in each pass.

// counted reads from a and counts by name.
func (a artifacts) counted(reads map[string]int) ReadArtifact {
	return func(ctx context.Context, ref record.ArtifactRef) ([]byte, error) {
		reads[ref.Name]++
		return a.read(ctx, ref)
	}
}

func TestDecodedReadsOnceInAPass(t *testing.T) {
	b, store, _ := second(t, claimRetired)
	reads, d := map[string]int{}, &Decoded{}
	check := func(why string, want ...int) {
		t.Helper()
		if err := b.ClaimsFrom(store.counted(reads)).CheckClaims(t.Context(), d); err != nil {
			t.Fatalf("%s: %v", why, err)
		}
		for i, r := range b.Ranges {
			if reads[r.Artifact.Name] != want[i] {
				t.Fatalf("%s: range %d was read %d times, not %d", why, i, reads[r.Artifact.Name], want[i])
			}
		}
	}
	check("the first time", 1, 1, 1)
	check("again in the pass", 1, 1, 1)
	d.Written(b.Ranges[2].Artifact)
	check("after a write", 1, 1, 2)
	d.Pass()
	check("in the next pass", 2, 2, 3)

	// Later passes rest on what was kept, not on another decoding.
	name := b.Ranges[1].Artifact.SHA256
	kept := d.facts[name]
	kept.last.Certificate.SHA256[0] ^= 1
	d.facts[name] = kept
	d.Pass()
	if err := b.ClaimsFrom(store.read).CheckClaims(t.Context(), d); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "slots 7 to 7") {
		t.Fatalf("the artifact was decoded again: %v", err)
	}
}

// What a hash does not prove is checked in each pass, and changed bytes are refused by name
// and never decoded, also under a name that was whole before.
func TestDecodedStillChecks(t *testing.T) {
	b, good, claims := second(t, claimRetired)
	middle := b.Ranges[1].Artifact
	otherwise := artifacts{}
	forged := slices.Clone(claims)
	forged[2] = resolvedClaim(t, claims[2].Stage, claims[2].Evidence.Selected)
	forged[2].Evidence.Selected.Certificate.SHA256 = record.Hash{0x66}
	first := otherwise.ranges(t, forged, 3)
	maps.Copy(otherwise, good)
	changed := maps.Clone(good)
	changed[middle.Name] = slices.Clone(good[middle.Name])
	changed[middle.Name][claimsHeader+40] ^= 1
	missing := maps.Clone(good)
	delete(missing, middle.Name)

	for name, test := range map[string]struct {
		edit func(b *Baseline)
		from artifacts
		want string
	}{
		"bytes changed":     {func(*Baseline) {}, changed, middle.Name},
		"missing":           {func(*Baseline) {}, missing, middle.Name},
		"an ID forgotten":   {func(b *Baseline) { b.State.Identities = slices.Delete(slices.Clone(b.State.Identities), 4, 5) }, good, "the ledger does not have"},
		"an ID not retired": {func(b *Baseline) { b.State.Identities[4].State = claimReserved }, good, "the ledger does not have"},
		"another neighbour": {func(b *Baseline) { b.Ranges[0] = first[0] }, otherwise, "slot 4 does not follow"},
		"another cut":       {func(b *Baseline) { b.Cut.Certificate.SHA256[0] ^= 1 }, good, "another cut"},
		"another closure":   {func(b *Baseline) { b.Closure[0] ^= 1 }, good, "claims of another range"},
		"another range": {func(b *Baseline) {
			b.Ranges[0].Artifact, b.Ranges[1].Artifact = b.Ranges[1].Artifact, b.Ranges[0].Artifact
		}, good, "claims of another range"},
	} {
		d := &Decoded{}
		if err := b.ClaimsFrom(good.read).CheckClaims(t.Context(), d); err != nil {
			t.Fatal(err)
		}
		d.Pass()
		bad := b.ClaimsFrom(test.from.read)
		bad.Ranges, bad.State.Identities = slices.Clone(b.Ranges), slices.Clone(b.State.Identities)
		test.edit(&bad)
		if err := bad.CheckClaims(t.Context(), d); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: %v", name, err)
		}
		if err := b.ClaimsFrom(good.read).CheckClaims(t.Context(), d); err != nil {
			t.Errorf("%s: the right files afterwards: %v", name, err)
		}
	}
}

// sameVerdict wants CheckClaims to judge as EachClaim did, with nothing known before.
func sameVerdict(t *testing.T, b Baseline, a artifacts, want error) {
	t.Helper()
	d := &Decoded{}
	for range 2 {
		if err := b.ClaimsFrom(a.read).CheckClaims(t.Context(), d); (err == nil) != (want == nil) || err != nil && err.Error() != want.Error() {
			t.Errorf("CheckClaims says %v, EachClaim %v", err, want)
		}
		d.Pass()
	}
}

// What is kept fits into what is counted for it (SlotBytes), with 16 slots in an artifact.
func TestDecodedBytes(t *testing.T) {
	b, store, _ := second(t, claimRetired)
	d := &Decoded{}
	if err := b.ClaimsFrom(store.read).CheckClaims(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	one := d.facts[b.Ranges[1].Artifact.SHA256]
	heap := func() uint64 {
		runtime.GC()
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	most := uint64(0)
	for _, slots := range []int{7200, 14400, 28800, 32768} {
		before := heap()
		d := Decoded{facts: map[record.Hash]facts{}, read: map[record.Hash]bool{}}
		for i := range slots / 16 {
			f, name, previous := one, record.Hash{byte(i), byte(i >> 8), 1}, *one.previous
			f.previous, f.ids = &previous, make([]fsapi.UUID, 16)
			f.of.Artifact.Name = strings.Clone(f.of.Artifact.Name)
			d.facts[name], d.read[name] = f, true
		}
		per := (heap() - before) / uint64(slots)
		runtime.KeepAlive(&d)
		t.Logf("%d slots: %d bytes each", slots, per)
		most = max(most, per)
	}
	if most > SlotBytes || most < SlotBytes/3 {
		t.Fatalf("%d bytes for a slot, %d are counted", most, SlotBytes)
	}
}

// Hold keeps the hashes of whole claims, of the held slots alone, and gives them out only for
// an artifact that was read in the same pass (task 9d5, slice 6c5d).
func TestDecodedHoldsWholeClaims(t *testing.T) {
	b, store, claims := second(t, claimRetired)
	d := &Decoded{}
	look := func() {
		t.Helper()
		if err := b.ClaimsFrom(store.read).CheckClaims(t.Context(), d); err != nil {
			t.Fatal(err)
		}
	}
	look() // decoded before anything is held
	slot := claims[4].Stage.Slot.Serial
	d.Hold(map[uint64]bool{slot: true})
	if _, ok := d.ClaimIn(b.Ranges, slot); ok {
		t.Fatal("a hash that nobody made")
	}
	look()
	want, err := ClaimHash(claims[4])
	if got, ok := d.ClaimIn(b.Ranges, slot); err != nil || !ok || got != want {
		t.Fatalf("%x %v %v, want %x", got, ok, err, want)
	}
	if _, ok := d.ClaimIn(b.Ranges, slot-1); ok {
		t.Fatal("a slot that is not held")
	}
	if _, ok := d.ClaimIn(nil, slot); ok {
		t.Fatal("a claim of no baseline")
	}
	d.Pass()
	if _, ok := d.ClaimIn(b.Ranges, slot); ok {
		t.Fatal("read in the pass before")
	}
	look()
	if _, ok := d.ClaimIn(b.Ranges, slot); !ok {
		t.Fatal("read again, and not there")
	}
	d.Hold(nil)
	for _, f := range d.facts {
		if f.whole != nil {
			t.Fatal("a hash is kept that nobody holds")
		}
	}
}

// The hash of a whole claim covers what Claim.Digest leaves out.
func TestClaimHash(t *testing.T) {
	_, _, claims := second(t, claimRetired)
	c := claims[0]
	before, err := ClaimHash(c)
	if err != nil {
		t.Fatal(err)
	}
	evidence := *c.Evidence
	evidence.Result = append(slices.Clone(evidence.Result), 1)
	c.Evidence = &evidence
	if after, err := ClaimHash(c); err != nil || after == before {
		t.Fatal("another result has the same hash", err)
	}
}
